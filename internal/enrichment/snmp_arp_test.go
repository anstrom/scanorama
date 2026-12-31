package enrichment

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/gosnmp/gosnmp"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// ── OID and value parsing ────────────────────────────────────────────────────

func physPDU(index string, mac []byte) gosnmp.SnmpPDU {
	return gosnmp.SnmpPDU{Name: oidIPNetToPhysicalPhysAddress + "." + index, Type: gosnmp.OctetString, Value: mac}
}

func mediaPDU(index string, mac []byte) gosnmp.SnmpPDU {
	return gosnmp.SnmpPDU{Name: oidIPNetToMediaPhysAddress + "." + index, Type: gosnmp.OctetString, Value: mac}
}

var (
	macA = []byte{0xbc, 0x24, 0x11, 0x00, 0x00, 0x01}
	macB = []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55}
)

func entryStrings(entries []ARPEntry) map[string]string {
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		out[e.IP.String()] = e.MAC.String()
	}
	return out
}

func TestParseIPNetToPhysical(t *testing.T) {
	pdus := []gosnmp.SnmpPDU{
		// ifIndex 3, IPv4, length 4, 192.168.0.10
		physPDU("3.1.4.192.168.0.10", macA),
		// ifIndex 7, IPv6, length 16, 2001:db8::5
		physPDU("7.2.16.32.1.13.184.0.0.0.0.0.0.0.0.0.0.0.5", macB),
		// gosnmp names without the leading dot parse the same.
		{Name: oidIPNetToPhysicalPhysAddress[1:] + ".3.1.4.192.168.0.11", Value: macB},
		// ipv4z (type 3) carries a zone index: skipped.
		physPDU("3.3.8.192.168.0.12.0.0.0.1", macA),
		// Length disagrees with the octets that follow.
		physPDU("3.1.4.192.168.0.13.9", macA),
		// IPv4 type with an IPv6 length.
		physPDU("3.1.16.0.0.0.0.0.0.0.0.0.0.0.0.192.168.0.14", macA),
		// Octet out of range.
		physPDU("3.1.4.192.168.0.300", macA),
		// Index too short.
		physPDU("3.1", macA),
		// Not a number.
		physPDU("3.1.4.192.168.x.15", macA),
		// Another column of the table.
		{Name: ".1.3.6.1.2.1.4.35.1.6.3.1.4.192.168.0.16", Value: 3},
	}

	got := entryStrings(ParseIPNetToPhysical(pdus))

	assert.Equal(t, map[string]string{
		"192.168.0.10": "bc:24:11:00:00:01",
		"2001:db8::5":  "00:11:22:33:44:55",
		"192.168.0.11": "00:11:22:33:44:55",
	}, got)
}

func TestParseIPNetToMedia(t *testing.T) {
	pdus := []gosnmp.SnmpPDU{
		mediaPDU("2.192.168.0.20", macA),
		// The MAC may arrive as a string as well as []byte.
		{Name: oidIPNetToMediaPhysAddress + ".2.192.168.0.21", Value: string(macB)},
		mediaPDU("2.192.168.0", macA),        // too short
		mediaPDU("2.192.168.0.22.1", macA),   // too long
		mediaPDU("2.192.168.0.256", macA),    // octet out of range
		mediaPDU("x.192.168.0.23", macA),     // bad ifIndex
		physPDU("2.1.4.192.168.0.24", macA),  // other table
		mediaPDU("2.192.168.0.25", []byte{}), // empty value
	}

	got := entryStrings(ParseIPNetToMedia(pdus))

	assert.Equal(t, map[string]string{
		"192.168.0.20": "bc:24:11:00:00:01",
		"192.168.0.21": "00:11:22:33:44:55",
	}, got)
}

