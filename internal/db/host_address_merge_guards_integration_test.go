//go:build integration

package db

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/oui"
)

func TestHostAddressMergeVendorPreview(t *testing.T) {
	f := newMACConflictFixture(t)
	f.database.SetMaxOpenConns(1)
	_, err := f.database.ExecContext(f.ctx, "SET TIME ZONE 'Pacific/Auckland'")
	require.NoError(t, err)
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=NULL WHERE id=$1", f.host)
	require.NoError(t, err)
	report := f.report("bc:24:11:00:00:01")
	// The PostgreSQL session sees year 10000, but both APIs must return UTC.
	report.ObservedAt = time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC)
	id, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	stale := f.reviewMerge(t)
	actor := DecisionActor{Kind: "config_key"}
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET vendor=$2 WHERE id=$1",
		f.host, oui.VendorFor(macConflictIncumbent))
	require.NoError(t, err)
	err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, stale, actor)
	require.True(t, apierrors.IsConflict(err), "%v", err)
	require.Equal(t, macConflictIncumbent, f.hostMAC(t))
	require.Equal(t, "[]", f.addressAudit(t))

	row := f.pending(t, 0, 1, 1)[0]
	require.True(t, row.MergeAvailable)
	require.Equal(t, oui.RandomizedLabel, row.IncumbentVendor)
	require.Contains(t, row.MergeVendor, "Proxmox")
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, f.reviewMerge(t), actor))
	var vendor, source string
	var score int
	require.NoError(t, f.database.QueryRowContext(f.ctx, `SELECT vendor,device_type_source,knowledge_score
		FROM hosts WHERE id=$1 AND device_id IS NULL AND NOT EXISTS (SELECT 1 FROM device_known_macs)`,
		f.host).Scan(&vendor, &source, &score))
	require.Equal(t, row.MergeVendor, vendor)
	require.Equal(t, "inferred", source)
	require.Positive(t, score)
	history := f.sightings(t)
	require.Len(t, history.Data, 1)
	require.Nil(t, history.Data[0].DeviceIDAtObservation)
	require.Equal(t, report.ObservedAt, history.Data[0].ObservedAt)
}

func TestHostAddressMergeUnavailable(t *testing.T) {
	for _, reason := range []string{"known MAC", "linked host", "mixed reports"} {
		t.Run(reason, func(t *testing.T) {
			f := newMACConflictFixture(t)
			id, err := f.repo.RecordMACConflict(f.ctx, f.report(macConflictCandidate))
			require.NoError(t, err)
			stale := f.reviewMerge(t)
			device := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Other') RETURNING id")
			switch reason {
			case "known MAC":
				_, err = f.database.ExecContext(f.ctx, `INSERT INTO device_known_macs(device_id,mac_address)
					VALUES($1,$2)`, device, macConflictCandidate)
			case "linked host":
				_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address=$1,device_id=$2 WHERE id=$3",
					macConflictCandidate, device, f.other)
			default:
				err = newCandidateObservation(f.host, id, uuid.New(), "scan").insert(f.ctx, f.database)
			}
			require.NoError(t, err)
			actor := DecisionActor{Kind: "config_key"}
			row := f.pending(t, 0, 1, 1)[0]
			require.False(t, row.MergeAvailable)
			current := f.reviewMerge(t)
			require.NotEqual(t, stale, current)
			for _, d := range []HostAddressDecision{stale, current} {
				err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, d, actor)
				require.True(t, apierrors.IsConflict(err), "%v", err)
			}
			require.Equal(t, "[]", f.addressAudit(t))
			current.Action = decisionSeparate
			require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, current, actor))
			f.assertUntouched(t)
			require.Empty(t, f.knownMACs(t))
		})
	}
}

