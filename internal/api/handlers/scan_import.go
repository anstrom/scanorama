package handlers

import (
	"context"
	stderrors "errors"
	"fmt"
	"net/http"
	"time"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
	"github.com/anstrom/scanorama/internal/services"
)

// ScanImporter records a scan that another machine ran, and marks the
// inventory for one that is about to run.
type ScanImporter interface {
	ImportSnapshot(ctx context.Context) (string, error)
	ImportScan(ctx context.Context, input services.ImportScanInput) (*db.Scan, error)
}

// scanImportTransferTimeout is how long a scan import may take to send and
// to be answered. A report of several megabytes over a slow link takes
// longer than the server's read and write timeouts allow a request.
const scanImportTransferTimeout = 2 * time.Minute

// SetScanImporter configures the service that stores imported scans. Without
// one (a server with no database) scans cannot be imported.
func (h *ScanHandler) SetScanImporter(i ScanImporter) {
	h.importer = i
}

// ScanImportRequest is a scan another machine ran with its own nmap.
type ScanImportRequest struct {
	// Name is the scan's name; when empty the scan is named after its targets.
	Name string `json:"name,omitempty" example:"Remote scan from laptop"`
	// Targets are the targets nmap was given.
	Targets []string `json:"targets" example:"10.0.5.0/24"`
	// ScanType is the scan type nmap ran.
	ScanType string `json:"scan_type" enums:"connect,syn,ack,udp,aggressive,comprehensive"`
	// Ports is the port specification nmap was given; empty for nmap's default ports.
	Ports       string `json:"ports,omitempty" example:"22,80,443"`
	OSDetection bool   `json:"os_detection,omitempty"`
	// NmapXML is nmap's XML report (the output of -oX).
	NmapXML string `json:"nmap_xml"`
	// Snapshot is what GET /scans/import/snapshot returned before nmap ran.
	Snapshot string `json:"snapshot" example:"731:740:735"`
}

// ScanImportSnapshotResponse marks the server's inventory at one moment.
type ScanImportSnapshotResponse struct {
	// Snapshot is sent back, unchanged, with the report of the scan that follows.
	Snapshot string `json:"snapshot" example:"731:740:735"`
}

// GetScanImportSnapshot handles GET /api/v1/scans/import/snapshot.
//
//	@Summary	Mark the inventory before a remote scan
//	@Description	Get a mark of the server's inventory at this moment. A scanner on another machine
//	@Description	(scanorama scan --local) asks for it before it runs nmap and sends it back with the report
//	@Description	(POST /scans/import). The server then leaves out the results for any address that changed
//	@Description	hands after the mark, however late the report arrives.
//	@Tags	Scans
//	@Produce	json
//	@Success	200 {object} ScanImportSnapshotResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse "Scans cannot be imported on this server"
//	@Security	ApiKeyAuth
//	@Router	/scans/import/snapshot [get]
//	@ID	getScanImportSnapshot
func (h *ScanHandler) GetScanImportSnapshot(w http.ResponseWriter, r *http.Request) {
	if h.importer == nil {
		writeError(w, r, http.StatusServiceUnavailable, services.ErrScanImportUnavailable)
		return
	}
	snapshot, err := h.importer.ImportSnapshot(r.Context())
	if err != nil {
		if stderrors.Is(err, services.ErrScanImportUnavailable) {
			writeError(w, r, http.StatusServiceUnavailable, err)
			return
		}
		h.logger.Error("Failed to take a scan snapshot",
			"request_id", getRequestIDFromContext(r.Context()), "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to take a scan snapshot"))
		return
	}
	writeJSON(w, r, http.StatusOK, ScanImportSnapshotResponse{Snapshot: snapshot})
}

// ImportScan handles POST /api/v1/scans/import — record a scan run elsewhere.
//
//	@Summary	Import a remote scan
//	@Description	Record a scan that another machine ran with its own nmap, from nmap's XML report
//	@Description	(scanorama scan --local sends it). The scan gets the source "remote" and is returned
//	@Description	running: its results are stored in the background and it then becomes completed or failed,
//	@Description	so poll GET /scans/{scanId} as for a scan started here. Hosts that an enabled exclusion covers
//	@Description	are left out, and so are the results for an address that changed hands after the snapshot
//	@Description	(GET /scans/import/snapshot, asked before nmap ran). The server does not probe the hosts of
//	@Description	an imported scan itself: it stores what the report says. The request body, report included,
//	@Description	may be at most the server's api.max_request_size (10 MB unless configured).
//	@Description	Returns 400 when the snapshot is missing or not one this server gave, the report is not
//	@Description	nmap XML, nmap ended it with an error, or it has hosts outside the targets (checked when
//	@Description	every target is an address or a CIDR).
//	@Tags	Scans
//	@Accept	json
//	@Produce	json
//	@Param	scan body ScanImportRequest true "What was scanned, and nmap's report"
//	@Success	201 {object} ScanResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	401 {object} ErrorResponse
//	@Failure	413 {object} ErrorResponse "The request body is over the server's limit"
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse "Scans cannot be imported on this server"
//	@Security	ApiKeyAuth
//	@Router	/scans/import [post]
//	@ID	importScan
func (h *ScanHandler) ImportScan(w http.ResponseWriter, r *http.Request) {
	requestID := getRequestIDFromContext(r.Context())

	// A writer that cannot move its deadlines (a test recorder) has none.
	transfer := http.NewResponseController(w)
	deadline := time.Now().Add(scanImportTransferTimeout)
	_ = transfer.SetReadDeadline(deadline)
	_ = transfer.SetWriteDeadline(deadline)

	var req ScanImportRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := scanning.ValidateTargetFamilies(req.Targets...); err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if req.NmapXML == "" {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("nmap_xml is required"))
		return
	}
	if h.importer == nil {
		writeError(w, r, http.StatusServiceUnavailable, services.ErrScanImportUnavailable)
		return
	}

	scan, err := h.importer.ImportScan(r.Context(), services.ImportScanInput{
		Name:        req.Name,
		Targets:     req.Targets,
		Ports:       req.Ports,
		ScanType:    req.ScanType,
		OSDetection: req.OSDetection,
		Report:      []byte(req.NmapXML),
		Snapshot:    req.Snapshot,
	})
	if err != nil {
		if errors.IsCode(err, errors.CodeValidation) {
			writeError(w, r, http.StatusBadRequest, err)
			return
		}
		if stderrors.Is(err, services.ErrScanImportUnavailable) {
			writeError(w, r, http.StatusServiceUnavailable, err)
			return
		}
		h.logger.Error("Failed to import scan", "request_id", requestID, "error", err)
		writeError(w, r, http.StatusInternalServerError, fmt.Errorf("failed to import scan: %w", err))
		return
	}

	h.logger.Info("Scan imported", "request_id", requestID, "scan_id", scan.ID, "targets", len(req.Targets))
	writeJSON(w, r, http.StatusCreated, h.scanToResponse(scan))

	if h.metrics != nil {
		h.metrics.Counter("api_scans_imported_total", map[string]string{
			labelScanType: scan.ScanType,
		})
	}
}
