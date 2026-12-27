// Package handlers provides HTTP request handlers for the Scanorama API.
// This file reports activity: ActivityPublisher pushes scan and discovery
// lifecycle events over the WebSocket as the scan queue runs jobs, which is
// what makes the home page refresh, and ActivityHandler serves the recent
// history. Both produce the same message shapes. The publisher also
// hands the same events to webhook subscribers.
package handlers

import (
	"context"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	defaultActivityLimit = 50
	maxActivityLimit     = 200
	activityDiffTimeout  = 10 * time.Second
	scanJobType          = "scan"
	// scanStatusQueued is a scan accepted but waiting for a free worker.
	scanStatusQueued = "queued"
	progressComplete = 100
)

// activityBroadcaster is the subset of WebSocketHandler the activity feed uses.
type activityBroadcaster interface {
	BroadcastScanUpdate(update *ScanUpdateMessage) error
	BroadcastDiscoveryUpdate(update *DiscoveryUpdateMessage) error
	BroadcastHostStatusChange(change *HostStatusMessage) error
}

// WebhookPublisher queues events for webhook subscribers without blocking;
// *services.WebhookService implements it.
type WebhookPublisher interface {
	Publish(event services.WebhookEvent)
}

// ActivityPublisher implements scanning.JobObserver. Every scan and
// discovery job that runs through the scan queue (API scans, smart scans,
// scheduled per-host scans, API and network discoveries) produces a
// "running" update when a worker starts it and a "completed" or "failed"
// update when it returns. As a discovery.JobObserver it reports scheduled
// discoveries, which the engine runs outside the queue, the same way.
//
// With WithWebhooks, the same events go to webhook subscribers: scan.started
// when a scan starts, scan.completed and discovery.completed when a job
// ends (Status says whether it completed or failed; a stopped discovery is
// failed, as in its row), and host.online or
// host.offline when a host's status changes. The payload is the WebSocket
// message for the event.
type ActivityPublisher struct {
	ws       activityBroadcaster
	webhooks WebhookPublisher
	// discoveries reads the row and diff of discoveries the engine reports
	// (see DiscoveryFinished); queue jobs carry their own store.
	discoveries discoveryReader
	logger      *slog.Logger
	// spawn runs slow work off the queue's worker goroutine; tests make it synchronous.
	spawn func(func())
}

// NewActivityPublisher creates an ActivityPublisher broadcasting through ws.
func NewActivityPublisher(ws activityBroadcaster, logger *slog.Logger) *ActivityPublisher {
	return &ActivityPublisher{
		ws:     ws,
		logger: logger.With("component", "activity"),
		spawn:  func(f func()) { go f() },
	}
}

var (
	_ scanning.JobObserver  = (*ActivityPublisher)(nil)
	_ discovery.JobObserver = (*ActivityPublisher)(nil)
)

// WithDiscoveries sets where DiscoveryFinished reads a discovery's row and diff.
func (p *ActivityPublisher) WithDiscoveries(d discoveryReader) *ActivityPublisher {
	p.discoveries = d
	return p
}

// WithWebhooks makes the publisher also deliver its events to webhook
// subscribers through w; a nil w leaves webhooks off. Call it before the
// scan queue starts.
func (p *ActivityPublisher) WithWebhooks(w WebhookPublisher) *ActivityPublisher {
	p.webhooks = w
	return p
}

// publishWebhook queues a webhook event when webhooks are configured.
func (p *ActivityPublisher) publishWebhook(eventType string, payload any) {
	if p.webhooks == nil {
		return
	}
	p.webhooks.Publish(services.WebhookEvent{Type: eventType, Payload: payload, FiredAt: time.Now().UTC()})
}

// scanResulter is any scan job that reports its result: *scanning.ScanJob
// and the jobs that wrap it, such as the scan dispatcher's.
type scanResulter interface {
	scanning.Job
	Result() *scanning.ScanResult
}

// asScanJob returns job as a scan job, or false for other job types.
func asScanJob(job scanning.Job) (scanResulter, bool) {
	if job.Type() != scanJobType {
		return nil, false
	}
	j, ok := job.(scanResulter)
	return j, ok
}

// ScanWaiting implements services.ScanWaitObserver: the scan was accepted
// but every worker is busy.
func (p *ActivityPublisher) ScanWaiting(scanID, target string) {
	p.logErr(p.ws.BroadcastScanUpdate(&ScanUpdateMessage{ScanID: scanID, Target: target, Status: scanStatusQueued}))
}

