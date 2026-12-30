package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/services"
)

// HostDNSZoneRecordLister lists the DNS zone records matched to a host;
// *db.DNSZoneRepository implements it.
type HostDNSZoneRecordLister interface {
	ListHostDNSRecords(ctx context.Context, hostID uuid.UUID) ([]*db.HostDNSRecord, error)
}

// identityRelations is the related-table data that names a single host: its
// DNS lookups, DNS zone records, certificates and SNMP data.
type identityRelations struct {
	dnsRecords     []db.DNSRecord
	dnsZoneRecords []*db.HostDNSRecord
	certs          []*db.Certificate
	snmp           *db.HostSNMPData
}

// fullIdentityInputs layers the related-table data fetched by GetHost on top
// of services.HostIdentityInputs so the Identity tab can render every observed name
// candidate — including the unusable ones with explanations.
//
// Cert subjects match the host's IP when the lookup that runs after banner
// grabbing found them resolving to it (Certificate.DNSNames); GetHost does
// no live DNS. The other names appear in the candidate list as unusable,
// with the reason.
func fullIdentityInputs(host *db.Host, rel identityRelations) services.IdentityInputs {
	in := services.HostIdentityInputs(host)

	if rel.dnsRecords != nil {
		in.PTRRecords = ptrObservationsFromDNS(rel.dnsRecords)
	}

	if rel.snmp != nil {
		in.SetSNMPName(rel.snmp.SysName, rel.snmp.CollectedAt)
	}

	if rel.dnsZoneRecords != nil {
		// The detail view's zone records are the authoritative set; they
		// replace any names batch-loaded onto the host row.
		in.DNSZoneRecords = dnsZoneObservations(rel.dnsZoneRecords)
	}

	in.CertSubjects = certSubjectsFromCerts(rel.certs)
	return in
}

// dnsZoneObservations converts a host's zone records to resolver input. The
// resolver keeps the forward types (A, AAAA, CNAME) and ignores the rest.
func dnsZoneObservations(records []*db.HostDNSRecord) []services.DNSZoneObservation {
	out := make([]services.DNSZoneObservation, 0, len(records))
	for _, r := range records {
		if r == nil || strings.TrimSpace(r.FQDN) == "" {
			continue
		}
		out = append(out, services.DNSZoneObservation{
			FQDN:       r.FQDN,
			RecordType: r.RecordType,
			ZoneName:   r.ZoneName,
			ObservedAt: r.LastSeen,
		})
	}
	return out
}

// ptrObservationsFromDNS extracts PTR records from the host's DNS record set.
// Non-PTR rows and PTR rows with empty values are skipped.
func ptrObservationsFromDNS(dnsRecords []db.DNSRecord) []services.PTRObservation {
	out := make([]services.PTRObservation, 0, len(dnsRecords))
	for i := range dnsRecords {
		r := dnsRecords[i]
		if r.RecordType != "PTR" || r.Value == "" {
			continue
		}
		out = append(out, services.PTRObservation{
			Name:       r.Value,
			ObservedAt: r.ResolvedAt,
		})
	}
	return out
}

// certSubjectsFromCerts flattens certs into subject entries, each name once
// (case ignored): first the names DNS resolves to the host (Certificate.
// DNSNames, in their stored order), then the rest, SANs before CN. A name is
// checked when its certificate's names have been looked up.
func certSubjectsFromCerts(certs []*db.Certificate) []services.CertSubject {
	out := make([]services.CertSubject, 0, len(certs))
	seen := make(map[string]bool)
	add := func(name, kind string, c *db.Certificate, resolves bool) {
		key := certNameKey(name)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, services.CertSubject{
			Name:             name,
			Kind:             kind,
			ObservedAt:       c.ScannedAt,
			ForwardMatchesIP: resolves,
			Checked:          c.DNSCheckedAt != nil,
		})
	}

	for _, c := range certs {
		if c == nil {
			continue
		}
		for _, name := range c.DNSNames {
			add(name, certNameKind(c, name), c, true)
		}
	}
	for _, c := range certs {
		if c == nil {
			continue
		}
		for _, san := range c.SANs {
			add(san, "san", c, false)
		}
		if c.SubjectCN != nil {
			add(*c.SubjectCN, "cn", c, false)
		}
	}
	return out
}

