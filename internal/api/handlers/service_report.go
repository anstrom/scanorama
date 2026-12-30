package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

const reportHostCount = "host_count"

type ServiceReportResponse struct {
	Data       []db.ReportGroup `json:"data" validate:"required"`
	Pagination PaginationInfo   `json:"pagination" validate:"required"`
}

func reportFilters(r *http.Request) (db.ReportFilters, error) {
	q := r.URL.Query()
	f := db.ReportFilters{Kind: mux.Vars(r)["kind"], Search: strings.TrimSpace(q.Get("search")),
		SortBy: q.Get("sort_by"), SortOrder: strings.ToLower(q.Get("sort_order"))}
	columns := []string{"name", reportHostCount}
	switch f.Kind {
	case db.ReportCertificates:
		columns = append(columns, "issuer", "expires")
		if f.SortBy == "" {
			f.SortBy = "expires"
		}
	case db.ReportWeb, db.ReportSSH:
		columns = append(columns, db.ReportVersion)
		if f.SortBy == "" {
			f.SortBy = reportHostCount
		}
	default:
		return f, fmt.Errorf("invalid report %q", f.Kind)
	}
	if !slices.Contains(columns, f.SortBy) {
		return f, fmt.Errorf("invalid sort_by %q", f.SortBy)
	}
	if f.SortOrder == "" {
		f.SortOrder = sortAsc
		if f.SortBy == reportHostCount {
			f.SortOrder = sortDesc
		}
	}
	if f.SortOrder != sortAsc && f.SortOrder != sortDesc {
		return f, fmt.Errorf("invalid sort_order %q", f.SortOrder)
	}
	return f, nil
}

// ListReport returns groups with device counts from one inventory snapshot.
//
// @Summary List service announcements or certificates
// @Tags Services
// @Produce json
// @Param kind path string true "Report" Enums(web,ssh,certificates)
// @Param search query string false "Search groups and endpoints"
// @Param sort_by query string false "Sort column" Enums(name,version,issuer,expires,host_count)
// @Param sort_order query string false "Sort direction" Enums(asc,desc)
// @Param page query int false "Page number"
// @Param page_size query int false "Groups per page"
// @Success 200 {object} ServiceReportResponse
// @Failure 400 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /services/reports/{kind} [get]
// @ID listServiceReport
func (h *ServiceInventoryHandler) ListReport(w http.ResponseWriter, r *http.Request) {
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	f, err := reportFilters(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	groups, total, err := h.store.ListReport(r.Context(), f, params.Offset, params.PageSize)
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to load service report")
		return
	}
	if groups == nil {
		groups = []db.ReportGroup{}
	}
	writeJSON(w, r, http.StatusOK, ServiceReportResponse{Data: groups, Pagination: newPaginationInfo(params, total)})
}

type ReportDevicesResponse struct {
	Data       []db.ReportDevice `json:"data" validate:"required"`
	Pagination PaginationInfo    `json:"pagination" validate:"required"`
}

// ListReportDevices reads a page of devices for one current group.
//
// @Summary List devices in a service report group
// @Tags Services
// @Produce json
// @Param kind path string true "Report" Enums(web,ssh,certificates)
// @Param key path string true "Group key"
// @Param page query int false "Page number"
// @Param page_size query int false "Devices per page"
// @Success 200 {object} ReportDevicesResponse
// @Failure 400 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Security ApiKeyAuth
// @Router /services/reports/{kind}/{key}/devices [get]
// @ID listReportDevices
func (h *ServiceInventoryHandler) ListReportDevices(w http.ResponseWriter, r *http.Request) {
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	f, err := reportFilters(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	key := mux.Vars(r)["key"]
	if decoded, err := hex.DecodeString(key); err != nil || len(decoded) != sha256.Size {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid group key"))
		return
	}
	devices, total, err := h.store.ListReportDevices(r.Context(), f.Kind, key, params.Offset, params.PageSize)
	if err != nil {
		handleInternalError(w, r, h.logger, err, "failed to load report devices")
		return
	}
	if devices == nil {
		devices = []db.ReportDevice{}
	}
	named := make([]services.NamedHost, 0, len(devices))
	for i := range devices {
		d := &devices[i]
		named = append(named, services.NamedHost{ID: d.HostID, IPAddress: d.Endpoints[0].Address, Name: &d.HostName})
	}
	if err := h.names.SetNames(r.Context(), named); err != nil {
		handleInternalError(w, r, h.logger, err, "failed to name report devices")
		return
	}
	writeJSON(w, r, http.StatusOK, ReportDevicesResponse{Data: devices, Pagination: newPaginationInfo(params, total)})
}
