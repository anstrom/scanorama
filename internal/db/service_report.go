package db

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/identity"
)

const (
	ReportVersion      = "version"
	ReportCertificates = "certificates"
	ReportWeb          = "web"
	ReportSSH          = "ssh"
	reportTextLimit    = 256
)

type ReportFilters struct {
	Kind, Search, SortBy, SortOrder string
}

type ReportGroup struct {
	Key       string     `json:"key" validate:"required"`
	Name      string     `json:"name" validate:"required"`
	Version   string     `json:"version" validate:"required"`
	Issuer    string     `json:"issuer" validate:"required"`
	Expires   *time.Time `json:"expires,omitempty"`
	HostCount int        `json:"host_count" validate:"required"`
}

type ReportDevice struct {
	HostName
	HostID    uuid.UUID        `json:"host_id" validate:"required"`
	Endpoints []ReportEndpoint `json:"endpoints" validate:"required"`
}

type ReportEndpoint struct {
	HostID       uuid.UUID `json:"host_id" validate:"required"`
	Address      string    `json:"address" validate:"required"`
	Port         int       `json:"port" validate:"required"`
	Protocol     string    `json:"protocol" validate:"required"`
	Announcement string    `json:"announcement" validate:"required"`
	Title        string    `json:"title" validate:"required"`
}

type reportBucket struct {
	ReportGroup
	Devices   []ReportDevice
	fullNames string
	index     map[uuid.UUID]int
}

type reportRows map[string]*reportBucket

func reportText(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	for i := range s {
		if i >= reportTextLimit {
			return s[:i] + "…"
		}
	}
	return s
}