func TestHostAddressMergeDuplicateSighting(t *testing.T) {
	f := newMACConflictFixture(t)
	report := f.report(macConflictCandidate)
	id, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	stale := f.reviewMerge(t)
	_, err = f.database.ExecContext(f.ctx, `INSERT INTO host_observations
		(host_id,observed_ip,observation_kind,run_id,observer_kind,observer_id,observer_name,observed_at)
		VALUES($1,$2,'enrichment',$3,'agent',$4,'Different observer',NOW())`,
		f.host, macConflictIP, report.RunID, uuid.New())
	require.NoError(t, err)
	f.before = hostHistorySnapshot(f.ctx, t, f.database, f.host)
	actor := DecisionActor{Kind: "config_key"}
	require.False(t, f.pending(t, 0, 1, 1)[0].MergeAvailable)
	current := f.reviewMerge(t)
	require.NotEqual(t, stale, current)
	err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, current, actor)
	require.True(t, apierrors.IsConflict(err), "%v", err)
	require.Equal(t, "[]", f.addressAudit(t))
	require.Empty(t, f.knownMACs(t))
	current.Action = decisionSeparate
	require.NoError(t, f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, current, actor))
	f.assertUntouched(t)
}

func TestHostAddressMergeConcurrentDevices(t *testing.T) {
	f := newMACConflictFixture(t)
	otherDevice := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Other') RETURNING id")
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=$1 WHERE id=$2", otherDevice, f.other)
	require.NoError(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for host, ip := range map[uuid.UUID]string{f.host: macConflictIP, f.other: macConflictOtherIP} {
		report := f.report(macConflictCandidate)
		report.HostID, report.ObservedIP = host, ip
		id, err := f.repo.RecordMACConflict(f.ctx, report)
		require.NoError(t, err)
		rows, _, err := f.repo.GetHostAddressCandidates(f.ctx, host, 0, 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.True(t, rows[0].MergeAvailable)
		decision := HostAddressDecision{Action: decisionMerge, EvidenceVersion: rows[0].EvidenceVersion}
		go func() {
			<-start
			results <- f.repo.DecideHostAddressCandidate(f.ctx, host, id, decision, DecisionActor{Kind: "config_key"})
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.True(t, apierrors.IsConflict(b), "%v", b)
	var winners, decisions, sightings int
	require.NoError(t, f.database.QueryRowContext(f.ctx, `SELECT count(*),
		(SELECT count(*) FROM host_address_decisions),(SELECT count(*) FROM host_observations)
		FROM hosts JOIN device_known_macs USING(device_id,mac_address) WHERE mac_address=$1`,
		macConflictCandidate).Scan(&winners, &decisions, &sightings))
	require.Equal(t, []int{1, 1, 1}, []int{winners, decisions, sightings})
}

func TestHostAddressMergeDeviceTimestamps(t *testing.T) {
	f := newMACConflictFixture(t)
	f.database.SetMaxOpenConns(1)
	_, err := f.database.ExecContext(f.ctx, "SET TIME ZONE 'Pacific/Auckland'")
	require.NoError(t, err)
	report := f.report(macConflictCandidate)
	report.ObservedAt = time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC)
	id, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, f.reviewMerge(t), DecisionActor{Kind: "config_key"})
	require.NoError(t, err)
	detail, err := NewDeviceRepository(f.database).GetDeviceDetail(f.ctx, f.device)
	require.NoError(t, err)
	_, err = json.Marshal(detail)
	require.NoError(t, err)
	require.Len(t, detail.KnownMACs, 1)
	require.Equal(t, report.ObservedAt, detail.KnownMACs[0].FirstSeen)
	require.Equal(t, report.ObservedAt, detail.KnownMACs[0].LastSeen)
}

func TestHostAddressMergeExistingKnownMAC(t *testing.T) {
	f := newMACConflictFixture(t)
	report := f.report(macConflictCandidate)
	first, last := report.ObservedAt.Add(-time.Hour), report.ObservedAt.Add(time.Hour)
	_, err := f.database.ExecContext(f.ctx, `INSERT INTO device_known_macs(device_id,mac_address,first_seen,last_seen)
		VALUES ($1,$2,$3,$4)`, f.device, report.MAC, first, last)
	require.NoError(t, err)
	id, err := f.repo.RecordMACConflict(f.ctx, report)
	require.NoError(t, err)
	err = f.repo.DecideHostAddressCandidate(f.ctx, f.host, id, f.reviewMerge(t), DecisionActor{Kind: "config_key"})
	require.NoError(t, err)
	detail, err := NewDeviceRepository(f.database).GetDeviceDetail(f.ctx, f.device)
	require.NoError(t, err)
	require.Len(t, detail.KnownMACs, 1)
	require.Equal(t, first, detail.KnownMACs[0].FirstSeen)
	require.Equal(t, last, detail.KnownMACs[0].LastSeen)
}