// JobStarted implements scanning.JobObserver.
func (p *ActivityPublisher) JobStarted(job scanning.Job) {
	if j, ok := job.(*discoveryJob); ok {
		// Stopped while it waited: it will not run, only JobFinished reports it.
		if j.cancelCtx.Err() != nil {
			return
		}
		p.logErr(p.ws.BroadcastDiscoveryUpdate(&DiscoveryUpdateMessage{
			JobID: j.jobID.String(), Network: j.network, Status: db.DiscoveryJobStatusRunning,
		}))
		return
	}
	if j, ok := asScanJob(job); ok {
		msg := &ScanUpdateMessage{ScanID: j.ID(), Target: j.Target(), Status: db.ScanJobStatusRunning}
		p.logErr(p.ws.BroadcastScanUpdate(msg))
		p.publishWebhook(services.EventScanStarted, msg)
	}
}

// JobFinished implements scanning.JobObserver.
func (p *ActivityPublisher) JobFinished(job scanning.Job, err error) {
	switch j := job.(type) {
	case *discoveryJob:
		// Reading the diff takes several queries; JobObserver must not block
		// the worker, so build and send the update in the background. This
		// goroutine is not tracked: a discovery that ends during shutdown may
		// publish after the webhook service has closed, and that webhook is
		// dropped (logged). The job's row still records the outcome.
		p.spawn(func() {
			p.publishDiscoveryFinished(p.discoveryFinished(j.jobID, j.network, j.hostsFound, j.database, err))
		})
	default:
		if sj, ok := asScanJob(job); ok {
			if msg := scanFinished(sj, err); msg != nil {
				p.logErr(p.ws.BroadcastScanUpdate(msg))
				p.publishWebhook(services.EventScanCompleted, msg)
			}
		}
	}
}

// scanFinished builds the completed or failed update for a scan job. It
// returns nil for a job that ended without error or result: the dispatcher
// skips a scan that was cancelled or deleted while it waited.
func scanFinished(j scanResulter, err error) *ScanUpdateMessage {
	msg := &ScanUpdateMessage{ScanID: j.ID(), Target: j.Target(), Status: db.ScanJobStatusCompleted}
	if err != nil {
		msg.Status = db.ScanJobStatusFailed
		msg.Error = err.Error()
		return msg
	}
	res := j.Result()
	if res == nil {
		return nil
	}
	msg.Progress = progressComplete
	msg.ResultsCount = res.Stats.Up
	return msg
}

// discoveryReader reads a discovery job and its diff.
type discoveryReader interface {
	GetDiscoveryJob(ctx context.Context, id uuid.UUID) (*db.DiscoveryJob, error)
	GetDiscoveryDiff(ctx context.Context, jobID uuid.UUID) (*db.DiscoveryDiff, error)
}

// discoveryFinished builds the completed or failed update for a discovery
// job. The job's row has the last word, so that the update and the webhook
// agree with it: a job a user stopped is failed there however its run ended.
// err and hostsFound, what the run itself reported, are used when the row
// cannot be read (or reader is nil) or is still running. It returns nil for a
// job that has been deleted. A completed update carries the job's diff counts;
// if the diff cannot be read the update is still sent, without them.
func (p *ActivityPublisher) discoveryFinished(
	jobID uuid.UUID, network string, hostsFound int, reader discoveryReader, err error,
) *DiscoveryUpdateMessage {
	ctx, cancel := context.WithTimeout(context.Background(), activityDiffTimeout)
	defer cancel()

	msg := &DiscoveryUpdateMessage{JobID: jobID.String(), Network: network, Status: db.DiscoveryJobStatusCompleted}
	if err != nil {
		msg.Status, msg.Error = db.DiscoveryJobStatusFailed, err.Error()
		if stderrors.Is(err, errDiscoveryStoppedByUser) {
			msg.Error = discoveryStoppedByUser
		}
	}
	if reader != nil {
		job, rowErr := reader.GetDiscoveryJob(ctx, jobID)
		switch {
		case apierrors.IsNotFound(rowErr):
			return nil
		case rowErr != nil:
			p.logger.Warn("Could not read discovery job for activity update", "job_id", jobID, "error", rowErr)
		case job.Status == db.DiscoveryJobStatusFailed:
			msg.Status = job.Status
			if reason := stringValue(job.ErrorMessage); reason != "" {
				msg.Error = reason
			}
		case job.Status == db.DiscoveryJobStatusCompleted:
			msg.Status, msg.Error, hostsFound = job.Status, "", job.HostsDiscovered
		}
	}
	if msg.Status != db.DiscoveryJobStatusCompleted {
		return msg
	}

	msg.Progress = progressComplete
	msg.HostsFound = hostsFound
	if reader == nil {
		return msg
	}
	diff, diffErr := reader.GetDiscoveryDiff(ctx, jobID)
	if diffErr != nil {
		p.logger.Warn("Could not read discovery diff for activity update",
			"job_id", jobID, "error", diffErr)
		return msg
	}
	msg.NewHosts = len(diff.NewHosts)
	msg.GoneHosts = len(diff.GoneHosts)
	msg.ChangedHosts = len(diff.ChangedHosts)
	return msg
}

