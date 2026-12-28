//go:build integration

package db

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// probeWrite is a write of what a probed address answered for a host.
type probeWrite struct {
	write  func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error)
	stored string // a query for whether the host $1 has it
}

const recordProbeConflict = `INSERT INTO host_mac_conflicts (host_id, reported_mac)
	VALUES ($1, '02:00:00:00:00:01')`

var probeWrites = map[string]probeWrite{
	"DNS records": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			return NewDNSRepository(database).UpsertDNSRecords(ctx, id, IPAddr{IP: net.ParseIP(ip)},
				[]DNSRecord{{RecordType: "PTR", Value: "switch.example.com"}})
		},
		`SELECT EXISTS (SELECT 1 FROM host_dns_records WHERE host_id = $1)`,
	},
	"PTR hostname": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			host := &Host{ID: id, IPAddress: IPAddr{IP: net.ParseIP(ip)}}
			return NewHostRepository(database).SetPTRHostname(ctx, host, "switch.example.com")
		},
		`SELECT hostname IS NOT NULL FROM hosts WHERE id = $1`,
	},
	"replace TLS with HTTP": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			outcome, err := NewBannerRepository(database).ReplaceTLSWithHTTP(
				ctx, ip, time.Now(), plainBanner(id, 443, "http"))
			return outcome == TLSReplaced, err
		},
		bannerStored,
	},
	"replace TLS with SSH": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			outcome, err := NewBannerRepository(database).ReplaceTLSWithSSH(
				ctx, ip, time.Now(), plainBanner(id, 443, "ssh"))
			return outcome == TLSReplaced, err
		},
		bannerStored,
	},
	"mDNS": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			return NewHostRepository(database).UpdateMDNSInfo(
				ctx, id, IPAddr{IP: net.ParseIP(ip)}, MDNSInfo{Name: "tv.local", Model: "Example1,1"})
		},
		`SELECT mdns_name IS NOT NULL OR mdns_model IS NOT NULL FROM hosts WHERE id = $1`,
	},
	"SNMP": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			sysName, uptime, ifCount := "switch", int64(1), 1
			return NewSNMPRepository(database).UpsertSNMPData(ctx, ip, &HostSNMPData{
				HostID: id, SysName: &sysName, SysUptime: &uptime, IfCount: &ifCount,
				Interfaces: JSONB(`[{"name": "eth0"}]`),
			})
		},
		`SELECT EXISTS (SELECT 1 FROM host_snmp_data WHERE host_id = $1)`,
	},
	"banner": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			return NewBannerRepository(database).UpsertPortBanner(ctx, ip, plainBanner(id, 21, "ftp"))
		},
		bannerStored,
	},
	"HTTP banner": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			b, status := plainBanner(id, 80, "http"), int16(200)
			b.HTTPStatusCode, b.HTTPResponseHeaders = &status, JSONB(`{"Server": "example"}`)
			return NewBannerRepository(database).UpsertPortBanner(ctx, ip, b)
		},
		bannerStored,
	},
	"SSH banner": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			return NewBannerRepository(database).UpsertSSHPortData(ctx, ip, plainBanner(id, 22, "ssh"))
		},
		bannerStored,
	},
	"script output": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			title := "Example"
			return NewBannerRepository(database).UpsertNSEPortData(ctx, ip, &PortBanner{
				HostID: id, Port: 80, Protocol: ProtocolTCP, HTTPTitle: &title,
			})
		},
		`SELECT EXISTS (SELECT 1 FROM port_banners WHERE host_id = $1 AND script_title IS NOT NULL)`,
	},
	"extended probe mark": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			return NewBannerRepository(database).MarkExtendedProbeDone(ctx, id, ip, 9000, EvidenceRead{})
		},
		`SELECT EXISTS (SELECT 1 FROM port_banners WHERE host_id = $1 AND extended_probe_done)`,
	},
	"certificate": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			cn, notAfter := "web.example.com", time.Now().Add(time.Hour)
			return NewBannerRepository(database).UpsertCertificate(ctx, ip, &Certificate{
				HostID: id, Port: 443, SubjectCN: &cn, SANs: []string{cn}, NotAfter: &notAfter,
			})
		},
		`SELECT EXISTS (SELECT 1 FROM certificates WHERE host_id = $1)`,
	},
	"certificate names": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			// The certificate is from an earlier scan.
			cn := "web.example.com"
			return NewBannerRepository(database).SetCertificateDNSNames(
				ctx, ip, &Certificate{HostID: id, Port: 443, SubjectCN: &cn}, []string{cn})
		},
		`SELECT EXISTS (SELECT 1 FROM certificates WHERE host_id = $1 AND dns_checked_at IS NOT NULL)`,
	},
}

const bannerStored = `SELECT EXISTS (SELECT 1 FROM port_banners WHERE host_id = $1 AND service IS NOT NULL)`

func (w probeWrite) isStored(t *testing.T, database *DB, id uuid.UUID) bool {
	t.Helper()
	var stored bool
	require.NoError(t, database.QueryRowContext(context.Background(), w.stored, id).Scan(&stored))
	return stored
}

// Seed the certificate before taking the discovery lock. Otherwise its
// foreign key check could wait on the host instead of the write under test.
func probeHost(t *testing.T, database *DB, name string) (id uuid.UUID, ip string) {
	t.Helper()
	id, ip = tlsDataHost(t, database)
	if name == "certificate names" {
		_, err := database.ExecContext(context.Background(), `
			INSERT INTO certificates (id, host_id, port, subject_cn)
			VALUES (gen_random_uuid(), $1, 443, 'web.example.com')`, id)
		require.NoError(t, err)
	}
	return id, ip
}

