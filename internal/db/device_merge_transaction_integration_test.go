//go:build integration

package db

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const (
	mergeTxSourceName = "Laptop"
	mergeTxTargetName = "Notebook"
	mergeTxReason     = "Same laptop on Ethernet and Wi-Fi"

	mergeTxIPWired    = "198.51.100.40"
	mergeTxIPWireless = "198.51.100.41"
	mergeTxIPRetired  = "198.51.100.42"
	mergeTxIPTarget   = "198.51.100.43"
	mergeTxIPOther    = "198.51.100.44"

	mergeTxMACWired    = "02:00:00:00:40:01"
	mergeTxMACOld      = "02:00:00:00:40:02"
	mergeTxMACTarget   = "02:00:00:00:40:03"
	mergeTxMACFollowUp = "02:00:00:00:40:04"

	mergeTxSourceNotes = "Asset tag 1042"
)

// mergeTxFixture seeds a source device with two current addresses, a retired
// address, known MACs and names, notes, tags and a manual type and OS, and a
// target device with its own address, MAC, name, tags and manual OS but no
// notes or manual type. An unrelated device takes no part in the merge.
type mergeTxFixture struct {
	ctx      context.Context
	database *DB
	repo     *DeviceRepository

	source, target, other uuid.UUID
	wired, wireless       uuid.UUID // current source hosts
	retired               uuid.UUID // source host retired before the merge
	targetHost, otherHost uuid.UUID
}

func newMergeTxFixture(t *testing.T) *mergeTxFixture {
	t.Helper()
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	f := &mergeTxFixture{ctx: ctx, database: database, repo: NewDeviceRepository(database)}

	f.source = inventoryExec(t, database, `INSERT INTO devices
		(name, notes, tags, manual_device_type, manual_device_type_reason,
		 manual_os_family, manual_os_name, manual_os_version, manual_os_reason)
		VALUES ($1, $2, '{shared,travel}', 'laptop', 'Asset register',
		        'Linux', 'Ubuntu', '24.04', 'Asset register')
		RETURNING id`, mergeTxSourceName, mergeTxSourceNotes)
	f.target = inventoryExec(t, database, `INSERT INTO devices
		(name, tags, manual_os_family, manual_os_name, manual_os_version, manual_os_reason)
		VALUES ($1, '{office,shared}', 'Linux', 'Ubuntu', '24.04', 'Reinstalled')
		RETURNING id`, mergeTxTargetName)
	f.other = inventoryExec(t, database, `INSERT INTO devices (name) VALUES ('Printer') RETURNING id`)

	f.wired = f.host(t, mergeTxIPWired, f.source, mergeTxMACWired)
	f.wireless = f.host(t, mergeTxIPWireless, f.source, "")
	f.retired = f.host(t, mergeTxIPRetired, f.source, "")
	f.exec(t, "UPDATE hosts SET retired_at = now() WHERE id = $1", f.retired)
	f.targetHost = f.host(t, mergeTxIPTarget, f.target, mergeTxMACTarget)
	f.otherHost = f.host(t, mergeTxIPOther, f.other, "")

	for _, mac := range []string{mergeTxMACWired, mergeTxMACOld} {
		f.exec(t, "INSERT INTO device_known_macs (device_id, mac_address) VALUES ($1, $2)", f.source, mac)
	}
	f.exec(t, "INSERT INTO device_known_macs (device_id, mac_address) VALUES ($1, $2)", f.target, mergeTxMACTarget)
	f.exec(t, `INSERT INTO device_known_names (device_id, name, source) VALUES
		($1, 'laptop.local', 'mdns'), ($1, 'LAPTOP-1042', 'netbios'), ($2, 'notebook.lan', 'dns')`,
		f.source, f.target)
	return f
}

func (f *mergeTxFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := f.database.ExecContext(f.ctx, query, args...)
	require.NoError(t, err)
}

