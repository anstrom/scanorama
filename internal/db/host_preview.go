package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
)

// HostDecision identifies one proposed change. Only a merge has a source host.
type HostDecision struct {
	Action       string     `json:"action" validate:"required" enums:"merge,same_host,new_host"`
	SourceHostID *uuid.UUID `json:"source_host_id,omitempty"`
	MAC          string     `json:"mac,omitempty"`
}

func (d *HostDecision) Validate(target uuid.UUID) error {
	if d.Action == "merge" {
		if d.SourceHostID == nil || *d.SourceHostID == uuid.Nil || *d.SourceHostID == target || d.MAC != "" {
			return apierrors.NewScanError(apierrors.CodeValidation, "merge requires a different source host and no MAC")
		}
		return nil
	}
	if d.SourceHostID != nil || (d.Action != MACConflictActionSameHost && d.Action != MACConflictActionNewHost) {
		return apierrors.NewScanError(apierrors.CodeValidation, "expected a merge or MAC conflict resolution")
	}
	mac, err := normalizeMACParam(d.MAC)
	if err != nil {
		return err
	}
	d.MAC = mac
	return nil
}

// PreviewHost omits transient IDs and times allocated by a trial replacement.
type PreviewHost struct {
	IPAddress             string                `json:"ip_address" validate:"required"`
	IPVacated             bool                  `json:"ip_vacated"`
	Status                string                `json:"status"`
	MAC                   string                `json:"mac_address"`
	MACSource             string                `json:"mac_source"`
	Vendor                string                `json:"vendor"`
	Hostname              string                `json:"hostname"`
	CustomName            string                `json:"custom_name"`
	DeviceType            string                `json:"device_type"`
	Tags                  []string              `json:"tags" validate:"required"`
	Notes                 string                `json:"notes"`
	IsVIP                 bool                  `json:"is_vip"`
	IgnoreScanning        bool                  `json:"ignore_scanning"`
	ExcludeScheduledScans bool                  `json:"exclude_scheduled_scans"`
	PendingMACConflicts   int                   `json:"pending_mac_conflicts"`
	Identity              identity.HostIdentity `json:"identity" validate:"required"`
}

// HostDecisionPreview compares the current host with a duplicate or a report.
// Result is the surviving host or the new occupant. Only a replacement vacates a host.
type HostDecisionPreview struct {
	Current   *PreviewHost     `json:"current" validate:"required"`
	Duplicate *PreviewHost     `json:"duplicate,omitempty"`
	Report    *HostMACConflict `json:"report,omitempty"`
	Result    *PreviewHost     `json:"result" validate:"required"`
	Vacated   *PreviewHost     `json:"vacated,omitempty"`
}

const previewTimeout = 2 * time.Second

// Only these transient failures allow confirmation without a preview.
var (
	ErrPreviewBusy    = errors.New("host is being updated")
	ErrPreviewTimeout = errors.New("host preview timed out")
)

// PreviewHostDecision uses one snapshot for the comparison and the actual writes.
// No path commits. Keep the catalog lookup outside and bound both lock waits and
// the entire transaction, including the reads after taking the host locks.
func (r *IdentityRepository) PreviewHostDecision(
	ctx context.Context, id uuid.UUID, d HostDecision, catalog SupportCatalog,
) (*HostDecisionPreview, error) {
	if err := d.Validate(id); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	preview, err := r.previewDecision(ctx, id, d, catalog)
	if err == nil {
		return preview, nil
	}
	// Keep retryable errors local to previews. Confirmation and other writers
	// have no preview deadline and must still report their own errors.
	pg := pq.As(err)
	if pg != nil && (pg.Code == pqerror.LockNotAvailable || pg.Code == pqerror.TRSerializationFailure) {
		return nil, ErrPreviewBusy
	}
	// lib/pq may report query_canceled rather than the context deadline.
	canceled := (pg != nil && pg.Code == pqerror.QueryCanceled) ||
		errors.Is(err, context.Canceled) || errors.Is(err, sql.ErrTxDone)
	if errors.Is(err, context.DeadlineExceeded) || (canceled && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return nil, ErrPreviewTimeout
	}
	return nil, err
}