// Keys are stable across pages and don't put device text in the URL.
func reportKey(parts ...any) string {
	data, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (rows reportRows) add(g ReportGroup, id uuid.UUID, ep ReportEndpoint) {
	b := rows[g.Key]
	if b == nil {
		b = &reportBucket{ReportGroup: g, index: make(map[uuid.UUID]int)}
		rows[g.Key] = b
	}
	i, ok := b.index[id]
	if !ok {
		i = len(b.Devices)
		b.index[id] = i
		b.Devices = append(b.Devices, ReportDevice{HostID: id})
		b.HostCount = len(b.Devices)
	}
	b.Devices[i].Endpoints = append(b.Devices[i].Endpoints, ep)
}

func (r *ServiceInventoryRepository) ListReport(ctx context.Context, f ReportFilters, offset, limit int) (
	[]ReportGroup, int64, error,
) {
	rows, err := r.reportRows(ctx, f.Kind)
	if err != nil {
		return nil, 0, err
	}
	return rows.page(f, offset, limit)
}

func (r *ServiceInventoryRepository) ListReportDevices(ctx context.Context, kind, key string, offset, limit int) (
	[]ReportDevice, int64, error,
) {
	rows, err := r.reportRows(ctx, kind)
	if err != nil {
		return nil, 0, err
	}
	b := rows[key]
	if b == nil {
		return []ReportDevice{}, 0, nil
	}
	if err := r.db.inventory(ctx).PrepareDevice(ctx); err != nil {
		return nil, 0, err
	}
	b.sortDevices()
	start := max(0, min(offset, b.HostCount))
	return b.Devices[start : start+min(limit, b.HostCount-start)], int64(b.HostCount), nil
}

func (r *ServiceInventoryRepository) reportRows(ctx context.Context, kind string) (reportRows, error) {
	v := r.db.inventory(ctx)
	if v == nil {
		return nil, errors.New("service report requires an inventory snapshot")
	}
	members, err := v.membership(ctx)
	if err != nil {
		return nil, err
	}
	rows := make(reportRows)
	if kind == ReportCertificates {
		err = rows.certificates(ctx, v, members)
	} else {
		err = rows.software(ctx, v, members, kind)
	}
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func reportDevice(m deviceGroups, id uuid.UUID) uuid.UUID {
	if ids := m[id]; len(ids) > 0 {
		return ids[0]
	}
	return id
}

func (rows reportRows) certificates(ctx context.Context, v *InventoryRead, m deviceGroups) error {
	var ids []uuid.UUID
	if err := v.tx.SelectContext(ctx, &ids, "SELECT DISTINCT host_id FROM certificates"); err != nil {
		return sanitizeDBError("list certificate hosts", err)
	}
	return readCurrentCertificates(ctx, v.tx, ids, newEvidenceWindow(v.at, v.repo.Policy),
		func(id uuid.UUID, _ bool, c *CurrentCertificate) {
			names := append(slices.Clone(c.SANs), c.IPSANs...)
			if c.SubjectCN != "" {
				names = append(names, c.SubjectCN)
			}
			slices.Sort(names)
			names = slices.Compact(names)
			full := strings.Join(names, ", ")
			key := reportKey(c.Fingerprint)
			if c.Fingerprint == "" {
				// A replacement on the same port is another certificate; a rescan is not.
				key = reportKey(id, c.Address, c.Transport, c.Port, full, c.Issuer, c.NotAfter)
			}
			rows.add(ReportGroup{Key: key, Name: reportText(full), Issuer: reportText(c.Issuer),
				Expires: c.NotAfter}, reportDevice(m, id),
				ReportEndpoint{HostID: id, Address: c.Address, Port: c.Port, Protocol: c.Transport})
			rows[key].fullNames = full
		})
}

// Prefilter only to limit the resolver batch. Only the current reads it returns can contribute a row.
func (rows reportRows) software(ctx context.Context, v *InventoryRead, m deviceGroups, kind string) error {
	where := `service ILIKE 'http%' OR http_title IS NOT NULL OR http_response_headers IS NOT NULL
 OR script_title IS NOT NULL OR raw_banner LIKE 'HTTP/%' OR script_banner LIKE 'HTTP/%'`
	if kind == ReportSSH {
		where = `service ILIKE 'ssh' OR raw_banner LIKE 'SSH-%' OR script_banner LIKE 'SSH-%'`
	}
	var ids []uuid.UUID
	if err := v.tx.SelectContext(ctx, &ids, "SELECT DISTINCT host_id FROM port_banners WHERE "+where); err != nil {
		return sanitizeDBError("list service report hosts", err)
	}
	if len(ids) == 0 {
		return nil
	}
	if err := v.loadCatalog(ctx); err != nil {
		return err
	}
	reads := make(map[uuid.UUID][]PortRead, len(ids))
	page, err := v.repo.readResolverPage(ctx, v.tx.Tx, ids, v.at, v.catalog.Rules,
		func(id uuid.UUID, e *HostEvidence) { reads[id] = e.Reads })
	if err != nil {
		return err
	}
	page.eachResolution(v.catalog, func(id uuid.UUID, res *identity.Resolution) {
		list := reads[id]
		for len(list) > 0 {
			n := 1
			for n < len(list) && list[0].samePort(&list[n]) {
				n++
			}
			rows.endpoint(kind, id, reportDevice(m, id), list[:n], res.Identity.Software)
			list = list[n:]
		}
	})
	return nil
}

func matchesReport(kind string, r *PortRead) bool {
	if kind == ReportSSH {
		return strings.HasPrefix(r.Banner, "SSH-") || (!r.ServiceGuessed && strings.EqualFold(r.Service, "ssh"))
	}
	return r.HTTPTitle != "" || len(r.HTTPHeaders) > 0 && string(r.HTTPHeaders) != "{}" ||
		strings.HasPrefix(r.Banner, "HTTP/") ||
		(!r.ServiceGuessed && strings.HasPrefix(strings.ToLower(r.Service), "http"))
}

func (rows reportRows) endpoint(kind string, host, id uuid.UUID, reads []PortRead,
	answers []identity.SoftwareAnswer) {
	var selected *PortRead
	var title string
	var titleAt time.Time
	for i := range reads {
		r := &reads[i]
		if !matchesReport(kind, r) {
			continue
		}
		if selected == nil {
			selected = r
		}
		if r.HTTPTitle != "" && r.ObservedAt.After(titleAt) {
			title, titleAt = r.HTTPTitle, r.ObservedAt
		}
	}
	if selected == nil {
		return
	}
	r := selected
	var headers struct{ Server string }
	if kind == ReportWeb {
		_ = json.Unmarshal(r.HTTPHeaders, &headers)
	}
	ep := ReportEndpoint{HostID: host, Address: r.Address, Port: r.Port, Protocol: r.Transport,
		Title:        reportText(title),
		Announcement: reportText(cmp.Or(headers.Server, r.Banner, r.Version))}
	name, version := reportSoftware(r, answers)
	rows.add(ReportGroup{Key: reportKey(name, version), Name: reportText(name), Version: reportText(version)}, id, ep)
}

// The resolver orders confirmed answers first. Use its display choice, including
// private suggestions when visible, without promoting a suggestion to a fact.
func reportSoftware(r *PortRead, answers []identity.SoftwareAnswer) (name, version string) {
	scope := identity.EndpointScope(identity.Endpoint{Address: r.Address, Port: r.Port, Transport: r.Transport})
	for i := range answers {
		a := &answers[i]
		if a.Scope != scope {
			continue
		}
		if a.Shown == nil {
			return "", ""
		}
		if a.Version != nil {
			return a.Shown.Label, *a.Version
		}
		return a.Shown.Label, ""
	}
	return "", ""
}

func (rows reportRows) page(f ReportFilters, offset, limit int) ([]ReportGroup, int64, error) {
	groups := make([]ReportGroup, 0, len(rows))
	search := strings.ToLower(f.Search)
	for _, b := range rows {
		if search == "" || b.matches(search) {
			groups = append(groups, b.ReportGroup)
		}
	}
	slices.SortFunc(groups, f.compare)
	total := len(groups)
	start := max(0, min(offset, total))
	groups = groups[start : start+min(limit, total-start)]
	return groups, int64(total), nil
}

func (b *reportBucket) sortDevices() {
	for _, d := range b.Devices {
		slices.SortFunc(d.Endpoints, func(a, b ReportEndpoint) int {
			return cmp.Or(strings.Compare(a.Address, b.Address), cmp.Compare(a.Port, b.Port),
				strings.Compare(a.Protocol, b.Protocol))
		})
	}
	slices.SortFunc(b.Devices, func(a, b ReportDevice) int {
		return strings.Compare(a.Endpoints[0].Address, b.Endpoints[0].Address)
	})
}
func (b *reportBucket) matches(q string) bool {
	if strings.Contains(strings.ToLower(b.fullNames), q) ||
		strings.Contains(strings.ToLower(b.Name+" "+b.Version+" "+b.Issuer), q) {
		return true
	}
	for _, d := range b.Devices {
		for _, e := range d.Endpoints {
			if strings.Contains(strings.ToLower(e.Address+" "+e.Announcement+" "+e.Title), q) {
				return true
			}
		}
	}
	return false
}

func (f ReportFilters) compare(a, b ReportGroup) int {
	n := strings.Compare(a.Name, b.Name)
	switch f.SortBy {
	case ReportVersion:
		n = CompareVersions(a.Version, b.Version)
	case "issuer":
		n = strings.Compare(a.Issuer, b.Issuer)
	case "host_count":
		n = cmp.Compare(a.HostCount, b.HostCount)
	case "expires":
		if a.Expires == nil && b.Expires != nil {
			return 1
		}
		if b.Expires == nil && a.Expires != nil {
			return -1
		}
		if a.Expires != nil {
			n = a.Expires.Compare(*b.Expires)
		}
	}
	if f.SortOrder == "desc" {
		n = -n
	}
	return cmp.Or(n, strings.Compare(a.Name, b.Name), CompareVersions(a.Version, b.Version),
		strings.Compare(a.Key, b.Key))
}