func TestHostMAC_FiltersAddressesThatNameNoHost(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{"unicast bytes", macA, "bc:24:11:00:00:01"},
		{"unicast string", string(macB), "00:11:22:33:44:55"},
		{"incomplete entry", []byte{0, 0, 0, 0, 0, 0}, ""},
		{"broadcast", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, ""},
		{"IPv4 multicast", []byte{0x01, 0x00, 0x5e, 0x00, 0x00, 0xfb}, ""},
		{"IPv6 multicast", []byte{0x33, 0x33, 0x00, 0x00, 0x00, 0x01}, ""},
		{"too short", []byte{0xbc, 0x24, 0x11}, ""},
		{"EUI-64", []byte{0xbc, 0x24, 0x11, 0xff, 0xfe, 0x00, 0x00, 0x01}, ""},
		{"not an octet string", 42, ""},
		{"nil", nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := hostMAC(tc.value)
			if tc.want == "" {
				assert.Nil(t, got)
				return
			}
			assert.Equal(t, tc.want, got.String())
		})
	}
}

// ── WalkARPTable ─────────────────────────────────────────────────────────────

// stubWalker answers BulkWalkAll from canned results per root OID and
// records which roots were walked.
type stubWalker struct {
	results map[string][]gosnmp.SnmpPDU
	errs    map[string]error
	walked  []string
}

func (w *stubWalker) BulkWalkAll(root string) ([]gosnmp.SnmpPDU, error) {
	w.walked = append(w.walked, root)
	return w.results[root], w.errs[root]
}

// walkNet is the network the WalkARPTable tests read a gateway for.
func walkNet(t *testing.T, cidr string) *net.IPNet {
	t.Helper()
	_, ipNet, err := net.ParseCIDR(cidr)
	require.NoError(t, err)
	return ipNet
}

func TestWalkARPTable_PrefersIPNetToPhysical(t *testing.T) {
	w := &stubWalker{results: map[string][]gosnmp.SnmpPDU{
		oidIPNetToPhysicalPhysAddress: {physPDU("3.1.4.192.168.0.10", macA)},
		oidIPNetToMediaPhysAddress:    {mediaPDU("2.192.168.0.20", macB)},
	}}

	entries, err := WalkARPTable(w, walkNet(t, "192.168.0.0/24"))

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"192.168.0.10": "bc:24:11:00:00:01"}, entryStrings(entries))
	assert.Equal(t, []string{oidIPNetToPhysicalPhysAddress}, w.walked, "the legacy table is not walked")
}

func TestWalkARPTable_FallsBackToIPNetToMedia(t *testing.T) {
	for name, modern := range map[string]struct {
		pdus []gosnmp.SnmpPDU
		err  error
	}{
		"empty table":       {},
		"no usable entries": {pdus: []gosnmp.SnmpPDU{physPDU("3.1.4.192.168.0.10", []byte{0, 0, 0, 0, 0, 0})}},
		"walk error":        {err: errors.New("no such object")},
		"partial walk then error": {
			pdus: []gosnmp.SnmpPDU{physPDU("3.1.4.192.168.0.10", macA)},
			err:  errors.New("request timeout"),
		},
		"only IPv6 and other subnets": {pdus: []gosnmp.SnmpPDU{
			physPDU("3.2.16.254.128.0.0.0.0.0.0.0.0.0.0.0.0.0.1", macA),
			physPDU("3.1.4.10.0.0.5", macA),
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := &stubWalker{
				results: map[string][]gosnmp.SnmpPDU{
					oidIPNetToPhysicalPhysAddress: modern.pdus,
					oidIPNetToMediaPhysAddress:    {mediaPDU("2.192.168.0.20", macB)},
				},
				errs: map[string]error{oidIPNetToPhysicalPhysAddress: modern.err},
			}

			entries, err := WalkARPTable(w, walkNet(t, "192.168.0.0/24"))

			require.NoError(t, err)
			assert.Equal(t, map[string]string{"192.168.0.20": "00:11:22:33:44:55"}, entryStrings(entries),
				"only the legacy table's entries are used")
			assert.Equal(t, []string{oidIPNetToPhysicalPhysAddress, oidIPNetToMediaPhysAddress}, w.walked)
		})
	}
}