// The answer of an address is stored for the host that holds it, and for no
// host that has left it (#1940).
func TestProbeWrites_NeedTheProbedAddress(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	for name, w := range probeWrites {
		for change, tc := range map[string]struct {
			update string
			held   bool
		}{
			"pending conflict": {recordProbeConflict, false},
			"floating address": {`WITH vip AS (UPDATE hosts SET is_vip = TRUE WHERE id = $1 RETURNING id)
				INSERT INTO host_mac_conflicts (host_id, reported_mac) SELECT id, '02:00:00:00:00:01' FROM vip`, true},
			"same address": {`UPDATE hosts SET notes = 'edited' WHERE id = $1`, true},
			"moved":        {`UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1`, false},
			"vacated":      {`UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, false},
			"deleted":      {`DELETE FROM hosts WHERE id = $1`, false},
		} {
			t.Run(name+"/"+change, func(t *testing.T) {
				id, ip := probeHost(t, database, name)
				_, err := database.ExecContext(ctx, tc.update, id)
				require.NoError(t, err)

				held, err := w.write(ctx, database, id, ip)
				require.NoError(t, err)
				assert.Equal(t, tc.held, held)
				if change != "deleted" {
					assert.Equal(t, tc.held, w.isStored(t, database, id))
				}
			})
		}
	}
}

// There is no gap between the check and the write: a write that meets a takeover
// in progress waits for it and then goes by its outcome.
func TestProbeWrites_WaitForATakeoverInProgress(t *testing.T) {
	testProbeWriteWait(t, `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`)
}

// Discovery locks the incumbent but does not change its row when it records
// a conflict. The write must see a conflict committed while it waited.
func TestProbeWrites_WaitForMACConflict(t *testing.T) {
	testProbeWriteWait(t, recordProbeConflict)
}

func testProbeWriteWait(t *testing.T, change string) {
	t.Helper()
	database := connectTestDB(t)
	database.SetMaxOpenConns(3) // the takeover, the write and the check for the lock
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for name, w := range probeWrites {
		for outcome, commit := range map[string]bool{"committed": true, "rolled back": false} {
			t.Run(name+"/"+outcome, func(t *testing.T) {
				id, ip := probeHost(t, database, name)
				takeover, err := database.BeginTx(ctx)
				require.NoError(t, err)
				defer func() { _ = takeover.Rollback() }()
				var pid int
				require.NoError(t, takeover.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
				_, err = takeover.ExecContext(ctx, `SELECT id FROM hosts WHERE id = $1 FOR UPDATE`, id)
				require.NoError(t, err)
				_, err = takeover.ExecContext(ctx, change, id)
				require.NoError(t, err)

				type result struct {
					held bool
					err  error
				}
				done := make(chan result, 1)
				go func() {
					held, err := w.write(ctx, database, id, ip)
					done <- result{held, err}
				}()
				require.Eventually(t, func() bool {
					var waiting bool
					err := database.QueryRowContext(ctx, `
						SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`,
						pid).Scan(&waiting)
					return err == nil && waiting
				}, 10*time.Second, 5*time.Millisecond, "the write must wait for the takeover")

				if commit {
					require.NoError(t, takeover.Commit())
				} else {
					require.NoError(t, takeover.Rollback())
				}
				got := <-done
				require.NoError(t, got.err)
				assert.Equal(t, !commit, got.held)
				assert.Equal(t, !commit, w.isStored(t, database, id))
			})
		}
	}
}

// requireHeld fails the test unless a conditional write of a probed answer found
// the host at its address: requireHeld(t)(repo.UpsertSNMPData(...)).
func requireHeld(t *testing.T) func(held bool, err error) {
	t.Helper()
	return func(held bool, err error) {
		t.Helper()
		require.NoError(t, err)
		require.True(t, held, "the host must hold the address")
	}
}

// A refusal must also leave earlier answers intact, even for an empty DNS
// result and a grab that would normally delete the old certificate.
func TestProbeWrites_ConflictPreservesDNSAndTLS(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	id, ip := tlsDataHost(t, database)
	dns, banners := NewDNSRepository(database), NewBannerRepository(database)
	addr := IPAddr{IP: net.ParseIP(ip)}
	requireHeld(t)(dns.UpsertDNSRecords(ctx, id, addr, []DNSRecord{{RecordType: "PTR", Value: "old.example.com"}}))
	storeTLSData(t, banners, id, ip, 443)
	_, err := database.ExecContext(ctx, recordProbeConflict, id)
	require.NoError(t, err)

	written, err := dns.UpsertDNSRecords(ctx, id, addr, nil)
	require.NoError(t, err)
	assert.False(t, written)
	records, err := dns.ListDNSRecords(ctx, id)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, "old.example.com", records[0].Value)

	outcome, err := banners.ReplaceTLSWithSSH(ctx, ip, time.Now().Add(time.Second), plainBanner(id, 443, "ssh"))
	require.NoError(t, err)
	assert.Equal(t, TLSHostMoved, outcome)
	certificate, https, err := banners.TLSDataStored(ctx, id, 443)
	require.NoError(t, err)
	assert.True(t, certificate && https)
}
