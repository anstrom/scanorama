package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

const combineSmartScansParam = "combine_smart_scans"

// ScanRowDetails is what a list with combine_smart_scans=true adds to a scan.
// Other responses leave it out.
type ScanRowDetails struct {
	// Host is the device a scan of one address belongs to, if that is known.
	Host        *ScanRowHost `json:"host,omitempty"`
	NetworkName string       `json:"network_name,omitempty"`
	ProfileName string       `json:"profile_name,omitempty"`
	// StartedBy is left out when nothing is known about it.
	StartedBy *ScanStarter  `json:"started_by,omitempty"`
	SmartScan *ScanRowSmart `json:"smart_scan,omitempty"`
}

// ScanRowHost names the device of a scan as the host list does.
type ScanRowHost struct {
	ID uuid.UUID `json:"id"`
	db.HostName
}

// ScanStarter is who or what started a scan.
type ScanStarter struct {
	Kind string `json:"kind" enums:"user,api_key,schedule,follow_up,remote"`
	// Name is the user's, key's or schedule's name; empty if it has none.
	Name string `json:"name"`
	// You is true when the signed-in user started the scan.
	You bool `json:"you"`
}

// ScanRowSmart is set for Smart Scans.
type ScanRowSmart struct {
	// Combined is true for all steps of one Smart Scan as one row. The row's id is
	// then the Smart Scan's and names no scan; last_scan_id names its newest step.
	Combined   bool       `json:"combined"`
	LastScanID *uuid.UUID `json:"last_scan_id,omitempty"`
	// Run is true while its report is stored; the item's id is then the run_id of the report.
	Run bool `json:"run"`
	// Stage is the step a single, not combined scan made.
	Stage string `json:"stage,omitempty"`
	// Step and Steps are set while a run with a known number of steps is under way.
	Step  int `json:"step,omitempty"`
	Steps int `json:"steps,omitempty"`
}

func combinesSmartScans(r *http.Request) bool {
	combine, _ := strconv.ParseBool(r.URL.Query().Get(combineSmartScansParam))
	return combine
}

// validateScanRowParams checks the parameters that only the combined list has,
// and the one it does not have.
func validateScanRowParams(r *http.Request) error {
	if err := validateBoolParam(r, combineSmartScansParam); err != nil {
		return err
	}
	kind := r.URL.Query().Get("kind")
	switch kind {
	case "", db.ScanKindSmart, db.ScanKindDevice, db.ScanKindNetwork:
	default:
		return fmt.Errorf("unknown kind %q: must be one of smart, device, network", kind)
	}
	if !combinesSmartScans(r) {
		if kind != "" {
			return fmt.Errorf("kind needs %s=true", combineSmartScansParam)
		}
		return nil
	}
	if unresolved, _ := strconv.ParseBool(r.URL.Query().Get("unresolved")); unresolved {
		return fmt.Errorf("unresolved applies to single scans and cannot be used with %s", combineSmartScansParam)
	}
	return nil
}

// scanRowFilters reads the filters of the combined list. A search also finds
// the scans of the devices it names.
func (h *ScanHandler) scanRowFilters(r *http.Request) (*db.ScanRowFilters, error) {
	filters := &db.ScanRowFilters{ScanFilters: h.getScanFilters(r), Kind: r.URL.Query().Get("kind")}
	if filters.Search == "" {
		return filters, nil
	}
	var err error
	filters.HostIDs, err = h.names.Matching(r.Context(), filters.Search)
	return filters, err
}

func (h *ScanHandler) listScanRows(w http.ResponseWriter, r *http.Request) {
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := db.StartInventory(r.Context()); err != nil {
		InventoryError(w, r, h.logger, err)
		return
	}
	filters, err := h.scanRowFilters(r)
	if err != nil {
		handleDatabaseError(w, r, err, "list", entityTypeScans, h.logger)
		return
	}
	rows, total, err := h.service.ListScanRows(r.Context(), filters, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, "list", entityTypeScans, h.logger)
		return
	}
	scans, err := h.scanRowsToResponse(r.Context(), rows)
	if err != nil {
		handleDatabaseError(w, r, err, "list", entityTypeScans, h.logger)
		return
	}
	writePaginatedResponse(w, r, scans, params, total)
}

func (h *ScanHandler) scanRowsToResponse(ctx context.Context, rows []*db.ScanRow) ([]ScanResponse, error) {
	scans := make([]ScanResponse, len(rows))
	named := make([]services.NamedHost, 0, len(rows))
	for i, row := range rows {
		scans[i] = h.scanToResponse(&row.Scan)
		details := &ScanRowDetails{
			NetworkName: row.NetworkName, ProfileName: row.ProfileName,
			StartedBy: scanStarter(ctx, row.StartedBy),
		}
		switch {
		case row.Smart != nil:
			details.SmartScan = &ScanRowSmart{
				Combined: true, LastScanID: row.Smart.LastScanID, Run: row.Smart.Run,
				Step: row.Smart.Step, Steps: row.Smart.Steps,
			}
		case row.Stage != "":
			details.SmartScan = &ScanRowSmart{Stage: row.Stage}
		}
		if row.HostID != nil {
			details.Host = &ScanRowHost{ID: *row.HostID}
			named = append(named, services.NamedHost{
				ID: *row.HostID, IPAddress: row.Targets[0], Name: &details.Host.HostName})
		}
		scans[i].ScanRowDetails = details
	}
	return scans, h.names.SetNames(ctx, named)
}

// scanStarter describes a starter without its identifier.
func scanStarter(ctx context.Context, starter *db.Starter) *ScanStarter {
	if starter == nil {
		return nil
	}
	caller := db.StarterFrom(ctx)
	return &ScanStarter{
		Kind: starter.Kind, Name: starter.Name,
		You: caller != nil && starter.Kind == db.StarterUser && caller.Kind == db.StarterUser &&
			starter.ID != "" && starter.ID == caller.ID,
	}
}
