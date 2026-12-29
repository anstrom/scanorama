//go:build integration

package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/services"
	identityfixture "github.com/anstrom/scanorama/test/fixtures/identity"
)

// Only examples that need a merge to transfer decisions await #2192.
const needsMerge = "a merge keeps the decisions of the removed host with #2160"

var skippedExamples = map[string][]string{
	needsMerge: {
		"merge-disputes-choices-forward", "merge-disputes-choices-reverse", "merge-equal-choices-agree",
		"undo-one-disputed-choice", "merge-choice-with-rejection", "two-merges-keep-three-choices",
		"address-reuse-then-merge-disputes-versions", "merge-disputes-editions", "merge-disputes-builds",
		"merge-joins-partial-details", "merge-unknown-with-none", "merge-unknown-with-choice",
		"merge-none-with-choice", "merge-disputes-os-pins-forward", "merge-disputes-os-pins-reverse",
		"merge-equal-os-pins-agree", "merge-normalized-os-pins-agree", "undo-one-disputed-os-pin",
		"merge-disputes-os-names", "merge-disputes-os-families", "merge-disputes-os-family-with-name",
		"merge-os-pins-with-one-version", "merge-os-pin-with-rejection",
		"reset-withdraws-pins-of-its-host-only", "reset-of-disputed-pins", "same-time-decisions-sort-by-id",
		"merge-revives-no-foreign-report-reverse", "same-time-transfer-and-merge",
		"undo-merged-os-pin", "dispute-needs-every-decision", "pin-os-after-merge", "reset-os-after-merge",
	},
}

// uncheckedRoles are the examples about the role of a host. The replay gives every host
// a manual one, so that the hints for printers apply, and compares none: roles are the
// work of the classifier.
var uncheckedRoles = []string{
	"inferred-role-expires-with-its-signal", "saved-product-is-no-role-evidence",
	"unrelated-match-is-no-role-evidence",
}

// identityReplay stores the events of an example with the writers of the server, and
// sends the requests to its router.
type identityReplay struct {
	t         *testing.T
	database  *db.DB
	server    *Server // with authentication
	open      *Server // without
	identity  *replayedIdentities
	products  map[string]identityfixture.Product
	rules     *services.IdentityCatalog
	hints     *identity.DeviceRecognition // unbundledHints
	hosts     map[string]uuid.UUID
	ids       map[string]string // the stored ID of each decision
	names     []string          // pairs of stored and example names, for a Replacer
	reads     []replayedRead
	periods   map[string]string // the snapshot of each named period
	changed   []time.Time       // when an address changed hands
	imported  bool              // scans are replayed as imports
	keyCookie *http.Cookie      // a session made with the API key
}

// replayedIdentities is the service of the server at the time of an example.
type replayedIdentities struct {
	*services.HostIdentityService
	now        time.Time
	beforeRead func(uuid.UUID)
}

func (s *replayedIdentities) Identities(
	ctx context.Context, ids []uuid.UUID, _ time.Time,
) (map[uuid.UUID]identity.HostIdentity, error) {
	if s.beforeRead != nil {
		s.beforeRead(ids[0])
		s.beforeRead = nil
	}
	return s.HostIdentityService.Identities(ctx, ids, s.now)
}

func (s *replayedIdentities) History(
	ctx context.Context, host uuid.UUID, _ time.Time, offset, limit int,
) ([]services.DecisionRecord, int, error) {
	return s.HostIdentityService.History(ctx, host, s.now, offset, limit)
}

// replayedRead is the snapshot of a read that begins at a time.
type replayedRead struct {
	at       time.Time
	snapshot string
}

// replayedRule is what the rules of an example find in the title of a page. No
// bundled rule matches titles yet, and local ones are private.
type replayedRule struct {
	Source, Strength, Kind, Product, Label, Version string
}

// The sources of what a scan detected and of an import, as the server stores them.
const (
	detectedOSSource = "host-os"
	importSource     = "inventory-import"
)

const adapterVendor = "Example Printer Adapters"

