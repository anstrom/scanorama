// Package handlers - DNS zone endpoints.
package handlers

import (
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/dnszone"
	"github.com/anstrom/scanorama/internal/services"
)

const (
	entityTypeDNSZone              = "dns zone"
	defaultDNSZoneSyncIntervalMins = 60
	// dnsZoneSyncWriteMargin is the time left to write a sync's response
	// after the sync's own timeout.
	dnsZoneSyncWriteMargin = 10 * time.Second
)

// dnsZoneRecordTypes are the record types the records list filters on.
var dnsZoneRecordTypes = map[string]struct{}{
	dnszone.TypeA: {}, dnszone.TypeAAAA: {}, dnszone.TypeCNAME: {}, dnszone.TypeTXT: {}, dnszone.TypeSRV: {},
}

// DNSZoneHandler handles the /api/v1/dns-zones endpoints.
type DNSZoneHandler struct {
	svc    DNSZoneServicer
	logger *slog.Logger
}

// NewDNSZoneHandler creates a DNSZoneHandler.
func NewDNSZoneHandler(svc DNSZoneServicer, logger *slog.Logger) *DNSZoneHandler {
	return &DNSZoneHandler{svc: svc, logger: logger.With("handler", "dns_zone")}
}

// dnsZoneRequest is the body of POST /dns-zones and PUT /dns-zones/{id}.
type dnsZoneRequest struct {
	// Name is the zone's display label, unique across zones.
	Name string `json:"name" validate:"required"`
	// ZoneName is the zone's DNS name, e.g. example.com.
	ZoneName string `json:"zone_name" validate:"required"`
	Provider string `json:"provider" validate:"required" enums:"axfr,azure_dns,azure_private_dns"`
	// NetworkID scopes host matching to one network; omit for a global zone.
	NetworkID *uuid.UUID `json:"network_id,omitempty"`
	// Config holds non-secret settings. AXFR requires server. Public and private
	// Azure DNS require tenant_id, client_id, subscription_id and resource_group.
	Config db.DNSZoneConfig `json:"config"`
	// Secret is the write-only base64 TSIG key for AXFR or the required Azure
	// client secret. On update, omit it or send "" to keep the stored secret
	// within the same provider family (public and private Azure DNS share
	// credentials); switching between AXFR and Azure drops the stored secret.
	Secret string `json:"secret,omitempty"`
	// ClearSecret removes the stored secret on update only for unsigned AXFR.
	ClearSecret bool `json:"clear_secret,omitempty"`
	// Enabled controls the periodic sync; true when omitted.
	Enabled *bool `json:"enabled,omitempty"`
	// SyncIntervalMinutes is the periodic sync interval: 0 syncs on request
	// only, otherwise 5 to 10080; 60 when omitted.
	SyncIntervalMinutes *int `json:"sync_interval_minutes,omitempty"`
}

func (req *dnsZoneRequest) input() db.DNSZoneInput {
	in := db.DNSZoneInput{
		Name:                req.Name,
		ZoneName:            req.ZoneName,
		Provider:            req.Provider,
		NetworkID:           req.NetworkID,
		Config:              req.Config,
		Secret:              req.Secret,
		ClearSecret:         req.ClearSecret,
		Enabled:             true,
		SyncIntervalMinutes: defaultDNSZoneSyncIntervalMins,
	}
	if req.Enabled != nil {
		in.Enabled = *req.Enabled
	}
	if req.SyncIntervalMinutes != nil {
		in.SyncIntervalMinutes = *req.SyncIntervalMinutes
	}
	return in
}

// DNSZoneListResponse is the body of GET /dns-zones.
type DNSZoneListResponse struct {
	Zones []*db.DNSZone `json:"zones"`
}

// ListDNSZones handles GET /api/v1/dns-zones.
//
//	@Summary	List DNS zones
//	@Description	Returns zones without secrets. has_secret indicates storage and credential_error
//	@Description	explains when a stored secret cannot be decrypted.
//	@Tags	DNS Zones
//	@Produce	json
//	@Param	network_id query string false "Only zones scoped to this network" format(uuid)
//	@Success	200 {object} DNSZoneListResponse
//	@Failure	400 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/dns-zones [get]
//	@ID	listDNSZones
func (h *DNSZoneHandler) ListDNSZones(w http.ResponseWriter, r *http.Request) {
	var filter db.DNSZoneFilter
	if raw := r.URL.Query().Get("network_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid network_id: %w", err))
			return
		}
		filter.NetworkID = &id
	}
	zones, err := h.svc.ListZones(r.Context(), filter)
	if err != nil {
		handleDatabaseError(w, r, err, "list", "dns zones", h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, DNSZoneListResponse{Zones: zones})
}

