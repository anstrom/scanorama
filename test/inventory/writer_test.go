//go:build integration || inventorybench

package inventory

// The only file that knows the schema. A build with another schema replaces
// store, and keeps what it stores: see README.md.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
)

const jobNetwork = "10.0.0.0/8"

// copier streams rows into one table.
type copier struct {
	t       *testing.T
	ctx     context.Context
	table   string
	columns []string
	rows    [][]any
}

func (c *copier) add(values ...any) { c.rows = append(c.rows, values) }

func (c *copier) flush(database *db.DB) {
	c.t.Helper()
	tx, err := database.DB.BeginTx(c.ctx, nil)
	require.NoError(c.t, err)
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(c.ctx,
		"COPY "+pq.QuoteIdentifier(c.table)+" ("+strings.Join(c.columns, ", ")+") FROM STDIN")
	require.NoError(c.t, err)
	for _, row := range c.rows {
		_, err = stmt.ExecContext(c.ctx, row...)
		require.NoError(c.t, err, c.table)
	}
	_, err = stmt.ExecContext(c.ctx)
	require.NoError(c.t, err, c.table)
	require.NoError(c.t, stmt.Close(), c.table)
	require.NoError(c.t, tx.Commit(), c.table)
}

func optional(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// origin is where and when a value was read, the evidence_origin of migration
// 102: without it nothing counts. A host stored once is in the first period of
// its address, 0.
func origin(h *Host, at time.Time) string {
	return fmt.Sprintf("(%s,%s,%q,0)", h.IP, h.MAC, at.Format(time.RFC3339Nano))
}

// store writes the logical inventory into an empty database.
func store(t *testing.T, ctx context.Context, database *db.DB, hosts []*Host) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	storeHosts(t, ctx, database, hosts, now)
	storeDetectedOS(t, ctx, database, hosts, now)
	storeNames(t, ctx, database, hosts, now)
	storePorts(t, ctx, database, hosts, now)
	storeServices(t, ctx, database, hosts, now)
	storeIdentities(t, ctx, database, hosts, now)
	// A load that lost or added rows would measure something else.
	require.Equal(t, expectedRows(hosts), tableRows(t, ctx, database), "stored rows")
	_, err := database.ExecContext(ctx, "VACUUM (ANALYZE)")
	require.NoError(t, err)
}

func storeHosts(t *testing.T, ctx context.Context, database *db.DB, hosts []*Host, now time.Time) {
	t.Helper()
	c := &copier{t: t, ctx: ctx, table: "hosts", columns: []string{
		"id", "ip_address", "status", "first_seen", "last_seen", "knowledge_score", "mac_address", "vendor",
		"device_type", "device_type_source", "device_type_confidence", "os_family", "os_name", "os_detected_at",
		"custom_name", "hostname", "hostname_source", "mdns_name", "last_port_scan_at",
	}}
	for _, h := range hosts {
		var typeSource, confidence, detected, scanned, hostname, hostnameSource any
		if h.DeviceType != "" {
			typeSource, confidence = "inferred", 70
		}
		if h.OSName != "" {
			detected = now.Add(-time.Hour)
		}
		if len(h.Ports) > 0 {
			scanned = now.Add(-time.Duration(h.ScanDaysAgo) * day)
		}
		switch {
		case h.Manual != "":
			hostname, hostnameSource = h.Manual, "manual"
		case h.Plain != "":
			hostname = h.Plain
		}
		mdns := h.BareMDNS
		if h.MDNS != "" {
			mdns = h.MDNS + ".local"
		}
		c.add(h.ID, h.IP, h.Status, now.Add(-60*day), now.Add(-time.Duration(h.SeenMinutesAgo)*time.Minute),
			h.Score, optional(h.MAC), optional(h.Vendor), optional(h.DeviceType), typeSource, confidence,
			optional(h.OSFamily), optional(h.OSName), detected, optional(h.Custom), hostname, hostnameSource,
			optional(mdns), scanned)
	}
	c.flush(database)
}

