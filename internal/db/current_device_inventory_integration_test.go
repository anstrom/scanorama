//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// Devices list and show only current hosts. A retired host keeps its link
// as history, and device writes cannot reach it.
func TestCurrentDeviceInventory(t *testing.T) {
	database := newCurrentDeviceDB(t)
	ctx := t.Context()
	repo := NewDeviceRepository(database)
	retired := seedRetiredHost(ctx, t, database) // linked to "Old printer"
	var oldPrinter uuid.UUID
	require.NoError(t, database.GetContext(ctx, &oldPrinter, "SELECT device_id FROM hosts WHERE id=$1", retired))
	laptop, err := repo.CreateDevice(ctx, CreateDeviceInput{Name: "Laptop"})
	require.NoError(t, err)
	linked := uuid.NullUUID{UUID: laptop.ID, Valid: true}
	current := insertDeviceHost(ctx, t, database, "192.0.2.10", linked, false)
	insertDeviceHost(ctx, t, database, "192.0.2.11", linked, true)
	loose := insertDeviceHost(ctx, t, database, "192.0.2.12", uuid.NullUUID{}, true)

	_, err = database.ExecContext(ctx, "UPDATE hosts SET mac_address='00:11:22:33:44:55',vendor='Example' WHERE id=$1", current)
	require.NoError(t, err)
	devices, err := repo.ListDevices(ctx)
	require.NoError(t, err)
	counts := make(map[uuid.UUID]int, len(devices))
	for _, d := range devices {
		counts[d.ID] = d.HostCount
		if d.ID == laptop.ID {
			assert.Equal(t, []DeviceAddress{{Address: "192.0.2.10", MAC: "00:11:22:33:44:55", Vendor: "Example"}}, d.Addresses)
		} else {
			assert.Equal(t, []DeviceAddress{}, d.Addresses)
		}
	}
	assert.Equal(t, map[uuid.UUID]int{oldPrinter: 0, laptop.ID: 1}, counts)

	detail, err := repo.GetDeviceDetail(ctx, laptop.ID)
	require.NoError(t, err)
	require.Len(t, detail.Hosts, 1)
	assert.Equal(t, current, detail.Hosts[0].ID)
	detail, err = repo.GetDeviceDetail(ctx, oldPrinter)
	require.NoError(t, err)
	assert.Equal(t, []AttachedHostSummary{}, detail.Hosts)

	for _, host := range []uuid.UUID{retired, loose} {
		before := hostHistorySnapshot(ctx, t, database, host)
		for _, device := range []uuid.UUID{oldPrinter, laptop.ID} {
			err := repo.AttachHost(ctx, device, host)
			assert.True(t, errors.IsNotFound(err), "AttachHost(%s) returned %v", device, err)
			err = repo.DetachHost(ctx, device, host)
			assert.True(t, errors.IsNotFound(err), "DetachHost(%s) returned %v", device, err)
		}
		require.NoError(t, repo.UpdateMDNSName(ctx, host, "retired.local"))
		assert.Equal(t, before, hostHistorySnapshot(ctx, t, database, host))
	}

	require.NoError(t, repo.UpdateMDNSName(ctx, current, "laptop.local"))
	var mdns string
	require.NoError(t, database.GetContext(ctx, &mdns, "SELECT mdns_name FROM hosts WHERE id=$1", current))
	assert.Equal(t, "laptop.local", mdns)
}

// Retirement ends review: pending suggestions disappear and cannot be
// decided or refreshed, while earlier decisions stay readable and replayable.
func TestRetiredHostSuggestions(t *testing.T) {
	database := newCurrentDeviceDB(t)
	ctx := t.Context()
	repo := NewDeviceRepository(database)
	actor := DecisionActor{Kind: "config_key"}
	newDevice := func(name string) uuid.UUID {
		device, err := repo.CreateDevice(ctx, CreateDeviceInput{Name: name})
		require.NoError(t, err)
		return device.ID
	}
	printer, laptop, phone := newDevice("Printer"), newDevice("Laptop"), newDevice("Phone")
	open := insertDeviceHost(ctx, t, database, "192.0.2.20", uuid.NullUUID{}, false)
	merged := insertDeviceHost(ctx, t, database, "192.0.2.21", uuid.NullUUID{}, false)
	const reason = "Same name"
	require.NoError(t, repo.UpsertSuggestion(ctx, merged, printer, 70, reason))
	require.NoError(t, repo.UpsertSuggestion(ctx, open, laptop, 60, reason))
	require.NoError(t, repo.UpsertSuggestion(ctx, open, printer, 40, reason))
	hosts := []uuid.UUID{open, merged}
	suggestions, err := repo.GetSuggestionsForDiscovery(ctx, hosts)
	require.NoError(t, err)
	require.Len(t, suggestions, 3)
	accepted, pending, dismissed := suggestions[0], suggestions[1], suggestions[2]
	require.Equal(t, [2]uuid.UUID{merged, printer}, [2]uuid.UUID{accepted.HostID, accepted.DeviceID})
	require.Equal(t, [2]uuid.UUID{open, laptop}, [2]uuid.UUID{pending.HostID, pending.DeviceID})
	require.Equal(t, [2]uuid.UUID{open, printer}, [2]uuid.UUID{dismissed.HostID, dismissed.DeviceID})
	require.NoError(t, repo.AcceptSuggestion(ctx, accepted.ID, actor))
	require.NoError(t, repo.DismissSuggestion(ctx, dismissed.ID, actor))

	_, err = database.ExecContext(ctx, "UPDATE hosts SET retired_at=now() WHERE id IN ($1, $2)", open, merged)
	require.NoError(t, err)
	hidden, err := repo.GetSuggestionsForDiscovery(ctx, hosts)
	require.NoError(t, err)
	assert.Equal(t, []DeviceSuggestion{}, hidden)

	before := deviceReviewSnapshot(ctx, t, database)
	err = repo.AcceptSuggestion(ctx, pending.ID, actor)
	assert.True(t, errors.IsNotFound(err), "AcceptSuggestion returned %v", err)
	err = repo.DismissSuggestion(ctx, pending.ID, actor)
	assert.True(t, errors.IsNotFound(err), "DismissSuggestion returned %v", err)
	err = repo.UpsertSuggestion(ctx, open, phone, 80, reason)
	assert.True(t, errors.IsNotFound(err), "UpsertSuggestion(new) returned %v", err)
	err = repo.UpsertSuggestion(ctx, open, laptop, 90, "Same name and MAC")
	assert.True(t, errors.IsNotFound(err), "UpsertSuggestion(existing) returned %v", err)
	// Exact replays acknowledge the original decisions without writing.
	require.NoError(t, repo.AcceptSuggestion(ctx, accepted.ID, actor))
	require.NoError(t, repo.DismissSuggestion(ctx, dismissed.ID, actor))
	assert.Equal(t, before, deviceReviewSnapshot(ctx, t, database))

	for host, want := range map[uuid.UUID]DeviceSuggestion{merged: accepted, open: dismissed} {
		decisions, total, err := repo.GetDeviceDecisions(ctx, host, 0, 5)
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		require.Len(t, decisions, 1)
		assert.Equal(t, want.ID, decisions[0].SuggestionID)
		assert.Equal(t, want.DeviceID, decisions[0].DeviceID)
	}
}

