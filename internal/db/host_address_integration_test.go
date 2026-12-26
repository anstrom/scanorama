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

var probeWrites = map[string]probeWrite{
	"mDNS": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			return NewDeviceRepository(database).UpdateMDNSInfo(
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
			return NewBannerRepository(database).UpsertHTTPPortData(ctx, ip, b)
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
		`SELECT EXISTS (SELECT 1 FROM port_banners WHERE host_id = $1 AND http_title IS NOT NULL)`,
	},
	"extended probe mark": {
		func(ctx context.Context, database *DB, id uuid.UUID, ip string) (bool, error) {
			return NewBannerRepository(database).MarkExtendedProbeDone(ctx, id, ip, 9000)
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
			_, err := database.ExecContext(ctx, `
				INSERT INTO certificates (id, host_id, port, subject_cn)
				SELECT gen_random_uuid(), id, 443, $2 FROM hosts WHERE id = $1`, id, cn)
			if err != nil {
				return false, err
			}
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
			"same address": {`UPDATE hosts SET notes = 'edited' WHERE id = $1`, true},
			"moved":        {`UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1`, false},
			"vacated":      {`UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, false},
			"deleted":      {`DELETE FROM hosts WHERE id = $1`, false},
		} {
			t.Run(name+"/"+change, func(t *testing.T) {
				id, ip := tlsDataHost(t, database)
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
	database := connectTestDB(t)
	database.SetMaxOpenConns(3) // the takeover, the write and the check for the lock
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for name, w := range probeWrites {
		for outcome, commit := range map[string]bool{"committed": true, "rolled back": false} {
			t.Run(name+"/"+outcome, func(t *testing.T) {
				id, ip := tlsDataHost(t, database)
				takeover, err := database.BeginTx(ctx)
				require.NoError(t, err)
				defer func() { _ = takeover.Rollback() }()
				var pid int
				require.NoError(t, takeover.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
				_, err = takeover.ExecContext(ctx, `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, id)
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