// unbundledHints has reviewed hints of kinds that the server supports and the examples
// need, but which are not bundled for these products: for an adapter and for a name.
const unbundledHints = `version: 1
devices:
  - device_id: hp-printers
    brand: HP
    brand_hints: [{product: hp-printers, source: adapter_vendor, device_type: printer, pattern: '` +
	adapterVendor + `'}]
  - device_id: apple-iphone
    brand: Apple
    brand_hints: [{product: apple-iphone, device_type: printer, pattern: 'iPhone'}]
    identifiers:
      source: mdns.device
      vendor_aliases: ["Apple, Inc."]
      field: model
      pattern: 'iPhone[1-9][0-9]*,[1-9][0-9]*'
      models: [{product: apple-iphone-15, values: ["iPhone15,4"]}]
`

// newIdentityReplay prepares a database whose support schedule was fetched before
// the examples.
func newIdentityReplay(t *testing.T) *identityReplay {
	t.Helper()
	set, err := identityfixture.Load()
	require.NoError(t, err)
	r := &identityReplay{
		t: t, database: newScratchDatabase(t), products: set.Products, identity: &replayedIdentities{},
	}

	schedule := lifecycle.Bundled()
	schedule.ID, schedule.FetchedAt = "", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	data, err := json.Marshal(schedule)
	require.NoError(t, err)
	schedule.ID = fmt.Sprintf("%x", sha256.Sum256(data))
	data, err = json.Marshal(schedule)
	require.NoError(t, err)
	r.exec(`INSERT INTO identity_schedules(id, fetched_at, snapshot) VALUES ($1, NOW(), $2)`, schedule.ID, string(data))

	r.rules, err = services.BundledIdentityCatalog(t.Context())
	require.NoError(t, err)
	r.hints, err = identity.LoadDeviceRecognition([]byte(unbundledHints))
	require.NoError(t, err)
	r.server, r.open = r.newServer(true), r.newServer(false)
	r.addSessions()
	return r
}

const replayIssuer = "https://idp.example/tenant"

func (r *identityReplay) newServer(authenticate bool) *Server {
	r.t.Helper()
	cfg := createTestConfig()
	cfg.API.AuthEnabled, cfg.API.RateLimitEnabled = authenticate, false
	cfg.API.APIKeys = []string{identityTestKey}
	// OS confirmation uses the wall clock. These examples have no expired detections.
	cfg.API.Lifecycle.ObservationMaxAge = 100 * 365 * 24 * time.Hour
	server, err := New(cfg, r.database)
	require.NoError(r.t, err)
	server.authenticator.WithOIDCIssuer(replayIssuer)
	server.hostHandler.WithHostIdentities(r.identity)
	return server
}

// addSessions signs in once with each role, and once with the API key. The token of a
// session with a role is its role.
func (r *identityReplay) addSessions() {
	r.t.Helper()
	for _, role := range []string{auth.RoleAdmin, auth.RoleOperator, auth.RoleReadonly} {
		r.exec(`INSERT INTO ui_sessions(token_hash, oidc_issuer, oidc_subject, display_name, role, expires_at)
			VALUES ($1, $2, $3, $3, $3, NOW() + interval '1 hour')`, auth.HashToken(role), replayIssuer, role)
	}
	w := r.send(&identityfixture.Auth{Enabled: true, Credential: "api_key"}, http.MethodPost, "/api/v1/auth/session",
		`{"api_key":"`+identityTestKey+`"}`)
	require.Less(r.t, w.Code, http.StatusMultipleChoices, w.Body.String())
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == auth.SessionCookieName {
			r.keyCookie = cookie
		}
	}
	require.NotNil(r.t, r.keyCookie)
}

// send is one call to the router.
func (r *identityReplay) send(
	caller *identityfixture.Auth, method, path, body string,
) *httptest.ResponseRecorder {
	r.t.Helper()
	request := httptest.NewRequestWithContext(r.t.Context(), method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	switch {
	case caller.Credential == "api_key":
		request.Header.Set("X-API-Key", identityTestKey)
	case caller.Credential == "session" && caller.Role == "":
		request.AddCookie(r.keyCookie)
	case caller.Credential == "session":
		request.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: caller.Role})
	default:
		require.Equal(r.t, "none", caller.Credential)
	}
	server := r.open
	if caller.Enabled {
		server = r.server
	}
	w := httptest.NewRecorder()
	server.GetRouter().ServeHTTP(w, request)
	return w
}

