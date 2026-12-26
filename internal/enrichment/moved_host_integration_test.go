//go:build integration

package enrichment

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/gosnmp/gosnmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// addressChanges is what can happen to a host's address between the probe of
// that address and the write of its answer, and whether the answer is still the
// host's then.
var addressChanges = map[string]struct {
	update string
	kept   bool
}{
	"pending conflict": {`INSERT INTO host_mac_conflicts (host_id, reported_mac)
		VALUES ($1, '02:00:00:00:00:01')`, false},
	"kept its address": {`UPDATE hosts SET status = 'up' WHERE id = $1`, true},
	"moved":            {`UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1`, false},
	"marked vacated":   {`UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, false},
}

// changeAddress returns a function that applies one of addressChanges to a host.
func changeAddress(t *testing.T, database *db.DB, id uuid.UUID, update string) func() {
	t.Helper()
	return func() {
		_, err := database.ExecContext(context.Background(), update, id)
		assert.NoError(t, err)
	}
}

// bufferLogger returns a logger and what it logged at level info and above.
func bufferLogger() (*slog.Logger, *bytes.Buffer) {
	var logs bytes.Buffer
	return slog.New(slog.NewTextHandler(&logs, nil)), &logs
}

// assertDropLogged checks that a dropped answer is logged once, with the host's
// ID and not as a failure, and a stored one not at all.
func assertDropLogged(t *testing.T, logs string, id uuid.UUID, dropped bool) {
	t.Helper()
	want := 0
	if dropped {
		want = 1
	}
	assert.Equal(t, want, strings.Count(logs, "moved or has a pending MAC conflict"), logs)
	if dropped {
		assert.Contains(t, logs, "host_id="+id.String())
	}
	assert.NotContains(t, logs, "level=WARN")
	assert.NotContains(t, logs, "level=ERROR")
}

// A host can lose its address to another device while it waits for its mDNS
// lookup or during it. The answer is that device's then (#1940).
func TestMDNSEnricher_EnrichHosts_AddressChangedDuringLookup(t *testing.T) {
	for name, tc := range addressChanges {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			database, target := bannerHostFixture(t)
			change := changeAddress(t, database, target.HostID, tc.update)
			// The next host in the list must get its answer all the same.
			_, other := bannerHostFixture(t)

			e := NewMDNSEnricher()
			logger, logs := bufferLogger()
			e.logger = logger
			e.lookup = func(_ context.Context, ip string) (db.MDNSInfo, error) {
				if ip == net.ParseIP(target.IP).String() {
					change()
				}
				return db.MDNSInfo{Name: "tv.local", Model: "Example1,1", OSXVersion: "23"}, nil
			}
			hosts := []*db.Host{
				{ID: target.HostID, IPAddress: db.IPAddr{IP: net.ParseIP(target.IP)}},
				{ID: other.HostID, IPAddress: db.IPAddr{IP: net.ParseIP(other.IP)}},
			}
			updated := e.EnrichHosts(ctx, hosts, db.NewDeviceRepository(database))

			want := []uuid.UUID{other.HostID}
			if tc.kept {
				want = append(want, target.HostID)
			}
			assert.ElementsMatch(t, want, updated)
			repo := db.NewHostRepository(database)
			for _, id := range []uuid.UUID{target.HostID, other.HostID} {
				host, err := repo.GetHost(ctx, id)
				require.NoError(t, err)
				if id == target.HostID && !tc.kept {
					assert.Nil(t, host.MDNSName)
					assert.Nil(t, host.MDNSModel)
					assert.Nil(t, host.MDNSOSXVersion)
					continue
				}
				require.NotNil(t, host.MDNSName)
				assert.Equal(t, "tv.local", *host.MDNSName)
			}
			assertDropLogged(t, logs.String(), target.HostID, !tc.kept)
		})
	}
}

// The same for a host that loses its address while its SNMP agent is read.
func TestSNMPEnricher_EnrichHost_AddressChangedDuringProbe(t *testing.T) {
	for name, tc := range addressChanges {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			database, target := bannerHostFixture(t)
			change := sync.OnceFunc(changeAddress(t, database, target.HostID, tc.update))
			mib := append(ifTableMIB(1),
				gosnmp.SnmpPDU{Name: oidSysName, Type: gosnmp.OctetString, Value: []byte("switch")})
			port := snmpAgent{mib: mib, refuse: func(*gosnmp.SnmpPacket) bool {
				change()
				return false
			}}.start(t)

			repo := db.NewSNMPRepository(database)
			logger, logs := bufferLogger()
			e := NewSNMPEnricher(repo, logger)
			e.mapIP = func(string) string { return "127.0.0.1" }
			require.NoError(t, e.EnrichHost(ctx, SNMPTarget{HostID: target.HostID, IP: target.IP, Port: port}))

			data, err := repo.GetSNMPData(ctx, target.HostID)
			if tc.kept {
				require.NoError(t, err)
				require.NotNil(t, data.SysName)
				assert.Equal(t, "switch", *data.SysName)
			} else {
				assert.True(t, errors.IsNotFound(err), "nothing is stored, got %v, %v", data, err)
				assert.NotContains(t, logs.String(), "enriched host")
			}
			assertDropLogged(t, logs.String(), target.HostID, !tc.kept)
		})
	}
}

// lookupFunc is a HostLookup and a CNAMELookup without aliases.
type lookupFunc func(name string) ([]string, error)

func (f lookupFunc) LookupHost(_ context.Context, name string) ([]string, error) { return f(name) }

func (f lookupFunc) LookupCNAME(_ context.Context, name string) (string, error) { return name, nil }

// Whether a certificate name resolves to an address the host has left says
// nothing about the host, so the earlier result stays.
func TestCertNameVerifier_VerifyHost_AddressChangedDuringLookup(t *testing.T) {
	for name, tc := range addressChanges {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			database, target := bannerHostFixture(t)
			repo := db.NewBannerRepository(database)
			for port, cn := range map[int]string{443: "web.example.com", 8443: "admin.example.com"} {
				requireHeld(t)(repo.UpsertCertificate(ctx, target.IP, &db.Certificate{
					HostID: target.HostID, Port: port, SubjectCN: &cn,
				}))
			}

			change := sync.OnceFunc(changeAddress(t, database, target.HostID, tc.update))
			logger, logs := bufferLogger()
			lookup := lookupFunc(func(string) ([]string, error) {
				change()
				return []string{target.IP}, nil
			})
			v := NewCertNameVerifier(repo).WithLookups(lookup, lookup)
			v.logger = logger
			require.NoError(t, v.VerifyHost(ctx, target.HostID, target.IP))

			certs, err := repo.ListCertificates(ctx, target.HostID)
			require.NoError(t, err)
			require.Len(t, certs, 2)
			for _, c := range certs {
				if tc.kept {
					assert.Equal(t, []string{*c.SubjectCN}, c.DNSNames)
				} else {
					assert.Empty(t, c.DNSNames)
					assert.Nil(t, c.DNSCheckedAt)
				}
			}
			assertDropLogged(t, logs.String(), target.HostID, !tc.kept)
		})
	}
}