func certNameKey(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

// certNameKind says whether name is the certificate's CN or one of its SANs.
func certNameKind(c *db.Certificate, name string) string {
	key := certNameKey(name)
	if c.SubjectCN == nil || certNameKey(*c.SubjectCN) != key {
		return "san"
	}
	for _, san := range c.SANs {
		if certNameKey(san) == key {
			return "san"
		}
	}
	return "cn"
}

// toNameCandidateResponses converts resolver candidates to the API shape,
// converting zero-valued ObservedAt timestamps to nil so they serialize as
// omitted rather than "0001-01-01T00:00:00Z".
func toNameCandidateResponses(cs []services.NameCandidate) []NameCandidateResponse {
	out := make([]NameCandidateResponse, 0, len(cs))
	for _, c := range cs {
		r := NameCandidateResponse{
			Name:            c.Name,
			Source:          string(c.Source),
			Usable:          c.Usable,
			NotUsableReason: c.NotUsableReason,
		}
		if !c.ObservedAt.IsZero() {
			t := c.ObservedAt
			r.ObservedAt = &t
		}
		out = append(out, r)
	}
	return out
}

// loadIdentityRelations loads what names the host from the related tables.
// What cannot be loaded is left out, so the host is still shown.
func (h *HostHandler) loadIdentityRelations(ctx context.Context, hostID uuid.UUID) identityRelations {
	var rel identityRelations
	if h.dnsRepo != nil {
		records, err := h.dnsRepo.ListDNSRecords(ctx, hostID)
		if err != nil {
			h.logger.Warn("failed to fetch DNS records", "host_id", hostID, "error", err)
		} else {
			rel.dnsRecords = records
		}
	}
	if h.bannerRepo != nil {
		if certs, err := h.bannerRepo.ListCertificates(ctx, hostID); err == nil {
			rel.certs = certs
		}
	}
	if h.snmpRepo != nil {
		if snmp, err := h.snmpRepo.GetSNMPData(ctx, hostID); err == nil {
			rel.snmp = snmp
		}
	}
	if h.dnsZoneRepo != nil {
		records, err := h.dnsZoneRepo.ListHostDNSRecords(ctx, hostID)
		if err != nil {
			h.logger.Warn("failed to fetch DNS zone records", "host_id", hostID, "error", err)
		} else {
			rel.dnsZoneRecords = records
		}
	}
	return rel
}

var errHostNotFound = errors.New("host not found")

// HostIdentityServicer identifies hosts, and records and reads what operators decide
// about them.
type HostIdentityServicer interface {
	PreviewHostDecision(context.Context, uuid.UUID, db.HostDecision) (*db.HostDecisionPreview, error)
	Identities(context.Context, []uuid.UUID, time.Time) (map[uuid.UUID]identity.HostIdentity, error)
	Decide(context.Context, uuid.UUID, identity.OperatorDecision) (*identity.OperatorDecision, error)
	History(context.Context, uuid.UUID, time.Time, int, int) ([]services.DecisionRecord, int, error)
}

// WithHostIdentities shares one resolver between host reads and writes.
func (h *HostHandler) WithHostIdentities(service HostIdentityServicer) *HostHandler {
	h.identities = service
	return h
}

// identityError answers with the status that an error of the identity service stands for.
func (h *HostHandler) identityError(w http.ResponseWriter, r *http.Request, err error) {
	var conflict *db.DecisionConflictError
	switch {
	case errors.As(err, &conflict):
		writeJSON(w, r, http.StatusConflict, HostDecisionConflict{
			ErrorResponse: ErrorResponse{
				Error: http.StatusText(http.StatusConflict), Message: "supersedes does not match the live decisions",
				Timestamp: time.Now().UTC(), RequestID: getRequestIDFromContext(r.Context()),
			},
			CurrentDecisionIDs: append([]string{}, conflict.Current...),
		})
	case errors.Is(err, services.ErrIdentityCatalogUnavailable):
		writeError(w, r, http.StatusServiceUnavailable, services.ErrIdentityCatalogUnavailable)
	case errors.Is(err, services.ErrHostRepositoryUnavailable):
		writeError(w, r, http.StatusServiceUnavailable, services.ErrHostRepositoryUnavailable)
	case scanerrors.IsNotFound(err):
		writeError(w, r, http.StatusNotFound, errHostNotFound)
	case scanerrors.IsCode(err, scanerrors.CodeValidation):
		writeError(w, r, http.StatusBadRequest, err)
	case clientCanceled(r.Context(), err):
		w.WriteHeader(statusClientClosedRequest)
	default:
		h.logger.ErrorContext(r.Context(), "host identity failed", "error", err, "cause", errorCause(err))
		writeError(w, r, http.StatusInternalServerError, errors.New("host identity failed"))
	}
}

// resolveHosts identifies all hosts with one read. A host that was deleted since it
// was loaded has no entry.
func (h *HostHandler) resolveHosts(ctx context.Context, hosts []*db.Host) (map[uuid.UUID]identity.HostIdentity, error) {
	if h.identities == nil {
		return nil, services.ErrHostRepositoryUnavailable
	}
	ids := make([]uuid.UUID, len(hosts))
	for i, host := range hosts {
		ids[i] = host.ID
	}
	return h.identities.Identities(ctx, ids, time.Now())
}

// identifiedHost keeps the compatibility fields in step with the answer.
// A raw fingerprint has its own field and cannot supply missing release data.
func (h *HostHandler) identifiedHost(host *db.Host, view identity.HostIdentity) HostResponse {
	current := *host
	a := &view.OS
	current.CurrentOSFamily = stringValue(a.Family)
	pinned := host.OSSource != nil && (*host.OSSource == osSourceManual || *host.OSSource == osSourceConfirmed)
	detected := a.NmapGuess != nil || host.OSDetectedAt != nil || host.OSMethod != nil
	if !pinned && (detected || a.State == identity.AnswerAccepted || a.State == identity.AnswerSuggested) {
		current.OSFamily, current.OSName, current.OSVersion = a.DisplayFamily(), a.Label, a.Version
		current.OSConfidence = a.ScanAccuracy()
	}
	resp := h.resolvedResponse(&current, view.Form)
	resp.Identity = view
	resp.OSApplicability = a.Applicability
	if g := a.NmapGuess; g != nil && (g.Name != "" || g.Family != "") {
		resp.OSDetected = &DetectedOSResponse{
			Family: g.Family, Name: g.Name, Generation: g.Version, OpenAndClosedTCP: g.OpenAndClosedTCP,
		}
		if g.Accuracy != 0 {
			resp.OSDetected.Confidence = &g.Accuracy
		}
	}
	return resp
}

// writeHost answers with a host that no list loaded, and reports whether it could. The
// host has none of the names in the related tables: they are loaded here, so the display
// name is the one that the other views show. Only a detail response lists them.
func (h *HostHandler) writeHost(w http.ResponseWriter, r *http.Request, status int, host *db.Host, detail bool) bool {
	ctx := r.Context()
	hosts := []*db.Host{host}
	found, err := h.resolveHosts(ctx, hosts)
	if err != nil {
		h.identityError(w, r, err)
		return false
	}
	view, ok := found[host.ID]
	if !ok {
		writeError(w, r, http.StatusNotFound, errHostNotFound)
		return false
	}
	summaries := h.loadHostPlatform(ctx, hosts)
	host = summaries.currentHost(host)
	resp := h.identifiedHost(host, view)
	if detail && h.bannerRepo != nil {
		if banners, err := h.bannerRepo.ListPortBanners(ctx, host.ID); err == nil && banners != nil {
			resp.Banners = banners
		}
	}
	rel := h.loadIdentityRelations(ctx, host.ID)
	inputs := fullIdentityInputs(host, rel)
	summaries.apply(&resp, host)
	if detail {
		links, err := h.linkedHosts(ctx, host.ID)
		if err != nil {
			h.identityError(w, r, err)
			return false
		}
		resp.LinkedHosts = &links
		resp.Kubernetes, err = h.cluster(ctx, host)
		if err != nil {
			h.identityError(w, r, err)
			return false
		}
		resp.DNSRecords, resp.DNSZoneRecords, resp.SNMPData = rel.dnsRecords, rel.dnsZoneRecords, rel.snmp
		if rel.certs != nil {
			resp.Certificates = rel.certs
		}
		augmentWithFullIdentity(&resp, inputs, h.ranking.Order(ctx))
	} else {
		setDisplayName(&resp, inputs, h.ranking.Order(ctx))
	}
	writeJSON(w, r, status, resp)
	return true
}

// setDisplayName resolves the display name from inputs onto the response.
func setDisplayName(resp *HostResponse, inputs services.IdentityInputs, rankOrder []string) {
	resolution := services.ResolveDisplayName(inputs, rankOrder)
	resp.DisplayName = resolution.Name
	resp.DisplayNameSource = string(resolution.Source)
}

// augmentWithFullIdentity builds the display_name / candidate list pair for
// a host given its related data, and writes them onto the response. Intended
// for the GET /hosts/{id} path where all identity-related tables are joined.
func augmentWithFullIdentity(resp *HostResponse, inputs services.IdentityInputs, rankOrder []string) {
	setDisplayName(resp, inputs, rankOrder)
	resp.NameCandidates = toNameCandidateResponses(services.ListNameCandidates(inputs, rankOrder))
}