// call is send as an admin, for what an example needs besides its request.
func (r *identityReplay) call(method string, host uuid.UUID, path, body string, into any) {
	r.t.Helper()
	admin := &identityfixture.Auth{Enabled: true, Credential: "session", Role: auth.RoleAdmin}
	w := r.send(admin, method, "/api/v1/hosts/"+host.String()+path, body)
	require.Equal(r.t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(r.t, json.Unmarshal(w.Body.Bytes(), into))
}

// newService knows the products of the examples.
func (r *identityReplay) newService(events []identityfixture.Event) *services.HostIdentityService {
	catalog := &services.IdentityCatalog{Products: r.product, Rules: r.rules.Rules}
	catalog.Rules.Match = r.match
	if slices.ContainsFunc(events, func(e identityfixture.Event) bool {
		return e.Source == "mac-vendor" || e.Source == "mdns.name"
	}) {
		catalog.Rules.Devices = r.hints
	}
	return r.serviceWith(func(context.Context) (*services.IdentityCatalog, error) { return catalog, nil })
}

func (r *identityReplay) serviceWith(
	catalog func(context.Context) (*services.IdentityCatalog, error),
) *services.HostIdentityService {
	inputs := db.NewIdentityRepository(r.database)
	inputs.Policy.SnapshotMaxAge = 365 * 24 * time.Hour
	return services.NewHostIdentityService(inputs, db.NewDecisionRepository(r.database), catalog)
}

func (r *identityReplay) product(id string) (identity.ProductInfo, bool) {
	p, ok := r.products[id]
	info := identity.ProductInfo{Kind: productcatalog.Kind(p.Kind), Name: p.Name, Private: p.Origin == "private"}
	if p.Parent != nil {
		info.Parent = *p.Parent
	}
	return info, ok
}

func (r *identityReplay) match(_ uuid.UUID, evidence *db.HostEvidence) ([]identity.Report, error) {
	reports := make([]identity.Report, 0)
	for i := range evidence.Reads {
		read := &evidence.Reads[i]
		var rule replayedRule
		if json.Unmarshal([]byte(read.HTTPTitle), &rule) != nil {
			continue
		}
		reports = append(reports, identity.Report{
			Kind: productcatalog.Kind(rule.Kind), Source: rule.Source, Strength: identity.Strength(rule.Strength),
			Target:     identity.Target{ProductID: rule.Product, Label: rule.Label},
			Release:    identity.Release{Version: rule.Version},
			Endpoint:   identity.Endpoint{Address: read.Address, Transport: read.Transport, Port: read.Port},
			ObservedAt: read.ObservedAt,
		})
	}
	return reports, nil
}

func (r *identityReplay) exec(query string, args ...any) {
	r.t.Helper()
	_, err := r.database.ExecContext(r.t.Context(), query, args...)
	require.NoError(r.t, err)
}

// on is the replay for one example, which starts without any host.
func (r *identityReplay) on(
	t *testing.T, hosts []identityfixture.Host, events []identityfixture.Event,
) *identityReplay {
	t.Helper()
	x := *r
	x.t, x.hosts, x.ids = t, make(map[string]uuid.UUID), make(map[string]string)
	x.names, x.reads, x.changed, x.periods = nil, nil, nil, make(map[string]string)
	x.identity.HostIdentityService = x.newService(events)
	x.imported = slices.ContainsFunc(events, func(e identityfixture.Event) bool {
		return e.VirtualHost+e.Edition+e.Build != ""
	})
	x.exec(`DELETE FROM hosts`)
	x.exec(`DELETE FROM address_ports`)
	x.exec(`DELETE FROM address_periods`)
	for _, h := range hosts {
		id := uuid.New()
		x.hosts[h.ID] = id
		x.names = append(x.names, id.String(), h.ID)
		x.exec(`INSERT INTO hosts(id, ip_address, status, is_vip, hardware_override, device_type, device_type_source)
			VALUES ($1, $2::inet, 'up', $3, NULLIF($4, 'physical'), 'printer', 'manual')`,
			id, h.Address, h.VirtualAddress, h.Form)
		x.begin(time.Time{}, h.Period)
	}
	x.begin(time.Time{}, "")
	return &x
}

// begin dates the periods that the last change began, and takes the snapshot of the
// reads that follow it.
func (r *identityReplay) begin(at time.Time, period string) {
	r.t.Helper()
	r.exec(`UPDATE address_periods SET changed_at = $1 WHERE changed_at > '2026-06-01'`, at)
	var snapshot string
	require.NoError(r.t, r.database.QueryRowContext(r.t.Context(),
		`SELECT pg_current_snapshot()::text`).Scan(&snapshot))
	r.reads = append(r.reads, replayedRead{at, snapshot})
	if period != "" {
		r.periods[period] = snapshot
	}
}

// read is the read that an event was observed in: the last one that can have begun
// by then, unless the event names its period. Nothing proves the period of an event
// that has just the time at which an address changed hands.
func (r *identityReplay) read(e *identityfixture.Event) db.EvidenceRead {
	read := db.EvidenceRead{ObservedAt: *e.ObservedAt, Snapshot: r.periods[e.Period]}
	if read.Snapshot == "" && !slices.ContainsFunc(r.changed, read.ObservedAt.Equal) {
		for _, known := range r.reads {
			if !known.at.After(read.ObservedAt) {
				read.Snapshot = known.snapshot
			}
		}
	}
	return read
}

// missingWriter tells why events can't be stored, or "".
func missingWriter(events []identityfixture.Event) string {
	decided := make(map[string]bool)
	for i := range events {
		e := &events[i]
		switch {
		case e.Type == "decide", e.Type == "pin_os":
			decided[e.Host] = true
		case e.Type == "merge" && decided[e.SourceHost]:
			return needsMerge
		}
	}
	return ""
}

func (r *identityReplay) apply(e *identityfixture.Event) {
	r.t.Helper()
	id := r.hosts[e.Host]
	period := ""
	switch e.Type {
	case "observe":
		r.observe(id, e)
	case "open", "close":
		r.scan(id, e, map[string]string{"open": "open", "close": "closed"}[e.Type])
	case "advertise":
		read := r.read(e)
		_, err := db.NewHostRepository(r.database).SaveMDNSServices(r.t.Context(), e.Address, read.Snapshot,
			read.ObservedAt, []db.MDNSService{{
				Type: e.Service.Type, Port: uint16(e.Service.Port), Model: e.Service.Model,
			}})
		require.NoError(r.t, err)
	case "decide":
		body, err := json.Marshal(e.Decision)
		require.NoError(r.t, err)
		r.at(e.At, e.ID)
		r.call(http.MethodPost, id, "/identity/decisions", r.stored(string(body)), new(any))
	case "pin_os", "reset_os":
		body, err := json.Marshal(e.OS)
		require.NoError(r.t, err)
		r.at(e.At, e.ID)
		r.call(http.MethodPut, id, "/os", string(body), new(any))
	case "retire":
		r.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, id)
		r.changed = append(r.changed, e.At)
	case "assign":
		r.exec(`UPDATE hosts SET ip_address = $2::inet, ip_vacated = false, is_vip = $3 WHERE id = $1`,
			id, e.Address, e.Floating)
		period = e.Period
		r.changed = append(r.changed, e.At)
	case "merge":
		// A merge keeps the address of the record that answered last.
		r.exec(`UPDATE hosts SET status = CASE WHEN ip_address = $3::inet THEN 'up' ELSE 'down' END,
			last_seen = CASE WHEN ip_address = $3::inet THEN $4::timestamptz ELSE $4 - interval '1 hour' END
			WHERE id IN ($1, $2)`, id, r.hosts[e.SourceHost], e.Address, e.At)
		_, err := db.NewHostRepository(r.database).MergeHosts(r.t.Context(), id, r.hosts[e.SourceHost])
		require.NoError(r.t, err)
		var address string
		require.NoError(r.t, r.database.QueryRowContext(r.t.Context(),
			`SELECT host(ip_address) FROM hosts WHERE id = $1 AND NOT ip_vacated`, id).Scan(&address))
		require.Equal(r.t, e.Address, address, "the surviving address")
	default:
		r.t.Fatalf("no writer for %q", e.Type)
	}
	r.begin(e.At, period)
}

