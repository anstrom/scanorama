//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDeleteHost_DNSRematchLockOrder(t *testing.T) {
	t.Run("rematch", func(t *testing.T) { checkDNSDeleteLockOrder(t, false) })
	t.Run("replace", func(t *testing.T) { checkDNSDeleteLockOrder(t, true) })
}

func checkDNSDeleteLockOrder(t *testing.T, replace bool) {
	t.Helper()
	f, ctx := newMergeRace(t)
	network, host, zone := uuid.New(), uuid.New(), uuid.New()
	f.exec(`INSERT INTO networks (id, name, cidr) VALUES ($1, 'lock test', $2)`, network, mergeSubnet)
	f.exec(`INSERT INTO hosts (id, ip_address, status) VALUES ($1, '192.0.2.10', 'up')`, host)
	f.exec(`INSERT INTO dns_zones (id, name, zone_name, provider)
		VALUES ($1, 'lock test', 'example.test', 'axfr')`, zone)
	f.exec(`INSERT INTO dns_zone_records (zone_id, fqdn, record_type, value, resolved_ip, host_id)
		VALUES ($1, 'host.example.test', 'A', '192.0.2.10', '192.0.2.10', $2)`, zone, host)

	checkDeleteLockOrder(t, f, ctx, `SELECT FROM hosts WHERE id = $1 FOR UPDATE`,
		`DELETE FROM hosts WHERE id = $1`, host, func() error {
			if replace {
				_, err := NewDNSZoneRepository(f.db).ReplaceZoneRecords(ctx, zone, 1, nil, []DNSZoneRecordInput{
					{FQDN: "host.example.test", RecordType: "A", Value: "192.0.2.10", ResolvedIP: "192.0.2.10"},
				})
				return err
			}
			_, err := NewDNSZoneRepository(f.db).Update(ctx, zone, setTo(DNSZoneInput{
				Name: "lock test", ZoneName: "example.test", Provider: DNSZoneProviderAXFR,
				NetworkID: &network, SyncIntervalMinutes: 60,
			}))
			return err
		})
}

func TestDNSZoneMatchedCount_IncludesHostInsertedAfterOwnerLock(t *testing.T) {
	f, ctx := newMergeRace(t)
	zone := uuid.New()
	f.exec(`INSERT INTO dns_zones (id, name, zone_name, provider)
		VALUES ($1, 'lock test', 'example.test', 'axfr')`, zone)
	tx, pid := startLockTestTx(t, f, ctx)
	_, err := tx.ExecContext(ctx, `SELECT FROM dns_zones WHERE id = $1 FOR UPDATE`, zone)
	require.NoError(t, err)

	type result struct {
		stats *DNSZoneSyncStats
		err   error
	}
	done := make(chan result, 1)
	go func() {
		stats, err := NewDNSZoneRepository(f.db).ReplaceZoneRecords(ctx, zone, 1, nil, []DNSZoneRecordInput{
			{FQDN: "host.example.test", RecordType: "A", Value: "192.0.2.10", ResolvedIP: "192.0.2.10"},
		})
		done <- result{stats, err}
	}()
	f.waiting(ctx, t, pid)
	_, err = tx.ExecContext(ctx, `INSERT INTO hosts (ip_address, status) VALUES ('192.0.2.10', 'up')`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	got := <-done
	require.NoError(t, got.err)
	require.EqualValues(t, 1, got.stats.MatchedHosts)
}