func TestWalkARPTable_IPv6NetworkUsesOnlyIPNetToPhysical(t *testing.T) {
	ipv6Net := walkNet(t, "fe80::/64")

	t.Run("an empty table is not an error", func(t *testing.T) {
		w := &stubWalker{results: map[string][]gosnmp.SnmpPDU{
			oidIPNetToMediaPhysAddress: {mediaPDU("2.192.168.0.20", macB)},
		}}

		entries, err := WalkARPTable(w, ipv6Net)

		require.NoError(t, err)
		assert.Empty(t, entries)
		assert.Equal(t, []string{oidIPNetToPhysicalPhysAddress}, w.walked, "the IPv4-only table is not walked")
	})

	t.Run("a failed walk is an error", func(t *testing.T) {
		timeout := errors.New("request timeout")
		w := &stubWalker{
			results: map[string][]gosnmp.SnmpPDU{
				oidIPNetToPhysicalPhysAddress: {physPDU("3.2.16.254.128.0.0.0.0.0.0.0.0.0.0.0.0.0.1", macA)},
			},
			errs: map[string]error{oidIPNetToPhysicalPhysAddress: timeout},
		}

		entries, err := WalkARPTable(w, ipv6Net)

		require.ErrorIs(t, err, timeout)
		assert.Nil(t, entries, "a partial walk is discarded")
		assert.Equal(t, []string{oidIPNetToPhysicalPhysAddress}, w.walked)
	})
}

func TestWalkARPTable_ErrorsWhenNeitherTableWalks(t *testing.T) {
	timeout := errors.New("request timeout")
	w := &stubWalker{
		results: map[string][]gosnmp.SnmpPDU{
			oidIPNetToPhysicalPhysAddress: {physPDU("3.1.4.192.168.0.10", macA)},
			oidIPNetToMediaPhysAddress:    {mediaPDU("2.192.168.0.20", macB)},
		},
		errs: map[string]error{
			oidIPNetToPhysicalPhysAddress: timeout,
			oidIPNetToMediaPhysAddress:    timeout,
		},
	}

	entries, err := WalkARPTable(w, walkNet(t, "192.168.0.0/24"))

	require.ErrorIs(t, err, timeout)
	assert.Nil(t, entries, "partial walks of both tables are discarded")
}

func TestWalkARPTable_ErrorsWhenFallbackFails(t *testing.T) {
	timeout := errors.New("request timeout")
	w := &stubWalker{
		results: map[string][]gosnmp.SnmpPDU{oidIPNetToMediaPhysAddress: {mediaPDU("2.192.168.0.20", macB)}},
		errs:    map[string]error{oidIPNetToMediaPhysAddress: timeout},
	}

	entries, err := WalkARPTable(w, walkNet(t, "192.168.0.0/24"))

	require.ErrorIs(t, err, timeout)
	assert.Nil(t, entries, "a partial legacy walk is discarded")
}

// ── routerARPMACs ────────────────────────────────────────────────────────────

func TestRouterARPMACs(t *testing.T) {
	_, ipNet, err := net.ParseCIDR("192.168.0.0/24")
	require.NoError(t, err)
	proxy := net.HardwareAddr{0x00, 0x0c, 0x29, 0xaa, 0xbb, 0xcc}
	entry := func(ip string, mac net.HardwareAddr) ARPEntry { return ARPEntry{IP: net.ParseIP(ip), MAC: mac} }

	entries := make([]ARPEntry, 0, 6+maxIPsPerRouterMAC+1)
	entries = append(entries,
		entry("192.168.0.10", macA),
		entry("192.168.0.10", macA), // listed twice (two interfaces): still one MAC
		entry("10.0.0.5", macB),     // outside the network
		entry("192.168.0.11", macA), // a host with two addresses keeps both
		entry("192.168.0.12", macB), // an address listed with two MACs is ambiguous
		entry("192.168.0.12", net.HardwareAddr{0x00, 0x11, 0x22, 0x33, 0x44, 0x66}),
	)
	for i := range maxIPsPerRouterMAC + 1 { // proxy ARP: one MAC for many addresses
		entries = append(entries, entry(net.IPv4(192, 168, 0, byte(100+i)).String(), proxy))
	}

	got := routerARPMACs(entries, ipNet)

	assert.Equal(t, map[string]string{
		"192.168.0.10": "bc:24:11:00:00:01",
		"192.168.0.11": "bc:24:11:00:00:01",
	}, got)
}

