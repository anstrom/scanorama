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

func TestHostDHCPIdentity_MACConflictAndMerge(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)

	const (
		ipA  = "192.0.2.230"
		ipB  = "192.0.2.231"
		macA = "00:11:22:33:44:aa"
		macB = "00:11:22:33:44:bb"
	)

	// Create host A at ipA with macA.
	hostA := &Host{
		ID:        uuid.New(),
		IPAddress: IPAddr{IP: net.ParseIP(ipA)},
		Status:    HostStatusUp,
	}
	require.NoError(t, repo.CreateOrUpdate(ctx, hostA))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", hostA.ID) })

	_, err := database.ExecContext(ctx,
		`UPDATE hosts SET mac_address = $2::macaddr, vendor = 'Acme', mdns_name = 'nas.local',
		                  tags = ARRAY['storage'], notes = 'primary nas' WHERE id = $1`,
		hostA.ID, macA)
	require.NoError(t, err)
	require.NoError(t, upsertHostIPHistory(ctx, database, hostA.ID, ipA, true))
	require.NoError(t, upsertHostKnownMAC(ctx, database, hostA.ID, macA))

	// Record a MAC conflict at ipA for unknown macB.
	_, err = database.ExecContext(ctx,
		`INSERT INTO host_mac_conflicts (host_id, reported_mac, vendor) VALUES ($1, $2::macaddr, 'Beta')`,
		hostA.ID, macB)
	require.NoError(t, err)

	conflicts, err := repo.GetHostMACConflicts(ctx, hostA.ID)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	assert.Equal(t, macB, conflicts[0].ReportedMAC)

	// Resolve as new_host: vacates hostA and creates a fresh host at ipA with macB.
	res, err := repo.ResolveHostMACConflict(ctx, hostA.ID, macB, MACConflictActionNewHost)
	require.NoError(t, err)
	require.NotNil(t, res.NewHostID)
	newHostID := *res.NewHostID
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", newHostID) })

	updatedA, err := repo.GetHost(ctx, hostA.ID)
	require.NoError(t, err)
	assert.True(t, updatedA.IPVacated)
	assert.Equal(t, HostStatusGone, updatedA.Status)

	createdNew, err := repo.GetHost(ctx, newHostID)
	require.NoError(t, err)
	assert.False(t, createdNew.IPVacated)
	assert.Equal(t, ipA, createdNew.IPAddress.String())
	require.NotNil(t, createdNew.MACAddress)
	assert.Equal(t, macB, createdNew.MACAddress.String())

	// Create duplicate hostB at ipB sharing mDNS name "nas.local".
	hostB := &Host{
		ID:        uuid.New(),
		IPAddress: IPAddr{IP: net.ParseIP(ipB)},
		Status:    HostStatusUp,
	}
	require.NoError(t, repo.CreateOrUpdate(ctx, hostB))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", hostB.ID) })
	_, err = database.ExecContext(ctx,
		`UPDATE hosts SET mdns_name = 'nas.local', hostname = 'nas.home', hostname_source = 'ptr',
		                  ignore_scanning = TRUE, exclude_scheduled_scans = TRUE,
		                  os_family = 'linux', os_name = 'Linux', os_method = 'nmap',
		                  tags = ARRAY['backup'], notes = 'extra note' WHERE id = $1`,
		hostB.ID)
	require.NoError(t, err)
	require.NoError(t, upsertHostIPHistory(ctx, database, hostB.ID, ipB, true))

	// Attach a device suggestion to hostB to verify MergeHosts repoints it.
	var devID uuid.UUID
	require.NoError(t, database.QueryRowContext(ctx,
		`INSERT INTO devices (name) VALUES ('merge-test-device') RETURNING id`).Scan(&devID))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM devices WHERE id = $1", devID) })
	_, err = database.ExecContext(ctx,
		`INSERT INTO device_suggestions (host_id, device_id, confidence_score, confidence_reason)
		 VALUES ($1, $2, 75, 'test')`, hostB.ID, devID)
	require.NoError(t, err)

	// Duplicate detection finds hostB from hostA.
	dups, err := repo.GetHostDuplicates(ctx, hostA.ID)
	require.NoError(t, err)
	require.Len(t, dups, 1)
	assert.Equal(t, hostB.ID, dups[0].HostID)
	require.Len(t, dups[0].Signals, 1)
	assert.Equal(t, "name", dups[0].Signals[0].Kind)

	// Merge hostB (active at ipB) into hostA (vacated at ipA): hostA adopts ipB and both histories!
	merged, err := repo.MergeHosts(ctx, hostA.ID, hostB.ID)
	require.NoError(t, err)
	assert.Equal(t, hostA.ID, merged.TargetHostID)

	finalA, err := repo.GetHost(ctx, hostA.ID)
	require.NoError(t, err)
	assert.False(t, finalA.IPVacated)
	assert.Equal(t, ipB, finalA.IPAddress.String())
	assert.Equal(t, HostStatusUp, finalA.Status)
	assert.True(t, finalA.IgnoreScanning)
	assert.True(t, finalA.ExcludeScheduledScans)
	require.NotNil(t, finalA.HostnameSource)
	assert.Equal(t, "ptr", *finalA.HostnameSource)
	require.NotNil(t, finalA.OSMethod)
	assert.Equal(t, "nmap", *finalA.OSMethod)
	assert.ElementsMatch(t, []string{"storage", "backup"}, []string(finalA.Tags))

	var sugCount int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM device_suggestions WHERE host_id = $1 AND device_id = $2`,
		hostA.ID, devID).Scan(&sugCount))
	assert.Equal(t, 1, sugCount)

	ipHist, err := repo.GetHostIPHistory(ctx, hostA.ID)
	require.NoError(t, err)
	require.Len(t, ipHist, 2)
	assert.Equal(t, ipB, ipHist[0].IPAddress)
	assert.True(t, ipHist[0].IsCurrent)
	assert.Equal(t, ipA, ipHist[1].IPAddress)
	assert.False(t, ipHist[1].IsCurrent)

	// Source hostB was cleanly deleted.
	_, err = repo.GetHost(ctx, hostB.ID)
	assert.Error(t, err)

	// Dismiss duplicate pair works and hides suggestions.
	_, err = database.ExecContext(ctx,
		`UPDATE hosts SET mdns_name = 'nas.local', last_seen = $2 WHERE id = $1`,
		newHostID, time.Now().UTC())
	require.NoError(t, err)
	dups, err = repo.GetHostDuplicates(ctx, hostA.ID)
	require.NoError(t, err)
	require.Len(t, dups, 1)

	require.NoError(t, repo.DismissHostDuplicate(ctx, hostA.ID, newHostID))
	dups, err = repo.GetHostDuplicates(ctx, hostA.ID)
	require.NoError(t, err)
	assert.Empty(t, dups)
}
