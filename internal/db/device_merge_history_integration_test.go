//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	mergeHistoryIPA         = "198.51.100.20"
	mergeHistoryIPB         = "198.51.100.21"
	mergeHistoryIPC         = "198.51.100.22"
	mergeHistoryIPUnrelated = "198.51.100.23"
	mergeHistoryPageSize    = 2
	mergeHistoryAllRows     = 100
)

// mergeHistoryFixture seeds A merged into B, then B merged into C, plus an
// unrelated device U. Every sighting and port result is attributed to the
// device recorded at the time; the merge moves only current links.
type mergeHistoryFixture struct {
	*serviceHistoryFixture
	a, b, c, u                 uuid.UUID
	hostA, hostB, hostC, hostU uuid.UUID
	// Expected assignment IDs per recording device.
	assignments map[uuid.UUID][]uuid.UUID
	// Expected sighting (run) and service counts per recording device.
	runs     map[uuid.UUID][]uuid.UUID
	services map[uuid.UUID]int
}

func newMergeHistoryFixture(t *testing.T) *mergeHistoryFixture {
	t.Helper()
	f := &mergeHistoryFixture{
		serviceHistoryFixture: newServiceHistoryFixture(t),
		runs:                  map[uuid.UUID][]uuid.UUID{},
		services:              map[uuid.UUID]int{},
	}
	f.a, f.b, f.c, f.u = f.device(t, "Laptop"), f.device(t, "Notebook"), f.device(t, "Workstation"),
		f.device(t, "Printer")
	f.hostA = f.host(t, mergeHistoryIPA, &f.a)
	f.hostB = f.host(t, mergeHistoryIPB, &f.b)
	f.hostC = f.host(t, mergeHistoryIPC, &f.c)
	f.hostU = f.host(t, mergeHistoryIPUnrelated, &f.u)

	ssh := open(22, "tcp", strPtr("ssh"), strPtr("OpenSSH"), strPtr("9.6"))
	http := open(80, "tcp", strPtr("http"), nil, nil)
	closed := servicePort{port: 23, protocol: strPtr("tcp"), state: "closed", name: strPtr("telnet")}

	// Before any merge each device is scanned on its own address.
	before := f.job(t)
	f.scan(t, before, f.hostA, mergeHistoryIPA, f.a, 0, ssh, http, closed)
	f.scan(t, before, f.hostB, mergeHistoryIPB, f.b, 0, ssh)
	f.scan(t, before, f.hostC, mergeHistoryIPC, f.c, 0, http)
	f.scan(t, before, f.hostU, mergeHistoryIPUnrelated, f.u, 0, ssh, http)
	// A sighting with no recorded device belongs to nobody's history.
	unattributed := f.job(t)
	f.sight(t, f.hostA, mergeHistoryIPA, nil, unattributed, f.at(5))
	f.ports(t, unattributed, f.hostA, ssh)

	f.merge(t, f.a, f.b, "a")
	afterFirst := f.job(t)
	f.scan(t, afterFirst, f.hostA, mergeHistoryIPA, f.b, 10, ssh)
	f.scan(t, afterFirst, f.hostB, mergeHistoryIPB, f.b, 10, http)

	f.merge(t, f.b, f.c, "b")
	afterSecond := f.job(t)
	f.scan(t, afterSecond, f.hostA, mergeHistoryIPA, f.c, 20, http)
	f.scan(t, afterSecond, f.hostC, mergeHistoryIPC, f.c, 20, ssh)
	f.scan(t, afterSecond, f.hostU, mergeHistoryIPUnrelated, f.u, 20, http)

	// A move between C and U is a correction but not a merge: neither device
	// inherits the other's history.
	inventoryExec(t, f.database, correctionInsert, "move", f.u, f.c, "wrong link", "c", "config_key")

	f.assignments = f.assignmentIDs(t)
	return f
}

// scan records a sighting by device and its port results.
func (f *mergeHistoryFixture) scan(t *testing.T, run, host uuid.UUID, ip string, device uuid.UUID,
	minutes int, ports ...servicePort) {
	t.Helper()
	f.sight(t, host, ip, &device, run, f.at(minutes))
	f.ports(t, run, host, ports...)
	f.runs[device] = append(f.runs[device], run)
	for _, p := range ports {
		if p.state == "open" {
			f.services[device]++
		}
	}
}