// storeDetectedOS writes the detection behind each OS name, as a scan stores it.
func storeDetectedOS(t *testing.T, ctx context.Context, database *db.DB, hosts []*Host, now time.Time) {
	t.Helper()
	c := &copier{t: t, ctx: ctx, table: "identity_observations", columns: []string{
		"host_id", "address", "observed_at", "source", "evidence", "observed_mac", "period",
	}}
	for _, h := range hosts {
		if h.OSName == "" {
			continue
		}
		evidence, err := json.Marshal([]map[string]string{{
			"signal": "os", "family": h.OSFamily, "name": h.OSName, "version": "",
		}})
		require.NoError(t, err)
		c.add(h.ID, h.IP, now.Add(-time.Hour), "host-os", string(evidence), optional(h.MAC), 0)
	}
	c.flush(database)
}

func storeNames(t *testing.T, ctx context.Context, database *db.DB, hosts []*Host, now time.Time) {
	t.Helper()
	zone := uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO dns_zones (id, name, zone_name, provider)
		VALUES ($1, 'bench', 'zone.example.test', 'axfr')`, zone)
	require.NoError(t, err)

	table := func(name string, columns ...string) *copier {
		return &copier{t: t, ctx: ctx, table: name, columns: columns}
	}
	ptr := table("host_dns_records", "host_id", "record_type", "value")
	snmp := table("host_snmp_data", "host_id", "sys_name", "collected_at")
	records := table("dns_zone_records", "zone_id", "fqdn", "record_type", "value", "resolved_ip", "host_id")
	certs := table("certificates", "host_id", "port", "subject_cn", "sans", "issuer", "dns_names",
		"not_after", "scanned_at", "origin", "dns_checked_at")
	for _, h := range hosts {
		for _, name := range h.PTR {
			ptr.add(h.ID, "PTR", name)
		}
		if h.GeneratedPTR != "" {
			ptr.add(h.ID, "PTR", h.GeneratedPTR)
		}
		if name := h.SNMP + h.BinarySNMP; name != "" { // a host has at most one
			snmp.add(h.ID, name, now.Add(-time.Hour))
		}
		if h.ZoneA != "" {
			records.add(zone, h.ZoneA, "A", h.IP, h.IP, h.ID)
		}
		if h.ZoneC != "" {
			records.add(zone, h.ZoneC, "CNAME", h.ZoneA, h.IP, h.ID)
		}
		for _, cert := range h.Certs {
			read := now.Add(-time.Hour)
			names, checked := cert.DNSNames, any(read)
			if names == nil {
				names, checked = []string{}, nil
			}
			certs.add(h.ID, cert.Port, cert.Subject, pq.Array(cert.SANs), cert.Issuer, pq.Array(names),
				now.Add(90*day), read, origin(h, read), checked)
		}
	}
	for _, c := range []*copier{ptr, snmp, records, certs} {
		c.flush(database)
	}
}

// storePorts writes scan results in the order they happened, so that the
// product history is recorded as scanning would record it.
func storePorts(t *testing.T, ctx context.Context, database *db.DB, hosts []*Host, now time.Time) {
	t.Helper()
	var network uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`INSERT INTO networks (name, cidr) VALUES ('bench', $1) RETURNING id`, jobNetwork).Scan(&network))

	jobs := &copier{t: t, ctx: ctx, table: "scan_jobs", columns: []string{
		"id", "network_id", "status", "created_at", "started_at", "completed_at",
	}}
	columns := []string{
		"job_id", "host_id", "port", "protocol", "state", "service_name", "service_product", "service_version",
		"scanned_at", "origin",
	}
	earlier := &copier{t: t, ctx: ctx, table: "port_scans", columns: columns}
	latest := &copier{t: t, ctx: ctx, table: "port_scans", columns: columns}
	banners := &copier{t: t, ctx: ctx, table: "port_banners", columns: []string{
		"host_id", "port", "protocol", "service", "scanned_at", "origin",
	}}
	type round struct {
		batch, daysAgo int
		before         bool
	}
	ids := map[round]uuid.UUID{}
	job := func(r round, at time.Time) uuid.UUID {
		if id, ok := ids[r]; ok {
			return id
		}
		ids[r] = uuid.New()
		jobs.add(ids[r], network, "completed", at, at, at)
		return ids[r]
	}
	for _, h := range hosts {
		at := now.Add(-time.Duration(h.ScanDaysAgo) * day)
		for _, p := range h.Ports {
			if p.Before != "" {
				then := at.Add(-rescanEarlier)
				id := job(round{h.Index / hostsPerJob, h.ScanDaysAgo, true}, then)
				earlier.add(id, h.ID, p.Number, "tcp", p.Before, nil, nil, nil, then, origin(h, then))
			}
			id := job(round{h.Index / hostsPerJob, h.ScanDaysAgo, false}, at)
			latest.add(id, h.ID, p.Number, "tcp", p.State, optional(p.ProductID), optional(p.Product),
				optional(p.Version), at, origin(h, at))
			if p.Banner != "" {
				banners.add(h.ID, p.Number, "tcp", p.Banner, at, origin(h, at))
			}
		}
	}
	for _, c := range []*copier{jobs, earlier, latest, banners} {
		c.flush(database)
	}
}

// storeServices writes DNS-SD advertisements as an mDNS browse stores them.
func storeServices(t *testing.T, ctx context.Context, database *db.DB, hosts []*Host, now time.Time) {
	t.Helper()
	fact := func(key, value string) capability.StoredFact {
		output, ok := capability.Lookup(key)
		require.True(t, ok, key)
		return capability.StoredFact{Source: key, ParserRef: output.ParserRef, Value: value}
	}
	c := &copier{t: t, ctx: ctx, table: "identity_observations", columns: []string{
		"host_id", "address", "observed_at", "state", "source", "virtual_host", "evidence", "observed_mac",
		"probe_state", "period",
	}}
	for _, h := range hosts {
		for _, s := range h.Services {
			port := fmt.Sprint(s.Port)
			facts := []capability.StoredFact{fact("mdns.service.type", s.Type), fact("mdns.service.port", port)}
			if s.Model != "" {
				facts = append(facts, fact("mdns.service.model", s.Model))
			}
			evidence, err := json.Marshal(facts)
			require.NoError(t, err)
			c.add(h.ID, h.IP, now.Add(-time.Hour), "collected", "mdns.service", s.Type+":"+port,
				string(evidence), h.MAC, 0, 0)
		}
	}
	c.flush(database)
}

// storeIdentities publishes the recognition of the observations the database
// recorded, as re-evaluation would, and the operator's rejections of them.
func storeIdentities(t *testing.T, ctx context.Context, database *db.DB, hosts []*Host, now time.Time) {
	t.Helper()
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	rows, err := database.QueryContext(ctx, `SELECT id, host_id, host(address), port, transport, virtual_host,
		state, source, evidence, observed_at FROM identity_observations WHERE state <> 'collected'
		ORDER BY host_id, observed_at, id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	runs := &copier{t: t, ctx: ctx, table: "identity_runs", columns: []string{"observation_id", "revision", "claims"}}
	claimed := map[string]identity.Claim{} // by host, port and product
	for rows.Next() {
		var o identity.Observation
		var evidence []byte
		s := &o.Subject
		require.NoError(t, rows.Scan(&o.ID, &s.HostID, &s.Address, &s.Port, &s.Transport, &s.VirtualHost,
			&o.State, &o.Source, &evidence, &o.ObservedAt))
		s.Scope = "local"
		require.NoError(t, json.Unmarshal(evidence, &o.Evidence))
		claims := catalog.Recognize(o)
		if claims == nil {
			claims = []identity.Claim{}
		}
		for i := range claims {
			claimed[fmt.Sprintf("%s/%d/%s", s.HostID, s.Port, claims[i].Product)] = claims[i]
		}
		data, err := json.Marshal(claims)
		require.NoError(t, err)
		runs.add(o.ID, catalog.Revision(), string(data))
	}
	require.NoError(t, rows.Err())
	runs.flush(database)
	storeDecisions(t, ctx, database, hosts, claimed, now)
}