// ── RouterARPEnricher ────────────────────────────────────────────────────────

type stubGatewayNetworks struct {
	networks []db.GatewayNetwork
	err      error
	cidr     string
}

func (s *stubGatewayNetworks) ListGatewayNetworks(_ context.Context, cidr string) ([]db.GatewayNetwork, error) {
	s.cidr = cidr
	return s.networks, s.err
}

func (*stubGatewayNetworks) ApplicableUserExclusions(context.Context, []string) (db.ExclusionList, error) {
	return db.ExclusionList{}, nil
}

type stubCommunity struct {
	community string
	err       error
	network   *uuid.UUID
}

func (s *stubCommunity) GetEffectiveCommunity(_ context.Context, networkID *uuid.UUID) (string, error) {
	s.network = networkID
	return s.community, s.err
}

// recordingHosts is a real *db.HostRepository over sqlmock whose device type
// and knowledge score refreshes are recorded instead of run.
type recordingHosts struct {
	*db.HostRepository
	mu        sync.Mutex
	refreshed []uuid.UUID
	scored    []uuid.UUID
}

func (h *recordingHosts) RefreshDeviceType(_ context.Context, id uuid.UUID) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refreshed = append(h.refreshed, id)
	return nil
}

func (h *recordingHosts) RecalculateKnowledgeScore(_ context.Context, id uuid.UUID) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.scored = append(h.scored, id)
	return nil
}

func newRouterARPMockDB(t *testing.T) (*db.DB, sqlmock.Sqlmock) {
	t.Helper()
	rawDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawDB.Close() })
	return &db.DB{DB: sqlx.NewDb(rawDB, "sqlmock")}, mock
}

func dialStub(w SNMPWalker, target, community *string) SNMPDialer {
	return func(_ context.Context, gotTarget, gotCommunity string) (SNMPWalker, func(), error) {
		*target, *community = gotTarget, gotCommunity
		return w, func() {}, nil
	}
}

const (
	candidatesQuery = `SELECT id, host\(ip_address\), COALESCE\(mac_address::text, ''\),\s+EXISTS\(.+\)\s+FROM hosts`
	lockHostQuery   = `FROM hosts h\s+WHERE h.id = \$1 AND h.ip_address = \$2::inet`
	setMACQuery     = `UPDATE hosts SET`
	knownMACQuery   = `INSERT INTO host_known_macs`
	conflictQuery   = `INSERT INTO host_mac_conflicts`
	clearQuery      = `DELETE FROM host_mac_conflicts WHERE host_id = \$1 AND \(mac_source = \$2 OR`
)