func (f *mergeTxFixture) host(t *testing.T, ip string, device uuid.UUID, mac string) uuid.UUID {
	t.Helper()
	var macArg any
	if mac != "" {
		macArg = mac
	}
	return inventoryExec(t, f.database, `INSERT INTO hosts (ip_address, status, device_id, mac_address)
		VALUES ($1, 'up', $2, $3::macaddr) RETURNING id`, ip, device, macArg)
}

func (f *mergeTxFixture) preview(t *testing.T, source, target uuid.UUID) string {
	t.Helper()
	p, err := f.repo.PreviewDeviceMerge(f.ctx, source, target)
	require.NoError(t, err)
	require.NotNil(t, p)
	require.NotEmpty(t, p.EvidenceVersion)
	return p.EvidenceVersion
}

func (f *mergeTxFixture) request(t *testing.T) DeviceMergeRequest {
	t.Helper()
	return DeviceMergeRequest{EvidenceVersion: f.preview(t, f.source, f.target), Reason: mergeTxReason}
}

// snapshot captures every row a merge may write, so a rejected or rolled back
// merge can be shown to leave the inventory exactly as it was.
func (f *mergeTxFixture) snapshot(t *testing.T) string {
	t.Helper()
	var value string
	require.NoError(t, f.database.GetContext(f.ctx, &value, `SELECT jsonb_build_array(
		(SELECT jsonb_agg(d ORDER BY id) FROM devices d),
		(SELECT jsonb_agg(h ORDER BY id) FROM hosts h),
		(SELECT jsonb_agg(a ORDER BY id) FROM device_address_assignments a),
		(SELECT jsonb_agg(m ORDER BY mac_address) FROM device_known_macs m),
		(SELECT jsonb_agg(n ORDER BY name, source) FROM device_known_names n),
		(SELECT jsonb_agg(s ORDER BY id) FROM device_suggestions s),
  (SELECT jsonb_agg(c ORDER BY id) FROM device_corrections c),
		(SELECT jsonb_agg(c ORDER BY correction_id, host_id) FROM device_correction_hosts c),
		(SELECT jsonb_agg(m ORDER BY source_device_id) FROM device_merges m))::text`))
	return value
}

func (f *mergeTxFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, f.database.GetContext(f.ctx, &n, query, args...))
	return n
}

// openAssignment returns the open assignment of a host and the device it names.
func (f *mergeTxFixture) openAssignment(t *testing.T, host uuid.UUID) (id, device uuid.UUID) {
	t.Helper()
	row := f.database.QueryRowContext(f.ctx, `SELECT id, device_id FROM device_address_assignments
		WHERE host_id = $1 AND ended_at IS NULL`, host)
	require.NoError(t, row.Scan(&id, &device))
	return id, device
}

func configActor() DecisionActor { return DecisionActor{Kind: "config_key"} }

func requireConflict(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err), "want a conflict, got %v", err)
}