// scan stores what a scan found on the port of an event.
func (r *identityReplay) scan(id uuid.UUID, e *identityfixture.Event, state string) {
	r.t.Helper()
	port := &db.PortScan{JobID: uuid.New(), Port: e.Port, Protocol: e.Transport, State: state}
	if e.ProductID != "" {
		port.ServiceProduct, port.ServiceVersion = &e.Label, &e.Version
	}
	r.exec(`INSERT INTO scan_jobs(id, status, started_at, completed_at)
		VALUES ($1, 'completed', NOW(), NOW())`, port.JobID)
	_, err := db.NewPortScanRepository(r.database).CreateBatch(r.t.Context(), id, e.Address, r.read(e),
		[]*db.PortScan{port})
	require.NoError(r.t, err)
}

func (r *identityReplay) observe(id uuid.UUID, e *identityfixture.Event) {
	r.t.Helper()
	ctx, read := r.t.Context(), r.read(e)
	switch {
	case e.Source == "host-os" || e.Source == "nmap":
		_, err := db.NewHostRepository(r.database).UpdateDetectedOS(ctx, e.Address, read, &db.Host{
			ID: id, OSFamily: &e.Family, OSName: &e.Label, OSVersion: &e.Version, OSDetectedAt: &read.ObservedAt})
		require.NoError(r.t, err)
		r.nameObservation(id, e, detectedOSSource)
	case e.Source == "port-scan" && !r.imported:
		r.scan(id, e, "open")
	case e.Source == "port-scan", e.Source == importSource, e.Source == "os-import",
		e.Source == "upnp" && e.Strength == "observed":
		signal := map[string]string{"software": "service", "hardware": "hardware", "os": "os"}[e.Kind]
		_, err := db.NewIdentityRepository(r.database).Host(ctx, id, &db.IdentityChange{Import: &identity.Observation{
			Subject: identity.Subject{HostID: id.String(), Address: e.Address, Transport: e.Transport, Port: e.Port,
				VirtualHost: e.VirtualHost},
			ObservedAt: read.ObservedAt, Source: importSource,
			State: map[bool]string{true: "open"}[e.Port != 0],
			Evidence: []identity.Evidence{{
				Signal: signal, Name: e.Label, Version: e.Version, Edition: e.Edition, Build: e.Build,
			}},
		}})
		require.NoError(r.t, err)
		// The import writer has no family field, and cannot name two
		// independent sources. Supply these fixture fields on the stored row.
		source := e.Source
		if source == "os-import" {
			source = importSource
		}
		r.exec(`UPDATE identity_observations SET source = $5,
			evidence = jsonb_set(evidence, '{0,family}', to_jsonb($6::text))
			WHERE host_id = $1 AND observed_at = $2 AND evidence->0->>'name' = $3 AND virtual_host = $4
			  AND source = 'inventory-import'`, id, read.ObservedAt, e.Label, e.VirtualHost, source, e.Family)
		r.nameObservation(id, e, source)
	case e.Source == "mdns.device":
		model := map[string]string{
			"apple-iphone-6": "iPhone7,2", "apple-iphone-13": "iPhone14,5",
			"apple-iphone-14": "iPhone14,7", "apple-iphone-15": "iPhone15,4", "": e.Label,
		}[e.ProductID]
		require.NotEmpty(r.t, model)
		_, err := db.NewHostRepository(r.database).UpdateMDNSInfo(ctx, id, db.IPAddr{IP: net.ParseIP(e.Address)},
			db.MDNSInfo{Model: model, Snapshot: read.Snapshot, ObservedAt: read.ObservedAt})
		require.NoError(r.t, err)
	case e.Source == "mdns.name":
		_, err := db.NewHostRepository(r.database).UpdateMDNSInfo(ctx, id, db.IPAddr{IP: net.ParseIP(e.Address)},
			db.MDNSInfo{Name: e.Label + ".local", Snapshot: read.Snapshot, ObservedAt: read.ObservedAt})
		require.NoError(r.t, err)
	case e.Source == "certificate":
		issuer := "HP Inc."
		_, err := db.NewBannerRepository(r.database).UpsertCertificate(ctx, e.Address,
			&db.Certificate{HostID: id, Port: e.Port, Issuer: &issuer, Read: read})
		require.NoError(r.t, err)
	case e.Source == "mac-vendor" && e.Period == "" && read.Snapshot != "":
		vendor := e.Label
		if e.ProductID != "" {
			vendor = adapterVendor
		}
		// As discovery does, which only finds the current owner of an address.
		r.exec(`UPDATE hosts SET vendor = $2, last_observed_at = $3, last_unobserved_seen_at = NULL
			WHERE id = $1 AND NOT ip_vacated`, id, vendor, read.ObservedAt)
	case e.Strength == "private" || e.Strength == "hint" || e.Source == "mac-vendor":
		r.title(id, e, read)
	default:
		r.t.Fatalf("no writer for %s", e.Source)
	}
}

