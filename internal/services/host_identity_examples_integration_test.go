//go:build integration

package services

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
	identityfixture "github.com/anstrom/scanorama/test/fixtures/identity"
)

// Why an example can't be replayed yet. The PR that adds what is missing removes
// the reason from missingWriter and the names from skippedExamples.
const (
	needsMerge   = "a merge keeps the decisions of the removed host with #2160"
	needsHTTP    = "the status comes from the HTTP layer of #2162"
	needsWriter  = "no writer stores structured reports of UPnP software"
	needsDetails = "a scan stores no edition or build, and an import would be the same source"
	needsFamily  = "an import can't state the family of an OS"
	needsAdapter = "when an adapter was seen is stored without the period"
)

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
	needsHTTP: {
		"decision-history-bad-page", "decision-history-no-credentials", "unknown-field", "no-credentials",
		"readonly-write", "operator-write",
	},
	needsWriter: {
		"choice-with-two-observed-versions",
	},
	needsDetails: {
		"contradicting-observation-fills-nothing",
	},
	needsFamily: {
		"os-family-without-a-name", "same-os-with-two-versions",
	},
	needsAdapter: {
		"reacquired-address-starts-a-period",
	},
}

// uncheckedRoles are the examples about the role of a host. The replay gives every host
// a manual one, so that the hints for printers apply, and compares none: roles are the
// work of the classifier.
var uncheckedRoles = []string{
	"inferred-role-expires-with-its-signal", "saved-product-is-no-role-evidence",
	"unrelated-match-is-no-role-evidence",
}