// merge relinks every current address of source to target, which ends the
// source assignments as reassigned, and records the merge correction.
func (f *mergeHistoryFixture) merge(t *testing.T, source, target uuid.UUID, basis string) {
	t.Helper()
	f.exec(t, "UPDATE hosts SET device_id=$1 WHERE device_id=$2", target, source)
	id := inventoryExec(t, f.database, correctionInsert, "merge", source, target, "duplicate", basis, "config_key")
	f.exec(t, `INSERT INTO device_merges(source_device_id,target_device_id,correction_id) VALUES ($1,$2,$3)`,
		source, target, id)
}

func (f *mergeHistoryFixture) assignmentIDs(t *testing.T) map[uuid.UUID][]uuid.UUID {
	t.Helper()
	rows, err := f.database.QueryContext(f.ctx, "SELECT device_id, id FROM device_address_assignments")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	out := map[uuid.UUID][]uuid.UUID{}
	for rows.Next() {
		var device, id uuid.UUID
		require.NoError(t, rows.Scan(&device, &id))
		out[device] = append(out[device], id)
	}
	require.NoError(t, rows.Err())
	return out
}

// lineage lists the devices whose history the given device shows.
func (f *mergeHistoryFixture) lineage(device uuid.UUID) []uuid.UUID {
	switch device {
	case f.c:
		return []uuid.UUID{f.a, f.b, f.c}
	case f.b:
		return []uuid.UUID{f.a, f.b}
	default:
		return []uuid.UUID{device}
	}
}

// walk reads every page of size mergeHistoryPageSize and checks that each
// reports the same total, the pages do not overlap and together equal one
// large read.
func walk[T any](t *testing.T, read func(offset, limit int) ([]T, int64)) []T {
	t.Helper()
	all, total := read(0, mergeHistoryAllRows)
	require.NotNil(t, all, "an empty page must encode as [] rather than null")
	require.EqualValues(t, len(all), total, "total counts every row, not the page")
	paged := make([]T, 0, len(all))
	for offset := 0; offset <= len(all); offset += mergeHistoryPageSize {
		rows, n := read(offset, mergeHistoryPageSize)
		require.NotNil(t, rows)
		assert.Equal(t, total, n, "total at offset %d", offset)
		paged = append(paged, rows...)
	}
	assert.Equal(t, all, paged, "pages must follow one stable order")
	return all
}

func TestDeviceMergeHistoryAssignments(t *testing.T) {
	f := newMergeHistoryFixture(t)
	// A had one link, B its own plus A's address, C its own plus both moved addresses.
	require.Len(t, f.assignments[f.a], 1)
	require.Len(t, f.assignments[f.b], 2)
	require.Len(t, f.assignments[f.c], 3)

	for _, device := range []uuid.UUID{f.a, f.b, f.c, f.u} {
		rows := walk(t, func(offset, limit int) ([]DeviceAddressAssignment, int64) {
			rows, total, err := f.repo.GetDeviceAssignments(f.ctx, device, offset, limit)
			require.NoError(t, err)
			return rows, total
		})
		want := map[uuid.UUID]uuid.UUID{}
		for _, owner := range f.lineage(device) {
			for _, id := range f.assignments[owner] {
				want[id] = owner
			}
		}
		got := map[uuid.UUID]uuid.UUID{}
		for _, row := range rows {
			assert.NotContains(t, got, row.ID, "duplicate assignment %s", row.ID)
			got[row.ID] = row.RecordedDeviceID
		}
		assert.Equal(t, want, got, "assignments and their recording device for %s", device)

		// Current links come first; a predecessor never has one after the merge.
		seenEnded := false
		for _, row := range rows {
			if row.EndedAt != nil {
				seenEnded = true
				continue
			}
			assert.False(t, seenEnded, "current link after an ended one")
			assert.Equal(t, device, row.RecordedDeviceID, "only the surviving device holds current links")
		}
	}

	// The merged predecessors' links ended when their addresses moved.
	rows, _, err := f.repo.GetDeviceAssignments(f.ctx, f.c, 0, mergeHistoryAllRows)
	require.NoError(t, err)
	for _, row := range rows {
		if row.RecordedDeviceID == f.c {
			continue
		}
		require.NotNil(t, row.EndedAt, "assignment %s of %s", row.ID, row.RecordedDeviceID)
		assert.Equal(t, "reassigned", row.EndReason)
		assert.Nil(t, row.IdentityRevision, "an ended link cannot be reviewed")
	}
}