// nameObservation gives a stored report an ID that sorts as the one of the example.
func (r *identityReplay) nameObservation(host uuid.UUID, e *identityfixture.Event, source string) {
	r.t.Helper()
	if e.ID == "" {
		return
	}
	const stored = ` WHERE host_id = $1 AND observed_at = $2 AND evidence->0->>'name' = $3 AND virtual_host = $4
		AND source = $5`
	var id uuid.UUID
	copy(id[:], e.ID)
	r.exec(`DELETE FROM identity_runs WHERE observation_id IN (SELECT id FROM identity_observations`+stored+`)`,
		host, *e.ObservedAt, e.Label, e.VirtualHost, source)
	r.exec(`UPDATE identity_observations SET id = $6`+stored, host, *e.ObservedAt, e.Label, e.VirtualHost, source, id)
}

// services are the ones that a host advertises, as evidence of the classifier.
func (r *identityReplay) services(host uuid.UUID, at time.Time) []identityfixture.Service {
	r.t.Helper()
	evidence, err := db.NewHostRepository(r.database).HostEvidence(r.t.Context(), []uuid.UUID{host}, at)
	require.NoError(r.t, err)
	require.Contains(r.t, evidence, host)
	var found []identityfixture.Service
	for _, reply := range evidence[host].Structured {
		if reply.Source == "mdns.service" {
			port, err := strconv.Atoi(reply.Fields["port"])
			require.NoError(r.t, err)
			found = append(found, identityfixture.Service{
				Type: reply.Fields["type"], Port: port, Model: reply.Fields["model"],
			})
		}
	}
	return found
}