func (r *IdentityRepository) previewDecision(
	ctx context.Context, id uuid.UUID, d HostDecision, catalog SupportCatalog,
) (*HostDecisionPreview, error) {
	tx, err := r.database.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, sanitizeDBError("begin host preview", err)
	}
	defer rollbackTx(tx)
	if _, err = tx.ExecContext(ctx, `SET LOCAL lock_timeout = '150ms'`); err != nil {
		return nil, sanitizeDBError("bound host preview locks", err)
	}
	ids := []uuid.UUID{id}
	if d.SourceHostID != nil {
		ids = append(ids, *d.SourceHostID)
	}
	at := time.Now()
	before, err := r.previewHosts(ctx, tx, ids, catalog, at)
	if err != nil {
		return nil, err
	}
	p := &HostDecisionPreview{Current: before[id]}
	resultID, err := p.apply(ctx, tx, id, d, before)
	if err != nil {
		return nil, err
	}
	hosts := NewHostRepository(r.database.WithIdentityCatalog(func(context.Context) (SupportCatalog, error) {
		return catalog, nil
	}))
	_, err = hosts.refreshDeviceTypesTx(ctx, tx.Tx, []uuid.UUID{resultID},
		func() time.Time { return at }, lockForDeviceTypeSQL)
	if err != nil {
		return nil, err
	}
	ids = []uuid.UUID{resultID}
	if resultID != id {
		ids = append(ids, id)
	}
	after, err := r.previewHosts(ctx, tx, ids, catalog, at)
	if err != nil {
		return nil, err
	}
	p.Result = after[resultID]
	if resultID != id {
		p.Vacated = after[id]
	}
	return p, nil
}

func (p *HostDecisionPreview) apply(
	ctx context.Context, tx *sqlx.Tx, id uuid.UUID, d HostDecision, before map[uuid.UUID]*PreviewHost,
) (uuid.UUID, error) {
	if d.SourceHostID != nil {
		p.Duplicate = before[*d.SourceHostID]
		return id, mergeHostsTx(ctx, tx, id, *d.SourceHostID)
	}
	report, err := previewReport(ctx, tx, id, d.MAC)
	if err != nil {
		return uuid.Nil, err
	}
	p.Report = report
	res, err := resolveMACConflictTx(ctx, tx, id, d.MAC, d.Action)
	if err != nil {
		return uuid.Nil, err
	}
	if res.NewHostID != nil {
		return *res.NewHostID, nil
	}
	return id, nil
}

func previewReport(ctx context.Context, tx *sqlx.Tx, id uuid.UUID, mac string) (*HostMACConflict, error) {
	var report HostMACConflict
	err := tx.GetContext(ctx, &report, `SELECT host_id, reported_mac::text, vendor, first_seen, last_seen
		FROM host_mac_conflicts WHERE host_id=$1 AND reported_mac=$2::macaddr`, id, mac)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierrors.NewScanError(apierrors.CodeNotFound, "MAC conflict not found")
	}
	if err != nil {
		return nil, sanitizeDBError("read proposed MAC", err)
	}
	return &report, nil
}

func (r *IdentityRepository) previewHosts(ctx context.Context, tx *sqlx.Tx, ids []uuid.UUID,
	catalog SupportCatalog, at time.Time) (
	map[uuid.UUID]*PreviewHost, error,
) {
	page, err := r.readResolverInputs(ctx, tx.Tx, ids, at, catalog.Rules)
	if err != nil {
		return nil, fmt.Errorf("identify preview hosts: %w", err)
	}
	answers := page.Identities(catalog)
	hosts := make(map[uuid.UUID]*PreviewHost, len(ids))
	for _, id := range ids {
		answer, ok := answers[id]
		if !ok {
			return nil, apierrors.ErrNotFoundWithID("host", id.String())
		}
		h := &PreviewHost{Identity: answer}
		err := tx.QueryRowContext(ctx, `SELECT host(ip_address),ip_vacated,COALESCE(status,'unknown'),
			COALESCE(mac_address::text,''),COALESCE(mac_source,''),COALESCE(vendor,''),
			COALESCE(hostname,''),COALESCE(custom_name,''),COALESCE(device_type,'unknown'),
			tags,COALESCE(notes,''),is_vip,COALESCE(ignore_scanning,false),exclude_scheduled_scans,
			(SELECT COUNT(*) FROM host_mac_conflicts WHERE host_id=$1)
			FROM hosts WHERE id=$1`, id).Scan(&h.IPAddress, &h.IPVacated, &h.Status, &h.MAC, &h.MACSource,
			&h.Vendor, &h.Hostname, &h.CustomName, &h.DeviceType, pq.Array(&h.Tags), &h.Notes,
			&h.IsVIP, &h.IgnoreScanning, &h.ExcludeScheduledScans, &h.PendingMACConflicts)
		if err != nil {
			return nil, sanitizeDBError("read preview host", err)
		}
		hosts[id] = h
	}
	return hosts, nil
}