func storeDecisions(t *testing.T, ctx context.Context, database *db.DB, hosts []*Host,
	claimed map[string]identity.Claim, now time.Time) {
	t.Helper()
	decisions := &copier{t: t, ctx: ctx, table: "identity_decisions", columns: []string{
		"id", "host_id", "action", "kind", "address", "transport", "port", "virtual_host", "product_id",
		"label", "family", "version", "edition", "build", "confirmed", "reason", "decided_at",
	}}
	live := &copier{t: t, ctx: ctx, table: "identity_live_decisions", columns: []string{"host_id", "decision_id"}}
	for _, h := range hosts {
		if action := h.Review.Answer; action != "" {
			if action == "confirmed" {
				action = "select"
			}
			id := uuid.NewString()
			decisions.add(id, h.ID, action, "hardware", nil, "", 0, "", modelID(h),
				"", "", "", "", "", false, "", now.Add(-day))
			live.add(h.ID, id)
		}
		if product := rejectedProduct(h); product != "" {
			port := h.Review.RejectPort
			_, ok := claimed[fmt.Sprintf("%s/%d/%s", h.ID, port, product)]
			require.True(t, ok, "host %s has no claim to reject for %s", h.ID, product)
			id := uuid.NewString()
			decisions.add(id, h.ID, "reject", "software", h.IP, "tcp", port, "", product,
				"", "", "", "", "", false, "", now)
			live.add(h.ID, id)
		}
	}
	decisions.flush(database)
	live.flush(database)
}