// TestMergeDevicesMovesCurrentInventory merges a duplicate laptop record into
// the notebook record an operator reviewed. Every current address and known
// identifier moves; history, the retired address and the source row stay.
func TestMergeDevicesMovesCurrentInventory(t *testing.T) {
	f := newMergeTxFixture(t)
	change := f.request(t)
	assert.Equal(t, change.EvidenceVersion, f.preview(t, f.source, f.target),
		"an unchanged inventory previews the same evidence")

	endedWired, _ := f.openAssignment(t, f.wired)
	endedWireless, _ := f.openAssignment(t, f.wireless)
	actor := DecisionActor{Kind: "api_key", APIKeyID: uuid.NewString(), Name: "ops"}
	require.NoError(t, f.repo.MergeDevices(f.ctx, f.source, f.target, change, actor))

	t.Run("current addresses move to the target", func(t *testing.T) {
		started := map[uuid.UUID]uuid.UUID{}
		for _, host := range []uuid.UUID{f.wired, f.wireless} {
			id, device := f.openAssignment(t, host)
			assert.Equal(t, f.target, device)
			started[host] = id
		}
		assert.Zero(t, f.count(t, `SELECT count(*) FROM hosts WHERE device_id = $1 AND retired_at IS NULL`,
			f.source), "the source keeps no current address")
		for _, ended := range []uuid.UUID{endedWired, endedWireless} {
			var device uuid.UUID
			var reason string
			row := f.database.QueryRowContext(f.ctx, `SELECT device_id, end_reason
				FROM device_address_assignments WHERE id = $1 AND ended_at IS NOT NULL`, ended)
			require.NoError(t, row.Scan(&device, &reason))
			assert.Equal(t, f.source, device, "a past assignment keeps the device recorded then")
			assert.Equal(t, "reassigned", reason)
		}

		rows, err := f.database.QueryContext(f.ctx, `SELECT host_id, host(ip_address),
			ended_assignment_id, started_assignment_id FROM device_correction_hosts`)
		require.NoError(t, err)
		defer func() { require.NoError(t, rows.Close()) }()
		type pair struct {
			ip             string
			ended, started uuid.UUID
		}
		got := map[uuid.UUID]pair{}
		for rows.Next() {
			var host uuid.UUID
			var p pair
			require.NoError(t, rows.Scan(&host, &p.ip, &p.ended, &p.started))
			got[host] = p
		}
		require.NoError(t, rows.Err())
		assert.Equal(t, map[uuid.UUID]pair{
			f.wired:    {mergeTxIPWired, endedWired, started[f.wired]},
			f.wireless: {mergeTxIPWireless, endedWireless, started[f.wireless]},
		}, got, "one audited pair per moved address, none for the retired one")
	})

	t.Run("retired address and history stay with the source", func(t *testing.T) {
		var device uuid.UUID
		var retired bool
		row := f.database.QueryRowContext(f.ctx,
			`SELECT device_id, retired_at IS NOT NULL FROM hosts WHERE id = $1`, f.retired)
		require.NoError(t, row.Scan(&device, &retired))
		assert.Equal(t, f.source, device)
		assert.True(t, retired)
		assert.Zero(t, f.count(t, `SELECT count(*) FROM device_address_assignments
			WHERE host_id = $1 AND (device_id <> $2 OR ended_at IS NULL)`, f.retired, f.source))
		assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM device_address_assignments
			WHERE host_id = $1 AND end_reason = 'retired'`, f.retired))

		detail, err := f.repo.GetDeviceDetail(f.ctx, f.source)
		require.NoError(t, err, "the absorbed device stays readable")
		require.NotNil(t, detail.MergedIntoDeviceID)
		assert.Equal(t, f.target, *detail.MergedIntoDeviceID)
		assert.Equal(t, mergeTxSourceName, detail.Name)
	})

	t.Run("known MACs and names move to the target", func(t *testing.T) {
		var macs []string
		require.NoError(t, f.database.SelectContext(f.ctx, &macs,
			`SELECT mac_address::text FROM device_known_macs WHERE device_id = $1`, f.target))
		assert.ElementsMatch(t, []string{mergeTxMACWired, mergeTxMACOld, mergeTxMACTarget}, macs)
		var names []string
		require.NoError(t, f.database.SelectContext(f.ctx, &names,
			`SELECT name || '/' || source FROM device_known_names WHERE device_id = $1`, f.target))
		assert.ElementsMatch(t, []string{"laptop.local/mdns", "LAPTOP-1042/netbios", "notebook.lan/dns"}, names)
		assert.Zero(t, f.count(t, `SELECT (SELECT count(*) FROM device_known_macs WHERE device_id = $1)
			+ (SELECT count(*) FROM device_known_names WHERE device_id = $1)`, f.source))
	})

	t.Run("target keeps its values and fills only empty ones", func(t *testing.T) {
		detail, err := f.repo.GetDeviceDetail(f.ctx, f.target)
		require.NoError(t, err)
		assert.Nil(t, detail.MergedIntoDeviceID)
		assert.True(t, detail.HoldsMergedHistory)
		assert.Equal(t, mergeTxTargetName, detail.Name, "the reviewed target name wins")
		require.NotNil(t, detail.Notes)
		assert.Equal(t, mergeTxSourceNotes, *detail.Notes, "empty notes take the source notes")
		assert.ElementsMatch(t, []string{"office", "shared", "travel"}, detail.Tags)
		// The manual type group was empty, so the source type and its reason fill it.
		require.NotNil(t, detail.ManualDeviceType)
		assert.Equal(t, "laptop", *detail.ManualDeviceType)
		require.NotNil(t, detail.ManualDeviceTypeReason)
		assert.Equal(t, "Asset register", *detail.ManualDeviceTypeReason)
		// The manual OS group was set, so none of the source OS fields mix into it.
		assert.Equal(t, []*string{strPtr("Linux"), strPtr("Ubuntu"), strPtr("24.04"), strPtr("Reinstalled")},
			[]*string{detail.ManualOSFamily, detail.ManualOSName, detail.ManualOSVersion, detail.ManualOSReason})

		var tags pq.StringArray
		require.NoError(t, f.database.GetContext(f.ctx, &tags, `SELECT tags FROM devices WHERE id = $1`, f.source))
		assert.ElementsMatch(t, []string{"shared", "travel"}, []string(tags), "the source row stays unchanged")
	})

	t.Run("audit records the merge once", func(t *testing.T) {
		var c struct {
			ID         uuid.UUID `db:"id"`
			Action     string    `db:"action"`
			Source     uuid.UUID `db:"source_device_id"`
			Target     uuid.UUID `db:"target_device_id"`
			SourceName string    `db:"source_name"`
			TargetName string    `db:"target_name"`
			Reason     string    `db:"reason"`
			Basis      string    `db:"basis_version"`
			ActorKind  string    `db:"actor_kind"`
			APIKeyID   string    `db:"api_key_id"`
		}
		require.NoError(t, f.database.GetContext(f.ctx, &c, `SELECT id, action, source_device_id,
			target_device_id, source_name, target_name, reason, basis_version, actor_kind, api_key_id::text
			FROM device_corrections`))
		assert.Equal(t, "merge", c.Action)
		assert.Equal(t, f.source, c.Source)
		assert.Equal(t, f.target, c.Target)
		assert.Equal(t, mergeTxSourceName, c.SourceName)
		assert.Equal(t, mergeTxTargetName, c.TargetName)
		assert.Equal(t, mergeTxReason, c.Reason)
		assert.Regexp(t, `^[0-9a-f]{64}$`, c.Basis)
		assert.Equal(t, "api_key", c.ActorKind)
		assert.Equal(t, actor.APIKeyID, c.APIKeyID)

		var merged struct {
			Target     uuid.UUID `db:"target_device_id"`
			Correction uuid.UUID `db:"correction_id"`
		}
		require.NoError(t, f.database.GetContext(f.ctx, &merged,
			`SELECT target_device_id, correction_id FROM device_merges WHERE source_device_id = $1`, f.source))
		assert.Equal(t, f.target, merged.Target)
		assert.Equal(t, c.ID, merged.Correction)
		assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM device_merges`))
	})

	t.Run("unrelated device is untouched", func(t *testing.T) {
		_, device := f.openAssignment(t, f.otherHost)
		assert.Equal(t, f.other, device)
		_, device = f.openAssignment(t, f.targetHost)
		assert.Equal(t, f.target, device)
	})
}