// title stores a page that a rule recognizes. Each source reads a port of its own.
func (r *identityReplay) title(id uuid.UUID, e *identityfixture.Event, read db.EvidenceRead) {
	r.t.Helper()
	ports := map[string]int{
		"private-lab-rule-42": 9001, "private-rule": 9002, "lab.device": 9003, "upnp": 9004, "mac-vendor": 9005,
	}
	port := cmp.Or(e.Port, ports[e.Source])
	require.NotZero(r.t, port, e.Source)
	rule := replayedRule{e.Source, e.Strength, e.Kind, e.ProductID, e.Label, e.Version}
	// A vendor on a period boundary needs a read with a snapshot. The
	// adapter column only stores a time, so replay its reviewed hint here.
	if e.Source == "mac-vendor" {
		rule.Strength = "hint"
	}
	data, err := json.Marshal(rule)
	require.NoError(r.t, err)
	title := string(data)
	_, err = db.NewBannerRepository(r.database).UpsertPortBanner(r.t.Context(), e.Address,
		&db.PortBanner{HostID: id, Port: port, Protocol: db.ProtocolTCP, HTTPTitle: &title, Read: read})
	require.NoError(r.t, err)
}

// at sets the time of the server. The next decision gets that time and a name.
func (r *identityReplay) at(now time.Time, name string) {
	r.identity.now = now
	r.identity.beforeRead = nil
	if name == "" {
		return
	}
	// Both OS writes and decision writes return the host. Date the new decision
	// before the handler resolves that response, whichever route stored it.
	r.identity.beforeRead = func(host uuid.UUID) {
		known := slices.Collect(maps.Values(r.ids))
		var id string
		err := r.database.QueryRowContext(r.t.Context(), `UPDATE identity_decisions SET decided_at = $2
			WHERE host_id = $1 AND NOT id::text = ANY($3) RETURNING id`, host, now,
			pq.Array(append([]string{}, known...))).Scan(&id)
		require.NoError(r.t, err)
		r.ids[name] = id
		r.names = append(r.names, id, name)
	}
}

