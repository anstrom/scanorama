package handlers

import (
	"context"
	stderrors "errors"
	"fmt"
	"net/http"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/discovery"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// DiscoveryImporter stores a host-discovery sweep that another machine ran.
type DiscoveryImporter interface {
	ImportReport(ctx context.Context, in discovery.ImportInput) (*db.DiscoveryJob, error)
}

// discoveryImportTransferTimeout is how long a discovery import may take to
// send. A report of several megabytes over a slow link takes longer than the
// server's read timeout allows a request.
const discoveryImportTransferTimeout = 2 * time.Minute

// WithImporter sets what stores the sweeps other machines send. Without one
// (and without an engine) sweeps cannot be imported.
func (h *DiscoveryHandler) WithImporter(i DiscoveryImporter) *DiscoveryHandler {
	h.importer = i
	return h
}

// DiscoveryImportRequest is a host-discovery sweep another machine ran with
// its own nmap.
type DiscoveryImportRequest struct {
	// Network is the network that was swept, as a CIDR.
	Network string `json:"network" example:"10.0.5.0/24"`
	// Method is the discovery method nmap ran. tcp_connect is accepted as an
	// alias for tcp.
	Method string `json:"method" enums:"ping,tcp,arp,icmp"`
	// Unprivileged says that nmap ran without raw sockets: it sent TCP connect
	// probes only and reported no MAC addresses.
	Unprivileged bool `json:"unprivileged,omitempty"`
	// Partial says that the sweep did not probe every address of the network
	// that is not excluded. Hosts it did not find are then not marked gone.
	Partial bool `json:"partial,omitempty"`
	// NmapXML is nmap's XML report (the output of -oX).
	NmapXML string `json:"nmap_xml"`
}

// ImportDiscovery handles POST /api/v1/discovery/import — store a sweep run elsewhere.
//
//	@Summary	Import a remote discovery
//	@Description	Store a host-discovery sweep that another machine ran with its own nmap, from nmap's XML
//	@Description	report (scanorama discover --local sends it). The hosts are stored as after a discovery run
//	@Description	by the server, with the MAC addresses and vendors nmap reported, and the finished job is
//	@Description	returned with remote set. Hosts of the network that did not answer are marked gone unless
//	@Description	the sweep was unprivileged with the ping, icmp or arp method, found no host, or was partial:
//	@Description	partial is set, the network has more than 10000 addresses, or the report counts fewer hosts
//	@Description	than the network has addresses that are not excluded.
//	@Description	Hosts that an enabled exclusion covers are left out. The request body, report included, may be
//	@Description	at most the server's api.max_request_size (10 MB unless configured).
//	@Description	Returns 400 when the report is not nmap XML, nmap ended it with an error, or it has hosts
//	@Description	outside the network, and 409 when a discovery of the network is running, the network is a
//	@Description	registered one with discovery disabled, or the job was stopped before its results were stored.
//	@Tags	Discovery
//	@Accept	json
//	@Produce	json
//	@Param	discovery body DiscoveryImportRequest true "What was swept, and nmap's report"
//	@Success	201 {object} DiscoveryResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse "A discovery of the network is running, or its discovery is disabled"
//	@Failure	413 {object} ErrorResponse "The request body is over the server's limit"
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse "Discoveries cannot be imported on this server"
//	@Security	ApiKeyAuth
//	@Router	/discovery/import [post]
//	@ID	importDiscovery
func (h *DiscoveryHandler) ImportDiscovery(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	// The results are stored before the answer is written, so the answer may
	// take as long as the report and the storing together. A writer that
	// cannot move its deadlines (a test recorder) has none.
	transfer := http.NewResponseController(w)
	received := time.Now().Add(discoveryImportTransferTimeout)
	_ = transfer.SetReadDeadline(received)
	_ = transfer.SetWriteDeadline(received.Add(discovery.ImportStoreTimeout))

	var req DiscoveryImportRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if req.NmapXML == "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("nmap_xml is required"))
		return
	}
	if h.importer == nil {
		writeError(w, r, http.StatusServiceUnavailable, discovery.ErrImportUnavailable)
		return
	}

	job, err := h.importer.ImportReport(r.Context(), discovery.ImportInput{
		Network:      req.Network,
		Method:       req.Method,
		Unprivileged: req.Unprivileged,
		Partial:      req.Partial,
		Report:       []byte(req.NmapXML),
	})
	if err != nil {
		h.writeImportError(w, r, &req, err)
		return
	}

	h.logger.Info("Discovery imported",
		"request_id", requestID, "job_id", job.ID, "network", job.Network.String(), "hosts", job.HostsDiscovered)
	writeJSON(w, r, http.StatusCreated, h.discoveryToResponse(job))

	if h.metrics != nil {
		h.metrics.Counter("api_discovery_jobs_imported_total", nil)
	}
}

// writeImportError answers a failed discovery import.
func (h *DiscoveryHandler) writeImportError(
	w http.ResponseWriter, r *http.Request, req *DiscoveryImportRequest, err error,
) {
	switch {
	case stderrors.Is(err, discovery.ErrImportHostLookup):
		writeError(w, r, http.StatusInternalServerError, discovery.ErrImportHostLookup)
	case stderrors.Is(err, discovery.ErrImportHostWrite):
		writeError(w, r, http.StatusInternalServerError, discovery.ErrImportHostWrite)
	case apierrors.IsCode(err, apierrors.CodeValidation):
		writeError(w, r, http.StatusBadRequest, err)
	case stderrors.Is(err, db.ErrDiscoveryAlreadyRunning):
		writeError(w, r, http.StatusConflict, fmt.Errorf(
			"network %s already has a discovery job running; send the sweep again when it has finished", req.Network))
	case stderrors.Is(err, discovery.ErrNetworkDiscoveryDisabled):
		writeError(w, r, http.StatusConflict, fmt.Errorf(
			"network %s has discovery disabled; enable it before sending a sweep of it", req.Network))
	case stderrors.Is(err, discovery.ErrJobNotRunning):
		writeError(w, r, http.StatusConflict, fmt.Errorf(
			"the discovery was stopped before its results were stored; nothing of the sweep was stored"))
	case stderrors.Is(err, discovery.ErrImportUnavailable):
		writeError(w, r, http.StatusServiceUnavailable, err)
	default:
		h.logger.Error("Failed to import discovery",
			"request_id", getRequestIDFromContext(r.Context()), "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to import discovery"))
	}
}

// ImportMDNS enriches hosts without changing their reachability.
// @Summary Import local mDNS service observations
// @Description Save advertised services for known, unambiguous hosts. Exclusions apply. Missing hosts are unchanged.
// @Tags Discovery
// @Accept json
// @Produce json
// @Param report body discovery.MDNSReport true "Service observations with the pre-browse scan snapshot"
// @Success 200 {object} discovery.MDNSResult
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Failure 503 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /discovery/mdns [post]
// @ID importMDNS
func (h *DiscoveryHandler) ImportMDNS(w http.ResponseWriter, r *http.Request) {
	var req discovery.MDNSReport
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if h.engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, discovery.ErrImportUnavailable)
		return
	}
	result, err := h.engine.ImportMDNS(r.Context(), req)
	if err != nil {
		h.writeImportError(w, r, &DiscoveryImportRequest{Network: req.Network}, err)
		return
	}
	writeJSON(w, r, http.StatusOK, result)
}