// A source with no current address still merges: its known identifiers and
// settings move, and the audit lists no address pairs.
func TestMergeDevicesWithoutCurrentAddresses(t *testing.T) {
	f := newMergeTxFixture(t)
	f.exec(t, "UPDATE hosts SET device_id = NULL WHERE id IN ($1, $2)", f.wired, f.wireless)
	// A detached address still claiming the MAC prevents a transfer.
	before := f.snapshot(t)
	requireConflict(t, f.repo.MergeDevices(f.ctx, f.source, f.target, f.request(t), configActor()))
	require.Equal(t, before, f.snapshot(t))
	f.exec(t, "UPDATE hosts SET retired_at=now() WHERE id=$1", f.wired)
	require.NoError(t, f.repo.MergeDevices(f.ctx, f.source, f.target, f.request(t), configActor()))
	assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM device_merges WHERE source_device_id = $1`, f.source))
	assert.Zero(t, f.count(t, `SELECT count(*) FROM device_correction_hosts`))
	assert.Equal(t, 3, f.count(t, `SELECT count(*) FROM device_known_macs WHERE device_id = $1`, f.target))
}

// An exact retry of a recorded merge succeeds without writing, whoever sends
// it and even after the target changed. A retry of the same review that asks
// for something else conflicts.
func TestMergeDevicesRetries(t *testing.T) {
	f := newMergeTxFixture(t)
	change := f.request(t)
	require.NoError(t, f.repo.MergeDevices(f.ctx, f.source, f.target, change, configActor()))
	f.exec(t, "UPDATE devices SET name = 'Renamed notebook' WHERE id = $1", f.target)
	after := f.snapshot(t)

	t.Run("exact retry replays", func(t *testing.T) {
		other := DecisionActor{Kind: "oidc", OIDCIssuer: "https://idp.example", OIDCSubject: "someone-else"}
		require.NoError(t, f.repo.MergeDevices(f.ctx, f.source, f.target, change, other))
		require.NoError(t, f.repo.MergeDevices(f.ctx, f.source, f.target, change, configActor()))
		assert.Equal(t, after, f.snapshot(t))
	})

	changed := []struct {
		name           string
		source, target uuid.UUID
		change         DeviceMergeRequest
	}{
		{"different reason", f.source, f.target,
			DeviceMergeRequest{EvidenceVersion: change.EvidenceVersion, Reason: "Replacement laptop"}},
		{"different target", f.source, f.other, change},
		{"reverse direction", f.target, f.source, change},
	}
	for _, tc := range changed {
		t.Run(tc.name, func(t *testing.T) {
			requireConflict(t, f.repo.MergeDevices(f.ctx, tc.source, tc.target, tc.change, configActor()))
			assert.Equal(t, after, f.snapshot(t))
		})
	}

	t.Run("preview of an absorbed device conflicts", func(t *testing.T) {
		_, err := f.repo.PreviewDeviceMerge(f.ctx, f.source, f.other)
		requireConflict(t, err)
		_, err = f.repo.PreviewDeviceMerge(f.ctx, f.other, f.source)
		requireConflict(t, err)
	})
}

// Any change to either device after the preview makes the reviewed evidence
// stale. The merge writes nothing, and a fresh preview can proceed.
func TestMergeDevicesStaleEvidence(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, f *mergeTxFixture)
	}{
		{"source gains an address", func(t *testing.T, f *mergeTxFixture) {
			f.host(t, "198.51.100.45", f.source, "")
		}},
		{"source address detached", func(t *testing.T, f *mergeTxFixture) {
			f.exec(t, "UPDATE hosts SET device_id = NULL WHERE id = $1", f.wireless)
		}},
		{"source learns a MAC", func(t *testing.T, f *mergeTxFixture) {
			f.exec(t, "INSERT INTO device_known_macs (device_id, mac_address) VALUES ($1, $2)",
				f.source, mergeTxMACFollowUp)
		}},
		{"source address MAC changes", func(t *testing.T, f *mergeTxFixture) {
			f.exec(t, "UPDATE hosts SET mac_address = $1 WHERE id = $2", mergeTxMACFollowUp, f.wireless)
		}},
		{"target gains an address", func(t *testing.T, f *mergeTxFixture) {
			f.host(t, "198.51.100.46", f.target, "")
		}},
		{"source MAC changed and restored", func(t *testing.T, f *mergeTxFixture) {
			f.exec(t, "UPDATE hosts SET mac_address=NULL WHERE id=$1", f.wired)
			f.exec(t, "UPDATE hosts SET mac_address=$1 WHERE id=$2", mergeTxMACWired, f.wired)
		}},
		{"target notes set", func(t *testing.T, f *mergeTxFixture) {
			f.exec(t, "UPDATE devices SET notes = $2 WHERE id = $1", f.target, mergeTxSourceNotes)
		}},
		{"target name changes", func(t *testing.T, f *mergeTxFixture) {
			f.exec(t, "UPDATE devices SET name = 'Work notebook' WHERE id = $1", f.target)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMergeTxFixture(t)
			reviewed := f.request(t)
			tc.change(t, f)
			assert.NotEqual(t, reviewed.EvidenceVersion, f.preview(t, f.source, f.target))

			before := f.snapshot(t)
			requireConflict(t, f.repo.MergeDevices(f.ctx, f.source, f.target, reviewed, configActor()))
			assert.Equal(t, before, f.snapshot(t))

			require.NoError(t, f.repo.MergeDevices(f.ctx, f.source, f.target, f.request(t), configActor()))
			assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM device_merges`))
		})
	}
}

