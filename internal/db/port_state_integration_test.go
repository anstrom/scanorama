//go:build integration

package db

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Ports chosen so that no other test or seed data uses them.
const (
	portClosedLater = 61001 // open in an older scan, closed in the latest one
	portStillOpen   = 61002 // open in every scan
)

// seedPortHistory adds a host whose port portClosedLater was open in three
// scans and closed in the latest one, and whose port portStillOpen stays
// open. Returns the host's id and IP.
func seedPortHistory(t *testing.T, database *DB, ip string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`INSERT INTO hosts (ip_address, status, os_family, last_seen)
		VALUES ($1::inet, 'up', 'linux', now()) RETURNING id`, ip).Scan(&id))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", id) })

	_, err := NewHostRepository(database).SetManualOS(ctx, id, &ManualOS{Family: "Linux"})
	require.NoError(t, err)

	scans := NewScanRepository(database)
	states := []string{"open", "open", "open", "closed"}
	for i, state := range states {
		job, err := scans.CreateScan(ctx, CreateScanInput{
			Name: "test-port-state-history", Targets: []string{ip}, ScanType: "connect",
			Ports: strconv.Itoa(portClosedLater) + "," + strconv.Itoa(portStillOpen),
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = scans.DeleteScan(ctx, job.ID) })
		_, err = database.ExecContext(ctx,
			"UPDATE scan_jobs SET started_at=now(), status='completed' WHERE id=$1", job.ID)
		require.NoError(t, err)
		at := time.Now().UTC().Add(time.Duration(i-len(states)) * time.Hour)
		_, err = database.ExecContext(ctx, `
			INSERT INTO port_scans (job_id, host_id, port, protocol, state, scanned_at)
			VALUES ($1, $2, $3, 'tcp', $4, $6), ($1, $2, $5, 'tcp', 'open', $6)`,
			job.ID, id, portClosedLater, state, portStillOpen, at)
		require.NoError(t, err)
	}
	return id
}

func openPortFilter(port int) *FilterExpr {
	return &FilterExpr{Field: filterFieldOpenPort, Cmp: filterCmpIs, Value: strconv.Itoa(port)}
}

// A port whose latest state is closed is not open anywhere: not in the host
// filter, the port counts, the knowledge score or the smart-scan checks.
func TestPortStateUsesLatestObservation(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	const ip = "203.0.113.171"
	id := seedPortHistory(t, database, ip)
	hosts := NewHostRepository(database)

	t.Run("open_port filter", func(t *testing.T) {
		for port, want := range map[int]int{portClosedLater: 0, portStillOpen: 1} {
			_, total, err := hosts.ListHosts(ctx, &HostFilters{Search: ip, Expr: openPortFilter(port)}, 0, 10)
			require.NoError(t, err)
			assert.Equal(t, int64(want), total, "open_port is %d", port)

			not := &FilterExpr{Field: filterFieldOpenPort, Cmp: filterCmpIsNot, Value: strconv.Itoa(port)}
			_, total, err = hosts.ListHosts(ctx, &HostFilters{Search: ip, Expr: not}, 0, 10)
			require.NoError(t, err)
			assert.Equal(t, int64(1-want), total, "open_port is_not %d", port)
		}
	})

	t.Run("port host counts", func(t *testing.T) {
		counts, err := NewPortRepository(database).ListPortHostCounts(ctx)
		require.NoError(t, err)
		got := map[int]int{}
		for _, c := range counts {
			if c.Port == portClosedLater || c.Port == portStillOpen {
				assert.Equal(t, "tcp", c.Protocol)
				got[c.Port] = c.Count
			}
		}
		assert.Equal(t, map[int]int{portStillOpen: 1}, got)
	})

	t.Run("fleet top ports", func(t *testing.T) {
		ports, err := NewPortRepository(database).FleetTopOpenPorts(ctx, 1000)
		require.NoError(t, err)
		assert.NotContains(t, ports, portClosedLater)
		assert.Contains(t, ports, portStillOpen)
	})

	t.Run("knowledge score and smart scan", func(t *testing.T) {
		smart := NewSmartScanRepository(database)
		_, err := database.ExecContext(ctx, `UPDATE hosts SET os_source='manual' WHERE id=$1`, id)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, `UPDATE port_scans s SET origin=ROW(h.ip_address,h.mac_address,s.scanned_at,
			address_period(h.ip_address))::evidence_origin, state=s.state
			FROM hosts h WHERE s.host_id=h.id AND h.id=$1`, id)
		require.NoError(t, err)
		has, err := smart.Knowledge(ctx, []uuid.UUID{id})
		require.NoError(t, err)
		assert.True(t, has[id].HasOpenPorts)

		// The latest scan finds the other port closed too: no port is open now.
		_, err = database.ExecContext(ctx, `
			UPDATE port_scans SET state = 'closed' WHERE id = (
				SELECT id FROM port_scans WHERE host_id = $1 AND port = $2
				ORDER BY scanned_at DESC LIMIT 1)`, id, portStillOpen)
		require.NoError(t, err)

		has, err = smart.Knowledge(ctx, []uuid.UUID{id})
		require.NoError(t, err)
		assert.False(t, has[id].HasOpenPorts)

		counts, err := smart.SuggestionCounts(ctx, ip)
		require.NoError(t, err)
		assert.Zero(t, counts.NoPorts, "the unnamed host needs identity enrichment first")
		assert.Equal(t, 0, counts.NoServices)

		// OS family known (20) and seen this week (20); no open port.
		require.NoError(t, hosts.RecalculateKnowledgeScore(ctx, id))
		host, err := hosts.GetHost(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, 40, host.KnowledgeScore)

		_, err = database.ExecContext(ctx, "UPDATE hosts SET custom_name='Fixture' WHERE id=$1", id)
		require.NoError(t, err)
		counts, err = smart.SuggestionCounts(ctx, ip)
		require.NoError(t, err)
		assert.Equal(t, 1, counts.NoPorts)
	})
}

// Each Top Open Ports count on the dashboard equals the number of hosts the
// open_port filter lists for that port, so the drill-down shows the same set.
func TestTopOpenPortsMatchOpenPortFilter(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	seedPortHistory(t, database, "203.0.113.172")
	seedPortHistory(t, database, "203.0.113.173")

	top, err := NewStatsRepository(database).TopOpenPorts(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, top)
	hosts := NewHostRepository(database)
	for _, p := range top {
		assert.NotEqual(t, portClosedLater, p.Port)
		_, total, err := hosts.ListHosts(ctx, &HostFilters{Expr: openPortFilter(p.Port)}, 0, 1)
		require.NoError(t, err)
		assert.Equal(t, int64(p.Count), total, "port %d", p.Port)
	}
}