// TestRouterARPEnricher_FillsMatchingHosts walks a stubbed gateway and checks,
// through sqlmock, which hosts get a MAC: a host the gateway knows gets its
// MAC, the router source and the OUI vendor; a host the gateway does not
// know, and a host whose MAC is already right, are left alone. Hosts with a
// locally seen MAC never reach the update: the candidate query leaves them
// out.
func TestRouterARPEnricher_FillsMatchingHosts(t *testing.T) {
	database, mock := newRouterARPMockDB(t)
	hosts := &recordingHosts{HostRepository: db.NewHostRepository(database)}
	network := db.GatewayNetwork{ID: uuid.New(), CIDR: "192.168.0.0/24", GatewayIP: "10.0.0.1"}
	creds := &stubCommunity{community: "s3cret"}
	walker := &stubWalker{results: map[string][]gosnmp.SnmpPDU{
		oidIPNetToPhysicalPhysAddress: {
			physPDU("3.1.4.192.168.0.10", macA), // matches a host without a MAC
			physPDU("3.1.4.192.168.0.11", macB), // matches a host that already has it
			physPDU("3.1.4.192.168.0.99", macB), // no host at this address
			physPDU("3.1.4.10.0.0.7", macA),     // outside the network
		},
	}}
	var target, community string
	e := newRouterARPEnricher(&stubGatewayNetworks{}, hosts, creds, dialStub(walker, &target, &community), nil)

	matched, unknown, current := uuid.New(), uuid.New(), uuid.New()
	mock.ExpectQuery(candidatesQuery).
		WithArgs("192.168.0.0/24", db.MACSourceRouterARP).
		WillReturnRows(sqlmock.NewRows([]string{"id", "host", "mac", "conflict"}).
			AddRow(matched, "192.168.0.10", "", false).
			AddRow(unknown, "192.168.0.20", "", false).
			AddRow(current, "192.168.0.11", "00:11:22:33:44:55", false))
	mock.ExpectBegin()
	mock.ExpectQuery(lockHostQuery).WithArgs(matched, "192.168.0.10", "bc:24:11:00:00:01").
		WillReturnRows(sqlmock.NewRows([]string{"mac", "source", "known", "is_vip"}).AddRow("", "", false, false))
	mock.ExpectExec(setMACQuery).
		WithArgs(matched, "bc:24:11:00:00:01", "Proxmox Server Solutions GmbH", db.MACSourceRouterARP).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(knownMACQuery).
		WithArgs(matched, "bc:24:11:00:00:01").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(clearQuery).WithArgs(matched, db.MACSourceRouterARP).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	res, err := e.EnrichNetwork(context.Background(), network)

	require.NoError(t, err)
	assert.Equal(t, RouterARPResult{Entries: 3, Updated: 1}, res)
	assert.Equal(t, "10.0.0.1", target)
	assert.Equal(t, "s3cret", community)
	require.NotNil(t, creds.network)
	assert.Equal(t, network.ID, *creds.network, "the network's own credentials are looked up")
	assert.Equal(t, []uuid.UUID{matched}, hosts.refreshed)
	assert.Equal(t, []uuid.UUID{matched}, hosts.scored)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A host that gained a local MAC between the candidate query and the update
// is not touched.
func TestRouterARPEnricher_SkipsHostThatGainedLocalMAC(t *testing.T) {
	database, mock := newRouterARPMockDB(t)
	hosts := &recordingHosts{HostRepository: db.NewHostRepository(database)}
	walker := &stubWalker{results: map[string][]gosnmp.SnmpPDU{
		oidIPNetToMediaPhysAddress: {mediaPDU("2.192.168.0.10", macA)},
	}}
	var target, community string
	e := newRouterARPEnricher(&stubGatewayNetworks{}, hosts, &stubCommunity{community: "public"},
		dialStub(walker, &target, &community), nil)

	id := uuid.New()
	mock.ExpectQuery(candidatesQuery).
		WillReturnRows(sqlmock.NewRows([]string{"id", "host", "mac", "conflict"}).AddRow(id, "192.168.0.10", "", false))
	mock.ExpectBegin()
	mock.ExpectQuery(lockHostQuery).
		WillReturnRows(sqlmock.NewRows([]string{"mac", "source", "known", "is_vip"}).
			AddRow("00:11:22:33:44:55", db.MACSourceARP, false, false))
	mock.ExpectRollback()

	res, err := e.EnrichNetwork(context.Background(),
		db.GatewayNetwork{ID: uuid.New(), CIDR: "192.168.0.0/24", GatewayIP: "192.168.0.1"})

	require.NoError(t, err)
	assert.Equal(t, 0, res.Updated)
	assert.Empty(t, hosts.refreshed)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A host whose router MAC is right again is updated only when a conflict it can
// end is pending. Its MAC did not change, so nothing is refreshed.
func TestRouterARPEnricher_ClearsConflictWhenOwnMACIsBack(t *testing.T) {
	database, mock := newRouterARPMockDB(t)
	hosts := &recordingHosts{HostRepository: db.NewHostRepository(database)}
	walker := &stubWalker{results: map[string][]gosnmp.SnmpPDU{
		oidIPNetToPhysicalPhysAddress: {physPDU("3.1.4.192.168.0.10", macA)},
	}}
	var target, community string
	e := newRouterARPEnricher(&stubGatewayNetworks{}, hosts, &stubCommunity{community: "public"},
		dialStub(walker, &target, &community), nil)

	id := uuid.New()
	mock.ExpectQuery(candidatesQuery).
		WillReturnRows(sqlmock.NewRows([]string{"id", "host", "mac", "conflict"}).
			AddRow(id, "192.168.0.10", "bc:24:11:00:00:01", true))
	mock.ExpectBegin()
	mock.ExpectQuery(lockHostQuery).WithArgs(id, "192.168.0.10", "bc:24:11:00:00:01").
		WillReturnRows(sqlmock.NewRows([]string{"mac", "source", "known", "is_vip"}).
			AddRow("bc:24:11:00:00:01", db.MACSourceRouterARP, true, false))
	mock.ExpectExec(clearQuery).WithArgs(id, db.MACSourceRouterARP).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := e.EnrichNetwork(context.Background(),
		db.GatewayNetwork{ID: uuid.New(), CIDR: "192.168.0.0/24", GatewayIP: "192.168.0.1"})

	require.NoError(t, err)
	assert.Equal(t, RouterARPResult{Entries: 1}, res)
	assert.Empty(t, hosts.refreshed)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A host whose router MAC changed to one it is not known to have keeps its
// MAC; the change is recorded as a conflict and nothing is refreshed.
func TestRouterARPEnricher_RecordsChangedRouterMACAsConflict(t *testing.T) {
	database, mock := newRouterARPMockDB(t)
	hosts := &recordingHosts{HostRepository: db.NewHostRepository(database)}
	walker := &stubWalker{results: map[string][]gosnmp.SnmpPDU{
		oidIPNetToPhysicalPhysAddress: {physPDU("3.1.4.192.168.0.10", macA)},
	}}
	var target, community string
	e := newRouterARPEnricher(&stubGatewayNetworks{}, hosts, &stubCommunity{community: "public"},
		dialStub(walker, &target, &community), nil)

	id := uuid.New()
	mock.ExpectQuery(candidatesQuery).
		WillReturnRows(sqlmock.NewRows([]string{"id", "host", "mac", "conflict"}).
			AddRow(id, "192.168.0.10", "00:11:22:33:44:55", false))
	mock.ExpectBegin()
	mock.ExpectQuery(lockHostQuery).WithArgs(id, "192.168.0.10", "bc:24:11:00:00:01").
		WillReturnRows(sqlmock.NewRows([]string{"mac", "source", "known", "is_vip"}).
			AddRow("00:11:22:33:44:55", db.MACSourceRouterARP, false, false))
	mock.ExpectExec(conflictQuery).WithArgs(id, "bc:24:11:00:00:01", "Proxmox Server Solutions GmbH",
		db.MACSourceRouterARP).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := e.EnrichNetwork(context.Background(),
		db.GatewayNetwork{ID: uuid.New(), CIDR: "192.168.0.0/24", GatewayIP: "192.168.0.1"})

	require.NoError(t, err)
	assert.Equal(t, RouterARPResult{Entries: 1, Conflicts: 1}, res)
	assert.Empty(t, hosts.refreshed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRouterARPEnricher_NoEntriesSkipsHostQuery(t *testing.T) {
	database, mock := newRouterARPMockDB(t)
	hosts := &recordingHosts{HostRepository: db.NewHostRepository(database)}
	var target, community string
	e := newRouterARPEnricher(&stubGatewayNetworks{}, hosts, &stubCommunity{community: "public"},
		dialStub(&stubWalker{}, &target, &community), nil)

	res, err := e.EnrichNetwork(context.Background(),
		db.GatewayNetwork{ID: uuid.New(), CIDR: "192.168.0.0/24", GatewayIP: "192.168.0.1"})

	require.NoError(t, err)
	assert.Equal(t, RouterARPResult{}, res)
	require.NoError(t, mock.ExpectationsWereMet(), "no host query without entries")
}

func TestRouterARPEnricher_SecurityFix_CheckGatewayExclusionsBeforeSNMP(t *testing.T) {
	// The gateway can be outside the network whose hosts it serves.
	network := db.GatewayNetwork{ID: uuid.New(), CIDR: "192.0.2.128/25", GatewayIP: "192.0.2.1"}
	lookupErr := errors.New("exclusion lookup failed")
	for _, tc := range []struct {
		name      string
		exclusion string
		err       error
		excluded  bool
	}{
		{name: "allowed", exclusion: "192.0.2.128/25"},
		{name: "network exclusion", exclusion: "192.0.2.0/28", excluded: true},
		{name: "global exclusion", exclusion: "192.0.2.1/32", excluded: true},
		{name: "lookup error", err: lookupErr},
	} {
		for _, path := range []string{"direct", "sweep"} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				database, mock := newRouterARPMockDB(t)
				if path == "sweep" {
					mock.ExpectQuery("FROM networks").WithArgs(network.CIDR).
						WillReturnRows(sqlmock.NewRows([]string{"id", "cidr", "host"}).
							AddRow(network.ID, network.CIDR, network.GatewayIP))
				}
				query := mock.ExpectQuery(`e\.network_id IS NULL OR n\.cidr && ANY`).
					WithArgs(pq.Array([]string{network.CIDR, network.GatewayIP + "/32"}), false)
				if tc.err != nil {
					query.WillReturnError(tc.err)
				} else {
					query.WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow(tc.exclusion))
				}

				var logs bytes.Buffer
				var target, community string
				creds := &stubCommunity{community: "test-community"}
				e := newRouterARPEnricher(db.NewNetworkRepository(database), nil, creds,
					dialStub(&stubWalker{}, &target, &community), slog.New(slog.NewTextHandler(&logs, nil)))
				if path == "sweep" {
					e.OnSweep(network.CIDR)
					if tc.err != nil {
						assert.Contains(t, logs.String(), "enrichment failed")
					} else if tc.excluded {
						assert.Contains(t, logs.String(), "skipping excluded gateway")
						assert.NotContains(t, logs.String(), "enriched network")
					}
				} else {
					res, err := e.EnrichNetwork(t.Context(), network)
					assert.ErrorIs(t, err, tc.err)
					assert.Equal(t, tc.excluded, res.GatewayExcluded)
				}

				if tc.excluded || tc.err != nil {
					assert.Empty(t, target)
					assert.Nil(t, creds.network)
				} else {
					assert.Equal(t, network.GatewayIP, target)
					assert.Equal(t, &network.ID, creds.network)
				}
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}

func TestRouterARPEnricher_Errors(t *testing.T) {
	network := db.GatewayNetwork{ID: uuid.New(), CIDR: "192.168.0.0/24", GatewayIP: "192.168.0.1"}
	boom := errors.New("boom")
	okDial := func(context.Context, string, string) (SNMPWalker, func(), error) {
		return &stubWalker{}, func() {}, nil
	}

	t.Run("credentials", func(t *testing.T) {
		e := newRouterARPEnricher(&stubGatewayNetworks{}, nil, &stubCommunity{err: boom}, okDial, nil)
		_, err := e.EnrichNetwork(context.Background(), network)
		require.ErrorIs(t, err, boom)
	})

	t.Run("dial", func(t *testing.T) {
		dial := func(context.Context, string, string) (SNMPWalker, func(), error) { return nil, nil, boom }
		e := newRouterARPEnricher(&stubGatewayNetworks{}, nil, &stubCommunity{}, dial, nil)
		_, err := e.EnrichNetwork(context.Background(), network)
		require.ErrorIs(t, err, boom)
	})

	t.Run("walk", func(t *testing.T) {
		w := &stubWalker{errs: map[string]error{oidIPNetToPhysicalPhysAddress: boom, oidIPNetToMediaPhysAddress: boom}}
		var target, community string
		e := newRouterARPEnricher(&stubGatewayNetworks{}, nil, &stubCommunity{}, dialStub(w, &target, &community), nil)
		_, err := e.EnrichNetwork(context.Background(), network)
		require.ErrorIs(t, err, boom)
	})

	t.Run("bad cidr", func(t *testing.T) {
		e := newRouterARPEnricher(&stubGatewayNetworks{}, nil, &stubCommunity{}, okDial, nil)
		_, err := e.EnrichNetwork(context.Background(), db.GatewayNetwork{ID: uuid.New(), CIDR: "nope"})
		require.Error(t, err)
	})

	t.Run("busy", func(t *testing.T) {
		dialed := false
		dial := func(context.Context, string, string) (SNMPWalker, func(), error) {
			dialed = true
			return &stubWalker{}, func() {}, nil
		}
		e := newRouterARPEnricher(&stubGatewayNetworks{networks: []db.GatewayNetwork{network}}, nil,
			&stubCommunity{}, dial, nil)
		e.inflight.Store(network.ID, struct{}{})
		_, err := e.EnrichNetwork(context.Background(), network)
		require.ErrorIs(t, err, errRouterARPBusy)

		e.EnrichOverlapping(context.Background(), network.CIDR)
		assert.False(t, dialed, "a network already being walked is skipped")
	})
}

// EnrichOverlapping walks every gateway network that overlaps the swept
// range and carries on past one that fails.
func TestRouterARPEnricher_EnrichOverlapping(t *testing.T) {
	failing := db.GatewayNetwork{ID: uuid.New(), CIDR: "192.168.0.0/24", GatewayIP: "192.168.0.1"}
	working := db.GatewayNetwork{ID: uuid.New(), CIDR: "192.168.1.0/24", GatewayIP: "192.168.1.1"}
	networks := &stubGatewayNetworks{networks: []db.GatewayNetwork{failing, working}}
	var dialed []string
	dial := func(_ context.Context, target, _ string) (SNMPWalker, func(), error) {
		dialed = append(dialed, target)
		if target == failing.GatewayIP {
			return nil, nil, errors.New("unreachable")
		}
		return &stubWalker{}, func() {}, nil
	}
	e := newRouterARPEnricher(networks, nil, &stubCommunity{community: "public"}, dial, nil)

	e.EnrichOverlapping(context.Background(), "192.168.0.0/23")

	assert.Equal(t, "192.168.0.0/23", networks.cidr)
	assert.Equal(t, []string{"192.168.0.1", "192.168.1.1"}, dialed)
}

func TestRouterARPEnricher_EnrichOverlappingListError(t *testing.T) {
	dialed := false
	dial := func(context.Context, string, string) (SNMPWalker, func(), error) {
		dialed = true
		return &stubWalker{}, func() {}, nil
	}
	e := newRouterARPEnricher(&stubGatewayNetworks{err: errors.New("db down")}, nil, &stubCommunity{}, dial, nil)

	e.EnrichOverlapping(context.Background(), "192.168.0.0/24")

	assert.False(t, dialed)
}