// newCurrentDeviceDB returns a migrated scratch database, so retired rows
// never meet other tests' fixtures.
func newCurrentDeviceDB(t *testing.T) *DB {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	database, cleanup, err := setupCleanMigrationDatabase(context.Background(), testDBConfig(), t)
	if err != nil {
		t.Skipf("cannot set up scratch database: %v", err)
	}
	t.Cleanup(cleanup)
	require.NoError(t, NewMigrator(database.DB).Up(t.Context()))
	return database
}

func insertDeviceHost(
	ctx context.Context, t *testing.T, database *DB, ip string, device uuid.NullUUID, retired bool,
) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, device_id, retired_at)
		VALUES ($1, $2, $3, CASE WHEN $4::boolean THEN now() - interval '1 day' END)`,
		id, ip, device, retired)
	require.NoError(t, err)
	return id
}

// deviceReviewSnapshot captures every host, suggestion and decision row,
// so any write a review call makes shows up as a difference.
func deviceReviewSnapshot(ctx context.Context, t *testing.T, database *DB) string {
	t.Helper()
	var snapshot string
	require.NoError(t, database.GetContext(ctx, &snapshot, `SELECT jsonb_build_object(
		'hosts', (SELECT jsonb_agg(h ORDER BY h.id) FROM hosts h),
		'suggestions', (SELECT jsonb_agg(s ORDER BY s.id) FROM device_suggestions s),
		'decisions', (SELECT jsonb_agg(d ORDER BY d.suggestion_id, d.decided_at)
			FROM device_suggestion_decisions d)
	)::text`))
	return snapshot
}

// A routed network can have a hundred addresses without identifying any devices.
func TestDeviceAssignmentInventory(t *testing.T) {
	database := newCurrentDeviceDB(t)
	ctx := t.Context()
	hosts := NewHostRepository(database)
	devices := NewDeviceRepository(database)
	_, err := database.ExecContext(ctx, `INSERT INTO hosts(ip_address)
		SELECT '192.0.2.0'::inet + n FROM generate_series(1,100) n`)
	require.NoError(t, err)
	insertDeviceHost(ctx, t, database, "192.0.2.101", uuid.NullUUID{}, true)
	expr, err := ParseFilterExpr([]byte(`{"op":"AND","conditions":[
		{"field":"device_assignment","cmp":"is","value":"unassigned"}]}`))
	require.NoError(t, err)
	filter := &HostFilters{Expr: expr}
	page, total, err := hosts.ListHosts(ctx, filter, 0, 1)
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.EqualValues(t, 100, total)
	list, err := devices.ListDevices(ctx)
	require.NoError(t, err)
	require.Empty(t, list)

	laptop, err := devices.CreateDevice(ctx, CreateDeviceInput{Name: "Laptop"})
	require.NoError(t, err)
	ids, err := hosts.ListHostIDs(ctx, filter, 0)
	require.NoError(t, err)
	require.Len(t, ids, 100)
	for _, id := range ids[:2] {
		require.NoError(t, devices.AttachHost(ctx, laptop.ID, id))
	}
	// A MAC alone doesn't assign an address. A device link doesn't require a MAC.
	_, err = database.ExecContext(ctx, "UPDATE hosts SET mac_address='02:00:00:11:22:33' WHERE id=$1", ids[2])
	require.NoError(t, err)
	list, err = devices.ListDevices(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, 2, list[0].HostCount)
	remaining, err := hosts.ListHostIDs(ctx, filter, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, ids[2:], remaining)
	_, total, err = hosts.ListHosts(ctx, filter, 0, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 98, total)
	expr.Conditions[0].Value = "assigned"
	linked, err := hosts.ListHostIDs(ctx, filter, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, ids[:2], linked)

	require.NoError(t, devices.DetachHost(ctx, laptop.ID, ids[0]))
	filter.Search = "192.0.2."
	page, total, err = hosts.ListHosts(ctx, filter, 0, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, page, 1)
	assert.Equal(t, ids[1], page[0].ID)
}