func TestMergeDevicesConflictingSettings(t *testing.T) {
	f := newMergeTxFixture(t)
	f.exec(t, `UPDATE devices SET notes='Desk 4', manual_os_family='Windows',manual_os_name='Windows 11',
 manual_os_version='23H2',manual_device_type='router' WHERE id=$1`, f.target)
	before := f.snapshot(t)
	p, err := f.repo.PreviewDeviceMerge(f.ctx, f.source, f.target)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"notes", "manual_os", "manual_device_type"}, p.Conflicts)
	requireConflict(t, f.repo.MergeDevices(f.ctx, f.source, f.target, f.request(t), configActor()))
	require.Equal(t, before, f.snapshot(t))
}

func TestMergeDevicesRejectsInvalidRequests(t *testing.T) {
	f := newMergeTxFixture(t)
	valid := f.request(t)
	before := f.snapshot(t)
	cases := []struct {
		name           string
		source, target uuid.UUID
		change         DeviceMergeRequest
	}{
		{"missing reason", f.source, f.target, DeviceMergeRequest{EvidenceVersion: valid.EvidenceVersion}},
		{"blank reason", f.source, f.target,
			DeviceMergeRequest{EvidenceVersion: valid.EvidenceVersion, Reason: "   "}},
		{"missing evidence", f.source, f.target, DeviceMergeRequest{Reason: mergeTxReason}},
		{"same device", f.source, f.source, valid},
		{"missing source", uuid.Nil, f.target, valid},
		{"missing target", f.source, uuid.Nil, valid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := f.repo.MergeDevices(f.ctx, tc.source, tc.target, tc.change, configActor())
			require.Error(t, err)
			assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), "want validation, got %v", err)
			assert.Equal(t, before, f.snapshot(t))
		})
	}

	t.Run("unknown target", func(t *testing.T) {
		_, err := f.repo.PreviewDeviceMerge(f.ctx, f.source, uuid.New())
		assert.True(t, apierrors.IsNotFound(err), "want not found, got %v", err)
		err = f.repo.MergeDevices(f.ctx, f.source, uuid.New(), valid, configActor())
		require.Error(t, err)
		assert.Equal(t, before, f.snapshot(t))
	})
}