// stored is a request body with the stored IDs instead of the names in the example.
func (r *identityReplay) stored(body string) string {
	pairs := make([]string, 0, 2*len(r.ids))
	for name, id := range r.ids {
		pairs = append(pairs, strconv.Quote(name), strconv.Quote(id))
	}
	return strings.NewReplacer(pairs...).Replace(body)
}

// named is JSON with the names of the example instead of the stored IDs.
func (r *identityReplay) named(v any) string {
	r.t.Helper()
	data, err := json.Marshal(v)
	require.NoError(r.t, err)
	return strings.NewReplacer(r.names...).Replace(string(data))
}

// expected is the JSON of an example with the names that the server gives the sources.
func (r *identityReplay) expected(v any) string {
	return strings.NewReplacer(`"nmap"`, `"`+detectedOSSource+`"`, `"os-import"`, `"`+importSource+`"`).
		Replace(r.named(v))
}

func (r *identityReplay) checkIdentity(want *identityfixture.Identity, got json.RawMessage, msg ...any) {
	r.t.Helper()
	assert.JSONEq(r.t, r.expected(want), r.named(got), msg...)
}

// replayExample runs an example if it can be replayed. If not, skippedExamples has to
// name it, and only then. It is not a skipped test: CI allows none, since they hide that
// a service is missing.
func replayExample(t *testing.T, name, reason string, replay func(t *testing.T)) {
	t.Helper()
	listed := ""
	for why, names := range skippedExamples {
		if slices.Contains(names, name) {
			listed = why
		}
	}
	assert.Equal(t, reason, listed, "skippedExamples has to say why %q can't be replayed", name)
	if reason == "" {
		t.Run(name, replay)
	}
}

func TestSkippedExamplesExist(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	names := make(map[string]bool)
	for i := range set.Cases {
		names[set.Cases[i].Name] = true
	}
	for i := range set.Requests {
		names[set.Requests[i].Name] = true
	}
	for _, skipped := range skippedExamples {
		for _, name := range skipped {
			assert.True(t, names[name], name)
			delete(names, name) // no name is listed twice
		}
	}
}

func TestStoredExamples(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	r := newIdentityReplay(t)
	for i := range set.Cases {
		example := &set.Cases[i]
		reason := missingWriter(example.Events)
		replayExample(t, example.Name, reason, func(t *testing.T) {
			x := r.on(t, example.Hosts, example.Events)
			next := 0
			for j := range example.Checks {
				check := &example.Checks[j]
				for ; next < len(example.Events) && !example.Events[next].At.After(check.At); next++ {
					x.apply(&example.Events[next])
				}
				x.at(check.At, "")
				var host struct{ Identity json.RawMessage }
				x.call(http.MethodGet, x.hosts[check.Host], "", "", &host)
				x.checkIdentity(&check.Identity, host.Identity, "check %d", j)
				var history identityfixture.HistoryBody
				x.call(http.MethodGet, x.hosts[check.Host], "/identity/decisions?page_size=100", "", &history)
				assert.Len(t, history.Data, history.Pagination.TotalItems)
				assert.JSONEq(t, x.expected(check.Decisions), x.named(x.states(history.Data)), "check %d", j)
				assert.Equal(t, check.MDNSServices, x.services(x.hosts[check.Host], check.At), "check %d", j)
				assert.Equal(t, slices.Contains(uncheckedRoles, example.Name), check.Role != nil, "check %d", j)
			}
			require.Equal(t, len(example.Events), next)
		})
	}
}