// CreateDNSZone handles POST /api/v1/dns-zones.
//
//	@Summary	Create a DNS zone
//	@Description	Adds a zone to sync forward records from. For provider axfr, config.server is the
//	@Description	primary (host or host:port, port 53 by default); with config.tsig_name the zone
//	@Description	needs secret, the base64 TSIG key, and config.tsig_algorithm may be hmac-sha1,
//	@Description	hmac-sha224, hmac-sha256 (default), hmac-sha384 or hmac-sha512. Both azure_dns and
//	@Description	azure_private_dns require config.tenant_id, config.client_id, config.subscription_id,
//	@Description	config.resource_group and the Azure client secret in secret.
//	@Tags	DNS Zones
//	@Accept	json
//	@Produce	json
//	@Param	body body dnsZoneRequest true "Zone"
//	@Success	201 {object} db.DNSZone
//	@Failure	400 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse "A zone with this name exists"
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse "Set SCANORAMA_SECRET_KEY before saving credentials"
//	@Security	ApiKeyAuth
//	@Router	/dns-zones [post]
//	@ID	createDNSZone
func (h *DNSZoneHandler) CreateDNSZone(w http.ResponseWriter, r *http.Request) {
	var req dnsZoneRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}
	zone, err := h.svc.CreateZone(r.Context(), req.input())
	if err != nil {
		handleDatabaseError(w, r, err, "create", entityTypeDNSZone, h.logger)
		return
	}
	writeJSON(w, r, http.StatusCreated, zone)
}