// publishDiscoveryFinished sends a discovery's final update to the feed and
// to discovery.completed subscribers. A nil msg sends nothing.
func (p *ActivityPublisher) publishDiscoveryFinished(msg *DiscoveryUpdateMessage) {
	if msg == nil {
		return
	}
	p.logErr(p.ws.BroadcastDiscoveryUpdate(msg))
	p.publishWebhook(services.EventDiscoveryCompleted, msg)
}

// DiscoveryStarted implements discovery.JobObserver for discoveries the
// engine runs itself (scheduled discoveries), outside the scan queue.
func (p *ActivityPublisher) DiscoveryStarted(job *db.DiscoveryJob) {
	p.logErr(p.ws.BroadcastDiscoveryUpdate(&DiscoveryUpdateMessage{
		JobID: job.ID.String(), Network: job.Network.String(), Status: db.DiscoveryJobStatusRunning,
	}))
}

// DiscoveryFinished implements discovery.JobObserver. It is called on the
// engine's discovery goroutine, so the diff is read inline.
func (p *ActivityPublisher) DiscoveryFinished(job *db.DiscoveryJob, err error) {
	if err == nil && job.Status == db.DiscoveryJobStatusFailed {
		err = fmt.Errorf("discovery failed")
	}
	p.publishDiscoveryFinished(
		p.discoveryFinished(job.ID, job.Network.String(), job.HostsDiscovered, p.discoveries, err))
}

// PublishHostStatusChange broadcasts a host status transition reported by
// the database (see db.ListenHostStatusChanges). ChangedAt is sent in UTC,
// as GET /activity does, so the UI can match the two by timestamp: the
// trigger's JSON carries the database session's time zone offset.
func (p *ActivityPublisher) PublishHostStatusChange(c db.HostStatusChange) {
	msg := &HostStatusMessage{
		HostID: c.HostID, IPAddress: c.IPAddress,
		OldStatus: c.OldStatus, NewStatus: c.NewStatus, ChangedAt: c.ChangedAt.UTC(),
	}
	p.logErr(p.ws.BroadcastHostStatusChange(msg))
	if eventType, ok := hostStatusWebhookEvent(c.OldStatus, c.NewStatus); ok {
		p.publishWebhook(eventType, msg)
	}
}

// hostStatusWebhookEvent maps a host status transition to a webhook event:
// host.online when a host comes up, host.offline when an online (or
// unknown) host goes down or gone. down to gone is not a new outage, and
// transitions to unknown have no event.
func hostStatusWebhookEvent(oldStatus, newStatus string) (string, bool) {
	switch newStatus {
	case db.HostStatusUp:
		return services.EventHostOnline, oldStatus != db.HostStatusUp
	case db.HostStatusDown, db.HostStatusGone:
		offline := oldStatus == db.HostStatusDown || oldStatus == db.HostStatusGone
		return services.EventHostOffline, !offline
	default:
		return "", false
	}
}

func (p *ActivityPublisher) logErr(err error) {
	if err != nil {
		p.logger.Debug("Activity update not sent", "error", err)
	}
}

// ActivityStore reads recent activity history.
type ActivityStore interface {
	ListRecentActivity(ctx context.Context, limit int) ([]db.ActivityEvent, error)
}

// ActivityHandler serves GET /api/v1/activity.
type ActivityHandler struct {
	store  ActivityStore
	logger *slog.Logger
}

// NewActivityHandler creates an ActivityHandler.
func NewActivityHandler(store ActivityStore, logger *slog.Logger) *ActivityHandler {
	return &ActivityHandler{store: store, logger: logger.With("handler", "activity")}
}

// ActivityResponse is the body of GET /api/v1/activity.
type ActivityResponse struct {
	// Events are newest first, in the same envelope and data shapes as the
	// /ws messages: scan_update, discovery_update and host_status_change.
	Events []WebSocketMessage `json:"events"`
}