// states is the short form of a history. The server gives random IDs, so decisions of
// one time are ordered by their names here, as their IDs are in the example.
func (r *identityReplay) states(history []identityfixture.HistoryEntry) []identityfixture.DecisionState {
	r.t.Helper()
	assert.True(r.t, slices.IsSortedFunc(history, func(a, b identityfixture.HistoryEntry) int {
		return b.DecidedAt.Compare(a.DecidedAt)
	}), "newest first")
	slices.SortFunc(history, func(a, b identityfixture.HistoryEntry) int {
		return cmp.Or(b.DecidedAt.Compare(a.DecidedAt), strings.Compare(r.named(b.ID), r.named(a.ID)))
	})
	states := make([]identityfixture.DecisionState, 0, len(history))
	for i := range history {
		d := &history[i]
		states = append(states, identityfixture.DecisionState{
			ID: d.ID, Action: d.Action, State: d.State, Reason: d.Reason,
		})
	}
	return states
}

func TestStoredRequestExamples(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	r := newIdentityReplay(t)
	for i := range set.Requests {
		request := &set.Requests[i]
		reason := missingWriter(request.Events)
		replayExample(t, request.Name, reason, func(t *testing.T) {
			x := r.on(t, request.Hosts, request.Events)
			for j := range request.Events {
				x.apply(&request.Events[j])
			}
			if _, ok := x.hosts[request.Host]; !ok {
				x.hosts[request.Host] = uuid.New()
			}
			service := &x.identity.HostIdentityService
			switch request.Unavailable {
			case "catalog":
				*service = x.serviceWith(func(context.Context) (*services.IdentityCatalog, error) {
					return nil, assert.AnError
				})
			case "repository":
				*service = services.NewHostIdentityService(nil, nil, services.BundledIdentityCatalog)
			}
			x.request(request)
		})
	}
}

// request sends the call of an example and compares the response.
func (r *identityReplay) request(request *identityfixture.Request) {
	r.t.Helper()
	host := r.hosts[request.Host]
	before := r.decisions(host)
	path := strings.Replace(request.Path, "{id}", host.String(), 1)
	if request.Query != "" {
		path += "?" + request.Query
	}
	r.at(request.Now, request.NewDecisionID)
	w := r.send(&request.Auth, request.Method, path, r.stored(string(request.Body)))
	want := request.Response
	require.Equal(r.t, want.Status, w.Code, w.Body.String())
	if request.NewDecisionID == "" || want.Status != http.StatusOK {
		assert.Equal(r.t, before, r.decisions(host), "nothing is stored")
	} else {
		assert.Equal(r.t, before+1, r.decisions(host))
	}
	switch {
	case want.Status != http.StatusOK:
		r.checkError(want.Status, want.Body, w.Body.Bytes())
	case strings.HasSuffix(request.Path, "/identity/decisions") && request.Method == http.MethodGet:
		assert.JSONEq(r.t, r.expected(want.Body), r.named(json.RawMessage(w.Body.Bytes())))
	default:
		var got struct{ ID, Identity json.RawMessage }
		var expected struct {
			ID       json.RawMessage
			Identity identityfixture.Identity
		}
		require.NoError(r.t, json.Unmarshal(w.Body.Bytes(), &got))
		require.NoError(r.t, json.Unmarshal(want.Body, &expected))
		assert.JSONEq(r.t, string(expected.ID), r.named(got.ID))
		r.checkIdentity(&expected.Identity, got.Identity)
	}
}

// checkError compares an error body. The message is free, except for a 401 and a 403.
func (r *identityReplay) checkError(status int, want, got json.RawMessage) {
	r.t.Helper()
	var expected, body map[string]any
	require.NoError(r.t, json.Unmarshal([]byte(r.expected(want)), &expected))
	require.NoError(r.t, json.Unmarshal([]byte(r.named(got)), &body))
	assert.NotEmpty(r.t, body["message"])
	assert.NotEmpty(r.t, body["timestamp"])
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		assert.NotEmpty(r.t, body["request_id"])
		delete(expected, "message")
		delete(body, "message")
	}
	for _, key := range []string{"timestamp", "request_id"} { // differ in every response
		delete(expected, key)
		delete(body, key)
	}
	assert.Equal(r.t, expected, body)
}

func (r *identityReplay) decisions(host uuid.UUID) int {
	r.t.Helper()
	var n int
	require.NoError(r.t, r.database.QueryRowContext(r.t.Context(),
		`SELECT count(*) FROM identity_decisions WHERE host_id = $1`, host).Scan(&n))
	return n
}