// identityReplay stores the events of an example with the writers of the server and
// reads the result through the service.
type identityReplay struct {
	t        *testing.T
	database *db.DB
	service  *HostIdentityService
	products map[string]identityfixture.Product
	rules    *IdentityCatalog
	hints    *identity.DeviceRecognition // unbundledHints
	hosts    map[string]uuid.UUID
	ids      map[string]string // the stored ID of each decision
	names    []string          // pairs of stored and example names, for a Replacer
	reads    []replayedRead
	periods  map[string]string // the snapshot of each named period
	changed  []time.Time       // when an address changed hands
	imported bool              // scans are replayed as imports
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

func scratchDatabase(t *testing.T) *db.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	config := db.DefaultConfig()
	config.Host = getEnvOrDefault("TEST_DB_HOST", "localhost")
	config.Port = getEnvIntOrDefault("TEST_DB_PORT", 5433)
	config.Database = getEnvOrDefault("TEST_DB_NAME", "scanorama_test")
	config.Username = getEnvOrDefault("TEST_DB_USER", "test_user")
	config.Password = getEnvOrDefault("TEST_DB_PASSWORD", "test_password")
	config.SSLMode = "disable"
	admin, err := db.Connect(t.Context(), &config)
	if err != nil {
		t.Skipf("no test database: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	config.Database = fmt.Sprintf("scanorama_identity_%d", time.Now().UnixNano())
	_, err = admin.ExecContext(t.Context(), `CREATE DATABASE `+config.Database)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := admin.ExecContext(context.Background(), `DROP DATABASE `+config.Database+` WITH (FORCE)`)
		assert.NoError(t, err)
	})
	database, err := db.ConnectAndMigrate(t.Context(), &config)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// newIdentityReplay prepares a database whose support schedule was fetched before
// the examples.
func newIdentityReplay(t *testing.T) *identityReplay {
	t.Helper()
	set, err := identityfixture.Load()
	require.NoError(t, err)
	r := &identityReplay{t: t, database: scratchDatabase(t), products: set.Products}

	schedule := lifecycle.Bundled()
	schedule.ID, schedule.FetchedAt = "", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	data, err := json.Marshal(schedule)
	require.NoError(t, err)
	schedule.ID = fmt.Sprintf("%x", sha256.Sum256(data))
	data, err = json.Marshal(schedule)
	require.NoError(t, err)
	r.exec(`INSERT INTO identity_schedules(id, fetched_at, snapshot) VALUES ($1, NOW(), $2)`, schedule.ID, string(data))

	r.rules, err = BundledIdentityCatalog(t.Context())
	require.NoError(t, err)
	r.hints, err = identity.LoadDeviceRecognition([]byte(unbundledHints))
	require.NoError(t, err)
	return r
}

// newService knows the products of the examples.
func (r *identityReplay) newService(events []identityfixture.Event) *HostIdentityService {
	catalog := &IdentityCatalog{Products: r.product, Rules: r.rules.Rules}
	catalog.Rules.Match = r.match
	if slices.ContainsFunc(events, func(e identityfixture.Event) bool {
		return e.Source == "mac-vendor" || e.Source == "mdns.name"
	}) {
		catalog.Rules.Devices = r.hints
	}
	return r.serviceWith(func(context.Context) (*IdentityCatalog, error) { return catalog, nil })
}

func (r *identityReplay) serviceWith(catalog func(context.Context) (*IdentityCatalog, error)) *HostIdentityService {
	inputs := db.NewIdentityRepository(r.database)
	inputs.Policy.SnapshotMaxAge = 365 * 24 * time.Hour
	return NewHostIdentityService(inputs, db.NewDecisionRepository(r.database), catalog)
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
	x.service = x.newService(events)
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
	sources, decided := make(map[string]bool), make(map[string]bool)
	details := false
	for i := range events {
		e := &events[i]
		switch {
		case e.Type == "decide", e.Type == "pin_os":
			decided[e.Host] = true
		case e.Type == "merge" && decided[e.SourceHost]:
			return needsMerge
		}
	}
	for i := range events {
		e := &events[i]
		switch {
		case e.Source == "upnp" && e.Strength == "observed":
			return needsWriter
		case e.Source == "mac-vendor" && e.Period != "":
			return needsAdapter
		}
		sources[e.Source] = true
		details = details || e.Source == "port-scan" && e.Edition+e.Build != ""
	}
	if details && sources[importSource] {
		return needsDetails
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
		require.NoError(r.t, r.decide(id, e.ID, e.At, e.Decision))
	case "pin_os", "reset_os":
		require.NoError(r.t, r.setOS(id, e.ID, e.At, e.OS))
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
	case e.Source == "port-scan" || e.Source == importSource || e.Source == "os-import":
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
		r.nameObservation(id, e, importSource)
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
	case e.Source == "mac-vendor":
		vendor := e.Label
		if e.ProductID != "" {
			vendor = adapterVendor
		}
		// As discovery does, which only finds the current owner of an address.
		r.exec(`UPDATE hosts SET vendor = $2, last_observed_at = $3, last_unobserved_seen_at = NULL
			WHERE id = $1 AND NOT ip_vacated`, id, vendor, read.ObservedAt)
	case e.Strength == "private" || e.Strength == "hint":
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
	var services []identityfixture.Service
	for _, reply := range evidence[host].Structured {
		if reply.Source == mdnsServiceSource {
			port, err := strconv.Atoi(reply.Fields["port"])
			require.NoError(r.t, err)
			services = append(services, identityfixture.Service{
				Type: reply.Fields[mdnsServiceType], Port: port, Model: reply.Fields["model"],
			})
		}
	}
	return services
}

// title stores a page that a rule recognizes. Each source reads a port of its own.
func (r *identityReplay) title(id uuid.UUID, e *identityfixture.Event, read db.EvidenceRead) {
	r.t.Helper()
	ports := map[string]int{"private-lab-rule-42": 9001, "private-rule": 9002, "lab.device": 9003, "upnp": 9004}
	port := cmp.Or(e.Port, ports[e.Source])
	require.NotZero(r.t, port, e.Source)
	data, err := json.Marshal(replayedRule{e.Source, e.Strength, e.Kind, e.ProductID, e.Label, e.Version})
	require.NoError(r.t, err)
	title := string(data)
	_, err = db.NewBannerRepository(r.database).UpsertPortBanner(r.t.Context(), e.Address,
		&db.PortBanner{HostID: id, Port: port, Protocol: db.ProtocolTCP, HTTPTitle: &title, Read: read})
	require.NoError(r.t, err)
}

// decide stores a decision under the name and time of the example.
func (r *identityReplay) decide(host uuid.UUID, name string, at time.Time, in *identityfixture.Decision) error {
	r.t.Helper()
	text := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	d := identity.OperatorDecision{
		Action: identity.DecisionAction(in.Action), Kind: productcatalog.Kind(in.Kind), Reason: in.Reason,
		Target:  identity.Target{ProductID: text(in.ProductID), Label: text(in.Label)},
		Release: identity.Release{Version: in.Version, Edition: in.Edition, Build: in.Build},
	}
	if in.Supersedes != nil {
		d.Supersedes = make([]string, 0, len(in.Supersedes))
	}
	for _, id := range in.Supersedes {
		d.Supersedes = append(d.Supersedes, cmp.Or(r.ids[id], id))
	}
	if in.Scope != nil {
		d.Scope = identity.Scope{Type: identity.ScopeType(in.Scope.Type), Endpoint: identity.Endpoint{
			Address: in.Scope.Address, Transport: in.Scope.Transport, Port: in.Scope.Port,
			VirtualHost: in.Scope.VirtualHost,
		}}
	}
	stored, err := r.service.Decide(r.t.Context(), host, d)
	if err != nil {
		return err
	}
	r.exec(`UPDATE identity_decisions SET decided_at = $2 WHERE id = $1`, stored.ID, at)
	r.ids[name] = stored.ID
	r.names = append(r.names, stored.ID, name)
	return nil
}

// setOS sets, confirms or resets the OS as PUT /hosts/{id}/os does. A decision that it
// stores gets the name and time of the example. The confirmation reads the clock, so
// the examples about it have no evidence that is too old.
func (r *identityReplay) setOS(host uuid.UUID, name string, at time.Time, os *identityfixture.OS) error {
	r.t.Helper()
	const always = 100 * 365 * 24 * time.Hour
	hosts := NewHostService(db.NewHostRepository(r.database.WithObservationMaxAge(always)), slog.Default())
	var err error
	switch {
	case os.Automatic:
		_, err = hosts.SetOS(r.t.Context(), host, nil)
	case os.Confirm:
		_, err = hosts.ConfirmOS(r.t.Context(), host, db.SeenOS{Family: os.Family, Name: os.Name, Version: os.Version})
	default:
		_, err = hosts.SetOS(r.t.Context(), host,
			&db.ManualOS{Family: os.Family, Name: os.Name, Version: os.Version, Reason: os.Reason})
	}
	if err != nil {
		return err
	}
	known := slices.AppendSeq(make([]string, 0), maps.Values(r.ids))
	var id string
	err = r.database.QueryRowContext(r.t.Context(), `UPDATE identity_decisions SET decided_at = $2
		WHERE host_id = $1 AND NOT id::text = ANY($3) RETURNING id`, host, at,
		pq.Array(known)).Scan(&id)
	if name == "" {
		require.ErrorIs(r.t, err, sql.ErrNoRows, "no decision is stored")
		return nil
	}
	require.NoError(r.t, err)
	r.ids[name] = id
	r.names = append(r.names, id, name)
	return nil
}

// named is JSON with the names of the example instead of the stored IDs.
func (r *identityReplay) named(v any) string {
	r.t.Helper()
	data, err := json.Marshal(v)
	require.NoError(r.t, err)
	return strings.NewReplacer(r.names...).Replace(string(data))
}

// expected is the JSON of an example with the names that the server gives the sources.
// An import is a source of its own.
func (r *identityReplay) expected(v any) string {
	data := strings.NewReplacer(`"nmap"`, `"`+detectedOSSource+`"`, `"os-import"`, `"`+importSource+`"`).
		Replace(r.named(v))
	if r.imported {
		data = strings.ReplaceAll(data, `"port-scan"`, `"`+importSource+`"`)
	}
	return data
}

func (r *identityReplay) checkIdentity(host string, at time.Time, want *identityfixture.Identity, msg ...any) {
	r.t.Helper()
	got, err := r.service.Identities(r.t.Context(), []uuid.UUID{r.hosts[host]}, at)
	require.NoError(r.t, err)
	require.Contains(r.t, got, r.hosts[host])
	assert.JSONEq(r.t, r.expected(want), r.named(got[r.hosts[host]]), msg...)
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
		if slices.Contains([]string{"os-family-without-a-name", "same-os-with-two-versions"}, example.Name) {
			reason = needsFamily // in the other examples a scan states it as well
		}
		replayExample(t, example.Name, reason, func(t *testing.T) {
			x := r.on(t, example.Hosts, example.Events)
			next := 0
			for j := range example.Checks {
				check := &example.Checks[j]
				for ; next < len(example.Events) && !example.Events[next].At.After(check.At); next++ {
					x.apply(&example.Events[next])
				}
				x.checkIdentity(check.Host, check.At, &check.Identity, "check %d", j)
				records, total, err := x.service.History(t.Context(), x.hosts[check.Host], check.At, 0, 100)
				require.NoError(t, err)
				assert.Len(t, records, total)
				assert.JSONEq(t, x.expected(check.Decisions), x.named(x.states(records)), "check %d", j)
				assert.Equal(t, check.MDNSServices, x.services(x.hosts[check.Host], check.At), "check %d", j)
				assert.Equal(t, slices.Contains(uncheckedRoles, example.Name), check.Role != nil, "check %d", j)
			}
			require.Equal(t, len(example.Events), next)
		})
	}
}

// states is the short form of a history. The server gives random IDs, so decisions of
// one time are ordered by their names here, as their IDs are in the example.
func (r *identityReplay) states(records []DecisionRecord) []identityfixture.DecisionState {
	r.t.Helper()
	assert.True(r.t, slices.IsSortedFunc(records, func(a, b DecisionRecord) int {
		return b.DecidedAt.Compare(a.DecidedAt)
	}), "newest first")
	slices.SortFunc(records, func(a, b DecisionRecord) int {
		return cmp.Or(b.DecidedAt.Compare(a.DecidedAt), strings.Compare(r.named(b.ID), r.named(a.ID)))
	})
	states := make([]identityfixture.DecisionState, 0, len(records))
	for i := range records {
		d := &records[i]
		entry := identityfixture.DecisionState{ID: d.ID, Action: string(d.Action), Reason: d.Reason}
		if d.State != "" {
			entry.State = (*string)(&d.State)
		}
		states = append(states, entry)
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
		if request.Response.Status == http.StatusUnauthorized || request.Response.Status == http.StatusForbidden ||
			slices.Contains([]string{"unknown-field", "decision-history-bad-page"}, request.Name) {
			reason = needsHTTP
		}
		replayExample(t, request.Name, reason, func(t *testing.T) {
			x := r.on(t, request.Hosts, request.Events)
			for j := range request.Events {
				x.apply(&request.Events[j])
			}
			if _, ok := x.hosts[request.Host]; !ok {
				x.hosts[request.Host] = uuid.New()
			}
			switch request.Unavailable {
			case "catalog":
				x.service = x.serviceWith(func(context.Context) (*IdentityCatalog, error) {
					return nil, assert.AnError
				})
			case "repository":
				x.service = NewHostIdentityService(nil, nil, BundledIdentityCatalog)
			}
			switch request.Method {
			case http.MethodGet:
				x.get(request)
			case http.MethodPut:
				x.put(request)
			default:
				x.post(request)
			}
		})
	}
}

// post sends a decision, then reads the host as the response does.
func (r *identityReplay) post(request *identityfixture.Request) {
	r.t.Helper()
	var body identityfixture.Decision
	require.NoError(r.t, json.Unmarshal(request.Body, &body))
	host := r.hosts[request.Host]
	before := r.decisions(host)
	err := r.decide(host, request.NewDecisionID, request.Now, &body)
	require.Equal(r.t, request.Response.Status, statusOf(err), "%v", err)
	if err == nil {
		var want identityfixture.HostBody
		require.NoError(r.t, json.Unmarshal(request.Response.Body, &want))
		r.checkIdentity(request.Host, request.Now, &want.Identity)
		return
	}
	assert.Equal(r.t, before, r.decisions(host), "nothing is stored")
	if request.Response.Status == http.StatusConflict {
		var want identityfixture.ConflictBody
		require.NoError(r.t, json.Unmarshal(request.Response.Body, &want))
		var conflict *db.DecisionConflictError
		require.ErrorAs(r.t, err, &conflict)
		assert.JSONEq(r.t, r.expected(want.CurrentDecisionIDs), r.named(conflict.Current))
	}
}

// put sets the OS, then reads the host as the response does.
func (r *identityReplay) put(request *identityfixture.Request) {
	r.t.Helper()
	var body identityfixture.OS
	require.NoError(r.t, json.Unmarshal(request.Body, &body))
	host := r.hosts[request.Host]
	before := r.decisions(host)
	err := r.setOS(host, request.NewDecisionID, request.Now, &body)
	require.Equal(r.t, request.Response.Status, statusOf(err), "%v", err)
	if err != nil {
		assert.Equal(r.t, before, r.decisions(host), "nothing is stored")
		return
	}
	var want identityfixture.HostBody
	require.NoError(r.t, json.Unmarshal(request.Response.Body, &want))
	r.checkIdentity(request.Host, request.Now, &want.Identity)
}

func (r *identityReplay) decisions(host uuid.UUID) int {
	r.t.Helper()
	var n int
	require.NoError(r.t, r.database.QueryRowContext(r.t.Context(),
		`SELECT count(*) FROM identity_decisions WHERE host_id = $1`, host).Scan(&n))
	return n
}

func (r *identityReplay) get(request *identityfixture.Request) {
	r.t.Helper()
	if !strings.HasSuffix(request.Path, "/identity/decisions") {
		var want identityfixture.HostBody
		require.NoError(r.t, json.Unmarshal(request.Response.Body, &want))
		r.checkIdentity(request.Host, request.Now, &want.Identity)
		return
	}
	query, err := url.ParseQuery(request.Query)
	require.NoError(r.t, err)
	number := func(name, standard string) int {
		n, err := strconv.Atoi(cmp.Or(query.Get(name), standard))
		require.NoError(r.t, err)
		return n
	}
	size := number("page_size", "50")
	records, total, err := r.service.History(r.t.Context(), r.hosts[request.Host], request.Now,
		(number("page", "1")-1)*size, size)
	require.Equal(r.t, request.Response.Status, statusOf(err), "%v", err)
	if err != nil {
		return
	}
	var want identityfixture.HistoryBody
	require.NoError(r.t, json.Unmarshal(request.Response.Body, &want))
	assert.Equal(r.t, want.Pagination.TotalItems, total)
	entries := make([]identityfixture.HistoryEntry, 0, len(records))
	for i := range records {
		entries = append(entries, historyEntry(&records[i]))
	}
	assert.JSONEq(r.t, r.expected(want.Data), r.named(entries))
}

func historyEntry(d *DecisionRecord) identityfixture.HistoryEntry {
	optional := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	entry := identityfixture.HistoryEntry{
		ID: d.ID, Action: string(d.Action), Kind: optional(string(d.Kind)), ProductID: optional(d.Target.ProductID),
		Label: optional(d.Label), Family: optional(d.Release.Family), Version: optional(d.Release.Version),
		Edition: optional(d.Release.Edition), Build: optional(d.Release.Build), Reason: d.Reason,
		DecidedAt: d.DecidedAt, Supersedes: d.Supersedes, State: optional(string(d.State)),
	}
	if d.Scope.Type != "" {
		entry.Scope = &identityfixture.Scope{Type: string(d.Scope.Type), Address: d.Scope.Address,
			Transport: d.Scope.Transport, Port: d.Scope.Port, VirtualHost: d.Scope.VirtualHost}
	}
	return entry
}

// statusOf is the status that the errors of the service stand for.
func statusOf(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, ErrIdentityCatalogUnavailable), errors.Is(err, ErrHostRepositoryUnavailable):
		return http.StatusServiceUnavailable
	case scanerrors.IsNotFound(err):
		return http.StatusNotFound
	case scanerrors.IsConflict(err):
		return http.StatusConflict
	case scanerrors.IsCode(err, scanerrors.CodeValidation):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}