// A failure when the transaction commits leaves no partial merge behind: no
// moved address, MAC, setting or audit row. The same review then succeeds.
func TestMergeDevicesRollsBackAtCommit(t *testing.T) {
	f := newMergeTxFixture(t)
	change := f.request(t)
	f.exec(t, `CREATE FUNCTION merge_tx_fail_commit() RETURNS TRIGGER LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'merge commit refused by test'; END $$`)
	f.exec(t, `CREATE CONSTRAINT TRIGGER merge_tx_fail_commit AFTER INSERT ON device_merges
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION merge_tx_fail_commit()`)
	before := f.snapshot(t)

	require.Error(t, f.repo.MergeDevices(f.ctx, f.source, f.target, change, configActor()))
	assert.Equal(t, before, f.snapshot(t))
	assert.Equal(t, change.EvidenceVersion, f.preview(t, f.source, f.target),
		"a rolled back merge leaves the reviewed evidence current")

	f.exec(t, "DROP TRIGGER merge_tx_fail_commit ON device_merges")
	require.NoError(t, f.repo.MergeDevices(f.ctx, f.source, f.target, change, configActor()))
	assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM device_corrections`))
	assert.Equal(t, 2, f.count(t, `SELECT count(*) FROM device_correction_hosts`))
}

// mergeTxConcurrently sends one merge per request at once and returns each result.
func mergeTxConcurrently(f *mergeTxFixture, changes []DeviceMergeRequest) []error {
	results := make([]error, len(changes))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, change := range changes {
		wg.Go(func() {
			<-start
			results[i] = f.repo.MergeDevices(f.ctx, f.source, f.target, change, configActor())
		})
	}
	close(start)
	wg.Wait()
	return results
}

// Concurrent sends of one review record one merge. Each identical request
// succeeds; a concurrent request with a different reason conflicts unless it won.
func TestMergeDevicesParallelRetries(t *testing.T) {
	t.Run("identical", func(t *testing.T) {
		f := newMergeTxFixture(t)
		change := f.request(t)
		changes := make([]DeviceMergeRequest, concurrentStarts)
		for i := range changes {
			changes[i] = change
		}
		for i, err := range mergeTxConcurrently(f, changes) {
			assert.NoError(t, err, "request %d", i)
		}
		assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM device_corrections`))
		assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM device_merges`))
		assert.Equal(t, 2, f.count(t, `SELECT count(*) FROM device_correction_hosts`))
		assert.Equal(t, 3, f.count(t, `SELECT count(*) FROM device_known_macs WHERE device_id = $1`, f.target))
	})

	t.Run("changed intent", func(t *testing.T) {
		f := newMergeTxFixture(t)
		evidence := f.preview(t, f.source, f.target)
		changes := make([]DeviceMergeRequest, concurrentStarts)
		for i := range changes {
			reason := mergeTxReason + " #" + string(rune('A'+i))
			changes[i] = DeviceMergeRequest{EvidenceVersion: evidence, Reason: reason}
		}
		results := mergeTxConcurrently(f, changes)
		var winner string
		for i, err := range results {
			if err == nil {
				assert.Empty(t, winner, "only one reason may win")
				winner = changes[i].Reason
				continue
			}
			assert.True(t, apierrors.IsConflict(err), "request %d: want a conflict, got %v", i, err)
		}
		require.NotEmpty(t, winner, "one request must succeed")
		var reason string
		require.NoError(t, f.database.GetContext(f.ctx, &reason, `SELECT reason FROM device_corrections`))
		assert.Equal(t, winner, reason)
		assert.Equal(t, 1, f.count(t, `SELECT count(*) FROM device_merges`))
	})
}

func TestMergeDevicesReviewLimits(t *testing.T) {
	t.Run("legacy prefix", func(t *testing.T) {
		f := newMergeTxFixture(t)
		f.exec(t, "UPDATE hosts SET ip_address='192.0.2.15/24' WHERE id=$1", f.wired)
		before := f.snapshot(t)
		requireConflict(t, f.repo.MergeDevices(f.ctx, f.source, f.target, f.request(t), configActor()))
		require.Equal(t, before, f.snapshot(t))
	})
	t.Run("combined tags exceed limit", func(t *testing.T) {
		f := newMergeTxFixture(t)
		f.exec(t, `UPDATE devices SET tags=ARRAY(SELECT 'tag-'||i FROM generate_series(1,99) i) WHERE id=$1`, f.source)
		before := f.snapshot(t)
		p, err := f.repo.PreviewDeviceMerge(f.ctx, f.source, f.target)
		require.NoError(t, err)
		require.Equal(t, []string{"tags"}, p.Conflicts)
		requireConflict(t, f.repo.MergeDevices(f.ctx, f.source, f.target, f.request(t), configActor()))
		require.Equal(t, before, f.snapshot(t))
	})
}