// storedTables hold the rows that drive the cost of the queries.
var storedTables = []string{
	"hosts", "scan_jobs", "port_scans", "port_banners", "identity_observations", "identity_runs",
	"identity_decisions", "identity_live_decisions", "certificates", "host_dns_records",
	"host_snmp_data", "dns_zone_records",
	"address_periods", "address_ports",
}

func tableRows(t *testing.T, ctx context.Context, database *db.DB) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range storedTables {
		var n int
		require.NoError(t, database.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+pq.QuoteIdentifier(table)).Scan(&n))
		out[table] = n
	}
	return out
}

// expectedRows are the rows each table should hold for hosts: those store
// writes, and those the database derives from them. A port result naming a
// product and a detected OS are each observed and then recognized.
func expectedRows(hosts []*Host) map[string]int {
	rows := map[string]int{}
	for _, table := range storedTables {
		rows[table] = 0
	}
	type job struct {
		block, daysAgo int
		earlier        bool
	}
	jobs := map[job]bool{}
	rows["hosts"], rows["address_periods"] = len(hosts), len(hosts)
	for _, h := range hosts {
		recognized := min(len(h.OSName), 1)
		for _, p := range h.Ports {
			rows["port_scans"]++
			jobs[job{h.Index / hostsPerJob, h.ScanDaysAgo, false}] = true
			if p.Before != "" {
				rows["port_scans"]++
				jobs[job{h.Index / hostsPerJob, h.ScanDaysAgo, true}] = true
			}
			rows["port_banners"] += min(len(p.Banner), 1)
			recognized += min(len(p.Product), 1)
		}
		rows["address_ports"] += len(h.Ports)
		rows["identity_runs"] += recognized
		rows["identity_observations"] += recognized + len(h.Services)
		rows["identity_decisions"] += min(len(rejectedProduct(h)), 1) + min(len(h.Review.Answer), 1)
		rows["identity_live_decisions"] = rows["identity_decisions"]
		rows["certificates"] += len(h.Certs)
		rows["host_dns_records"] += len(h.PTR) + min(len(h.GeneratedPTR), 1)
		rows["host_snmp_data"] += min(len(h.SNMP+h.BinarySNMP), 1)
		rows["dns_zone_records"] += min(len(h.ZoneA), 1) + min(len(h.ZoneC), 1)
	}
	rows["scan_jobs"] = len(jobs)
	return rows
}