func TestDeviceMergeHistoryObservations(t *testing.T) {
	f := newMergeHistoryFixture(t)
	for _, device := range []uuid.UUID{f.a, f.b, f.c, f.u} {
		rows := walk(t, func(offset, limit int) ([]DeviceObservation, int64) {
			rows, total, err := f.repo.GetDeviceObservations(f.ctx, device, offset, limit)
			require.NoError(t, err)
			return rows, total
		})
		want := map[uuid.UUID]int{}
		for _, owner := range f.lineage(device) {
			want[owner] = len(f.runs[owner])
		}
		type sighting struct {
			run, host uuid.UUID
			kind      string
		}
		seen := map[sighting]bool{}
		got := map[uuid.UUID]int{}
		for _, row := range rows {
			// Each sighting keeps the device recorded when it was made.
			require.NotNil(t, row.DeviceIDAtObservation, "sighting %s on %s", row.RunID, row.HostID)
			got[*row.DeviceIDAtObservation]++
			assert.Contains(t, f.runs[*row.DeviceIDAtObservation], row.RunID)
			key := sighting{row.RunID, row.HostID, row.ObservationKind}
			assert.False(t, seen[key], "duplicate sighting %v", key)
			seen[key] = true
		}
		assert.Equal(t, want, got, "sightings per recording device for %s", device)
		for i := 1; i < len(rows); i++ {
			assert.False(t, rows[i].ObservedAt.After(rows[i-1].ObservedAt), "newest first")
		}
	}
}

func TestDeviceMergeHistoryServices(t *testing.T) {
	f := newMergeHistoryFixture(t)
	for _, device := range []uuid.UUID{f.a, f.b, f.c, f.u} {
		rows := walk(t, func(offset, limit int) ([]DeviceServiceRecord, int64) {
			rows, total, err := f.repo.GetDeviceServiceHistory(f.ctx, device, offset, limit)
			require.NoError(t, err)
			return rows, total
		})
		want := map[uuid.UUID]int{}
		for _, owner := range f.lineage(device) {
			want[owner] = f.services[owner]
		}
		got := map[uuid.UUID]int{}
		for _, row := range rows {
			got[row.RecordedDeviceID]++
			assert.Contains(t, f.runs[row.RecordedDeviceID], row.RunID,
				"service %d/%s attributed to the device recorded by its sighting", row.Port, row.RunID)
		}
		assert.Equal(t, want, got, "open ports per recording device for %s", device)
		for i := 1; i < len(rows); i++ {
			assert.False(t, rows[i].ObservedAt.After(rows[i-1].ObservedAt), "newest scan first")
		}
	}
}

// The merged history totals add up across the lineage and exclude the
// unrelated device in both directions.
func TestDeviceMergeHistoryTotals(t *testing.T) {
	f := newMergeHistoryFixture(t)
	total := func(device uuid.UUID) (assignments, observations, services int64) {
		t.Helper()
		var err error
		_, assignments, err = f.repo.GetDeviceAssignments(f.ctx, device, 0, 1)
		require.NoError(t, err)
		_, observations, err = f.repo.GetDeviceObservations(f.ctx, device, 0, 1)
		require.NoError(t, err)
		_, services, err = f.repo.GetDeviceServiceHistory(f.ctx, device, 0, 1)
		require.NoError(t, err)
		return assignments, observations, services
	}
	for _, device := range []uuid.UUID{f.a, f.b, f.c, f.u} {
		var wantAssignments, wantObservations, wantServices int
		for _, owner := range f.lineage(device) {
			wantAssignments += len(f.assignments[owner])
			wantObservations += len(f.runs[owner])
			wantServices += f.services[owner]
		}
		assignments, observations, services := total(device)
		assert.EqualValues(t, wantAssignments, assignments, "assignments of %s", device)
		assert.EqualValues(t, wantObservations, observations, "observations of %s", device)
		assert.EqualValues(t, wantServices, services, "services of %s", device)
	}

	// Concrete totals guard the fixture itself: 6 links, 7 sightings and 8 open ports on C.
	assignments, observations, services := total(f.c)
	assert.EqualValues(t, 6, assignments)
	assert.EqualValues(t, 7, observations)
	assert.EqualValues(t, 8, services)
	assignments, observations, services = total(f.u)
	assert.EqualValues(t, 1, assignments)
	assert.EqualValues(t, 2, observations)
	assert.EqualValues(t, 3, services)
}