// GetDNSZone handles GET /api/v1/dns-zones/{id}.
//
//	@Summary	Get a DNS zone
//	@Tags	DNS Zones
//	@Produce	json
//	@Param	id path string true "Zone ID" format(uuid)
//	@Success	200 {object} db.DNSZone
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/dns-zones/{id} [get]
//	@ID	getDNSZone
func (h *DNSZoneHandler) GetDNSZone(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	zone, err := h.svc.GetZone(r.Context(), id)
	if err != nil {
		handleDatabaseError(w, r, err, "get", entityTypeDNSZone, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, zone)
}

// UpdateDNSZone handles PUT /api/v1/dns-zones/{id}.
//
//	@Summary	Update a DNS zone
//	@Description	Replaces a zone's settings. Omit secret, or send "", to keep the stored secret within
//	@Description	the same provider family (public and private Azure DNS share credentials; switching
//	@Description	between AXFR and Azure drops the old secret). Only unsigned AXFR permits clear_secret.
//	@Description	The zone syncs again on the next periodic run.
//	@Tags	DNS Zones
//	@Accept	json
//	@Produce	json
//	@Param	id path string true "Zone ID" format(uuid)
//	@Param	body body dnsZoneRequest true "Zone"
//	@Success	200 {object} db.DNSZone
//	@Failure	400 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse "A zone with this name exists"
//	@Failure	500 {object} ErrorResponse
//	@Failure	503 {object} ErrorResponse "Set SCANORAMA_SECRET_KEY before saving credentials"
//	@Security	ApiKeyAuth
//	@Router	/dns-zones/{id} [put]
//	@ID	updateDNSZone
func (h *DNSZoneHandler) UpdateDNSZone(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	var req dnsZoneRequest
	if err := parseJSON(r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return
	}
	zone, err := h.svc.UpdateZone(r.Context(), id, req.input())
	if err != nil {
		handleDatabaseError(w, r, err, "update", entityTypeDNSZone, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, zone)
}

// DeleteDNSZone handles DELETE /api/v1/dns-zones/{id}.
//
//	@Summary	Delete a DNS zone
//	@Description	Deletes a zone and its synced records.
//	@Tags	DNS Zones
//	@Param	id path string true "Zone ID" format(uuid)
//	@Success	204 "Deleted"
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/dns-zones/{id} [delete]
//	@ID	deleteDNSZone
func (h *DNSZoneHandler) DeleteDNSZone(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	if err := h.svc.DeleteZone(r.Context(), id); err != nil {
		handleDatabaseError(w, r, err, "delete", entityTypeDNSZone, h.logger)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SyncDNSZone handles POST /api/v1/dns-zones/{id}/sync.
//
//	@Summary	Sync a DNS zone now
//	@Description	Reads the zone from its provider, replaces its records and matches them to hosts,
//	@Description	whether or not the zone is enabled, and waits for the result (up to two minutes).
//	@Description	A failed sync is stored as the zone's last_error, and the zone keeps its last good records.
//	@Description	A sync that finishes after the zone was updated stores nothing and returns 409.
//	@Tags	DNS Zones
//	@Produce	json
//	@Param	id path string true "Zone ID" format(uuid)
//	@Success	200 {object} services.DNSZoneSyncSummary
//	@Failure	404 {object} ErrorResponse
//	@Failure	409 {object} ErrorResponse "The zone is already syncing, or was updated while it synced"
//	@Failure	500 {object} ErrorResponse
//	@Failure	502 {object} ErrorResponse "The provider could not be read"
//	@Failure	503 {object} ErrorResponse "Restore SCANORAMA_SECRET_KEY to read the stored credential"
//	@Security	ApiKeyAuth
//	@Router	/dns-zones/{id}/sync [post]
//	@ID	syncDNSZone
func (h *DNSZoneHandler) SyncDNSZone(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	// A sync may outlast the server's write timeout. A writer that cannot
	// extend its deadline (a test recorder) has none to extend.
	_ = http.NewResponseController(w).SetWriteDeadline(
		time.Now().Add(services.DNSZoneSyncTimeout + dnsZoneSyncWriteMargin))

	summary, err := h.svc.SyncZone(r.Context(), id)
	if err != nil {
		if stderrors.Is(err, services.ErrDNSZoneSyncFailed) {
			writeError(w, r, http.StatusBadGateway, err)
			return
		}
		handleDatabaseError(w, r, err, "sync", entityTypeDNSZone, h.logger)
		return
	}
	writeJSON(w, r, http.StatusOK, summary)
}

// recordFilter reads the record list filters from the query.
func recordFilter(r *http.Request) (db.DNSZoneRecordFilter, error) {
	q := r.URL.Query()
	filter := db.DNSZoneRecordFilter{Search: strings.TrimSpace(q.Get("search"))}
	if raw := q.Get("matched"); raw != "" {
		matched, err := strconv.ParseBool(raw)
		if err != nil {
			return filter, fmt.Errorf("invalid matched parameter: must be true or false")
		}
		filter.Matched = &matched
	}
	if raw := q.Get("type"); raw != "" {
		t := strings.ToUpper(raw)
		if _, ok := dnsZoneRecordTypes[t]; !ok {
			return filter, fmt.Errorf("invalid type parameter: must be A, AAAA, CNAME, TXT or SRV")
		}
		filter.RecordType = t
	}
	return filter, nil
}

// ListDNSZoneRecords handles GET /api/v1/dns-zones/{id}/records.
//
//	@Summary	List a DNS zone's records
//	@Description	Returns a page of the records the zone's last successful sync stored, ordered by name.
//	@Description	A CNAME has one record per address its chain through the zone ends at, or one without
//	@Description	an address when it leaves the zone or resolves to nothing.
//	@Tags	DNS Zones
//	@Produce	json
//	@Param	id path string true "Zone ID" format(uuid)
//	@Param	matched query bool false "Only records matched to a host (true) or not matched (false)"
//	@Param	type query string false "Only records of this type" Enums(A, AAAA, CNAME, TXT, SRV)
//	@Param	search query string false "Only records whose name, value or address contains this text"
//	@Param	page query int false "Page number" default(1)
//	@Param	page_size query int false "Items per page (max 100)" default(50)
//	@Success	200 {object} PaginatedResponse{data=[]db.DNSZoneRecord}
//	@Failure	400 {object} ErrorResponse
//	@Failure	404 {object} ErrorResponse
//	@Failure	500 {object} ErrorResponse
//	@Security	ApiKeyAuth
//	@Router	/dns-zones/{id}/records [get]
//	@ID	listDNSZoneRecords
func (h *DNSZoneHandler) ListDNSZoneRecords(w http.ResponseWriter, r *http.Request) {
	id, err := extractUUIDFromPath(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	params, err := getPaginationParams(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	filter, err := recordFilter(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err)
		return
	}
	records, total, err := h.svc.ListRecords(r.Context(), id, filter, params.Offset, params.PageSize)
	if err != nil {
		handleDatabaseError(w, r, err, "list records of", entityTypeDNSZone, h.logger)
		return
	}
	writePaginatedResponse(w, r, records, params, total)
}