// ActivityEvent documents one event of the activity list for the API spec. The
// handler writes WebSocketMessage values; this names what their Data holds.
type ActivityEvent struct {
	Type      string            `json:"type" enums:"scan_update,discovery_update,host_status_change"`
	Timestamp time.Time         `json:"timestamp"`
	Data      ActivityEventData `json:"data"`
	RequestID string            `json:"request_id,omitempty"`
}

// ActivityEventData lists every field of the three message types an event's
// Data can be (ScanUpdateMessage, DiscoveryUpdateMessage, HostStatusMessage).
// Type says which one, and only that one's fields are set. A test keeps this
// in step with those types.
type ActivityEventData struct {
	// scan_update and discovery_update
	Status   string  `json:"status,omitempty" enums:"queued,running,completed,failed"`
	Progress float64 `json:"progress,omitempty"`
	Message  string  `json:"message,omitempty"`
	Error    string  `json:"error,omitempty"`

	// scan_update
	ScanID       string     `json:"scan_id,omitempty"`
	Target       string     `json:"target,omitempty"`
	StartTime    *time.Time `json:"start_time,omitempty"`
	EndTime      *time.Time `json:"end_time,omitempty"`
	ResultsCount int        `json:"results_count,omitempty"`

	// discovery_update
	JobID        string `json:"job_id,omitempty"`
	Network      string `json:"network,omitempty"`
	HostsFound   int    `json:"hosts_found,omitempty"`
	NewHosts     int    `json:"new_hosts,omitempty"`
	GoneHosts    int    `json:"gone_hosts,omitempty"`
	ChangedHosts int    `json:"changed_hosts,omitempty"`

	// host_status_change
	HostID    string     `json:"host_id,omitempty"`
	IPAddress string     `json:"ip_address,omitempty"`
	OldStatus string     `json:"old_status,omitempty"`
	NewStatus string     `json:"new_status,omitempty"`
	ChangedAt *time.Time `json:"changed_at,omitempty"`
}

// ListActivity handles GET /api/v1/activity.
//
//	@Summary	List recent activity
//	@Description	Returns the most recent scan, discovery and host status events, newest first.
//	@Description	Each event has the same shape as the matching /ws message. Scans and
//	@Description	discoveries appear once, in their latest state.
//	@Tags	Activity
//	@Produce	json
//	@Param	limit  query    int  false  "Maximum events (default 50, max 200)"
//	@Success	200 {object} ActivityResponse{events=[]ActivityEvent}
//	@Failure	400    {object} ErrorResponse
//	@Failure	500    {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/activity [get]
//	@ID	listActivity
func (h *ActivityHandler) ListActivity(w http.ResponseWriter, r *http.Request) {
	limit, err := getQueryParamInt(r, queryParamLimit, defaultActivityLimit)
	if err != nil || limit < 1 {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("limit must be a positive integer"))
		return
	}
	limit = min(limit, maxActivityLimit)

	events, err := h.store.ListRecentActivity(r.Context(), limit)
	if err != nil {
		h.logger.Error("Failed to list recent activity", "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to list recent activity"))
		return
	}

	resp := ActivityResponse{Events: make([]WebSocketMessage, 0, len(events))}
	for i := range events {
		if msg, ok := activityEventToMessage(&events[i]); ok {
			resp.Events = append(resp.Events, msg)
		}
	}
	writeJSON(w, r, http.StatusOK, resp)
}

// activityEventToMessage converts a history row into the WebSocket message
// the live feed would have sent for it. Unknown kinds are skipped.
func activityEventToMessage(ev *db.ActivityEvent) (WebSocketMessage, bool) {
	msg := WebSocketMessage{Timestamp: ev.At.UTC()}
	switch ev.Kind {
	case db.ActivityKindScan:
		msg.Type = wsTypeScanUpdate
		msg.Data = &ScanUpdateMessage{ScanID: ev.ID, Target: ev.Target, Status: ev.Status, Error: ev.Error}
	case db.ActivityKindDiscovery:
		msg.Type = wsTypeDiscoveryUpdate
		msg.Data = &DiscoveryUpdateMessage{
			JobID: ev.ID, Network: ev.Target, Status: ev.Status,
			HostsFound: ev.HostsFound, NewHosts: ev.NewHosts, GoneHosts: ev.GoneHosts,
		}
	case db.ActivityKindHostStatus:
		msg.Type = wsTypeHostStatusChange
		msg.Data = &HostStatusMessage{
			HostID: ev.ID, IPAddress: ev.Target,
			OldStatus: ev.OldStatus, NewStatus: ev.NewStatus, ChangedAt: ev.At.UTC(),
		}
	default:
		return WebSocketMessage{}, false
	}
	return msg, true
}
