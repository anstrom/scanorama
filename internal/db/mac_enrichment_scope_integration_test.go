//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestMACEnrichmentEligibility(t *testing.T) {
	f, network := enrichmentFixture(t, true)
	target := f.target(t, network)
	report := f.report(macEnrichmentFill)
	other := insertDiscoveryTestNetwork(f.ctx, t, f.database, "outside", "198.51.100.0/24")
	for _, id := range []uuid.UUID{other, uuid.New()} {
		_, err := f.repo.GetMACEnrichmentTarget(f.ctx, id, f.host, false)
		require.True(t, apierrors.IsNotFound(err), "%v", err)
	}
	wrong := report
	wrong.ObservedIP = macConflictOtherIP
	_, err := f.repo.RecordMACEnrichment(f.ctx, target, wrong)
	assert.True(t, apierrors.IsConflict(err), "%v", err)
	wrong.HostID = f.other
	_, err = f.repo.RecordMACEnrichment(f.ctx, target, wrong)
	assert.True(t, apierrors.IsConflict(err), "%v", err)
	f.assertUntouched(t)

	apply := func(query string, args ...any) {
		t.Helper()
		_, err := f.database.ExecContext(f.ctx, query, args...)
		require.NoError(t, err)
	}
	check := func(saved MACEnrichmentTarget) {
		t.Helper()
		_, err := f.repo.GetMACEnrichmentTarget(f.ctx, network, f.host, saved.scheduled)
		require.True(t, apierrors.IsNotFound(err), "%v", err)
		before := hostHistorySnapshot(f.ctx, t, f.database, f.host)
		_, err = f.repo.RecordMACEnrichment(f.ctx, saved, report)
		require.True(t, apierrors.IsConflict(err), "%v", err)
		assert.Equal(t, before, hostHistorySnapshot(f.ctx, t, f.database, f.host))
	}
	scheduled, err := f.repo.GetMACEnrichmentTarget(f.ctx, network, f.host, true)
	require.NoError(t, err)
	apply("UPDATE hosts SET exclude_scheduled_scans=true WHERE id=$1", f.host)
	check(scheduled)
	assert.Equal(t, target, f.target(t, network))
	apply("UPDATE hosts SET ignore_scanning=true WHERE id=$1", f.host)
	check(target)
	apply("UPDATE hosts SET ignore_scanning=false WHERE id=$1", f.host)

	overlap := insertDiscoveryTestNetwork(f.ctx, t, f.database, "overlap", "192.0.2.128/25")
	for _, scope := range []any{nil, network, overlap} {
		apply("INSERT INTO network_exclusions(network_id,excluded_cidr) VALUES ($1,$2)", scope, macConflictIP)
		check(target)
		apply("UPDATE network_exclusions SET enabled=false")
		assert.Equal(t, target, f.target(t, network))
	}
	apply("UPDATE networks SET scan_enabled=false WHERE id=$1", network)
	check(target)
	apply("UPDATE networks SET scan_enabled=true,is_active=false WHERE id=$1", network)
	check(target)
	apply("UPDATE networks SET is_active=true,cidr='203.0.113.0/24' WHERE id=$1", network)
	check(target)
	assertCandidateRows(t, f.database, 0, 0)
	assert.Empty(t, f.knownMACs(t))
}

func TestMACEnrichmentStaleTarget(t *testing.T) {
	f, network := enrichmentFixture(t, true)
	report := f.report(macEnrichmentFill)
	for _, change := range []string{
		"UPDATE hosts SET device_id=NULL WHERE id=$1",
		"UPDATE hosts SET mac_address='02:00:00:00:00:aa' WHERE id=$1",
		"UPDATE hosts SET ip_address='192.0.2.190' WHERE id=$1",
	} {
		saved := f.target(t, network)
		_, err := f.database.ExecContext(f.ctx, change, f.host)
		require.NoError(t, err)
		_, err = f.database.ExecContext(f.ctx,
			"UPDATE hosts SET device_id=$2,mac_address=NULL,ip_address=$3 WHERE id=$1", f.host, f.device, macConflictIP)
		require.NoError(t, err)
		f.before = hostHistorySnapshot(f.ctx, t, f.database, f.host)
		_, err = f.repo.RecordMACEnrichment(f.ctx, saved, report)
		require.True(t, apierrors.IsConflict(err), "%s: %v", change, err)
		f.assertUntouched(t)
	}
	assertCandidateRows(t, f.database, 0, 0)
	_, err := f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), report)
	require.NoError(t, err)
}

func TestMACEnrichmentOwnership(t *testing.T) {
	f, network := enrichmentFixture(t, true)
	device := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Other') RETURNING id")
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET device_id=$2 WHERE id=$1", f.other, device)
	require.NoError(t, err)
	_, err = f.database.ExecContext(f.ctx, "INSERT INTO device_known_macs(device_id,mac_address) VALUES ($1,$2)",
		device, macEnrichmentFill)
	require.NoError(t, err)
	for _, mac := range []string{macEnrichmentFill, "02:00:00:00:00:33"} {
		_, err = f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), f.report(mac))
		assert.True(t, apierrors.IsConflict(err), "%v", err)
		f.assertUntouched(t)
	}
	assert.Empty(t, f.knownMACs(t))
	assertCandidateRows(t, f.database, 0, 0)
}

func TestMACEnrichmentUnlinked(t *testing.T) {
	f := newMACConflictFixture(t)
	network := insertDiscoveryTestNetwork(f.ctx, t, f.database, "office", "192.0.2.0/24")
	_, err := f.database.ExecContext(f.ctx, "UPDATE hosts SET mac_address=NULL,device_id=NULL WHERE id=$1", f.host)
	require.NoError(t, err)
	report := f.report("bc:24:11:00:00:01")
	report.ObserverID = uuid.MustParse(serverObserverID)
	target := f.target(t, network)
	_, err = f.repo.RecordMACEnrichment(f.ctx, target, report)
	require.NoError(t, err)
	var vendor string
	require.NoError(t, f.database.GetContext(f.ctx, &vendor,
		"SELECT vendor FROM hosts WHERE id=$1 AND device_id IS NULL", f.host))
	assert.Contains(t, vendor, "Proxmox")
	h := f.sightings(t)
	require.Len(t, h.Data, 1)
	assert.Nil(t, h.FirstDiscoveredBy)
	assert.Nil(t, h.Data[0].DeviceIDAtObservation)
	assert.Equal(t, "server", h.Data[0].ObserverKind)
	assert.Equal(t, serverObserverName, h.Data[0].ObserverName)
	_, err = f.repo.RecordMACConflict(f.ctx, report)
	assert.True(t, apierrors.IsConflict(err), "%v", err)
	assertCandidateRows(t, f.database, 0, 0)
}

func TestMACEnrichmentConcurrentClaim(t *testing.T) {
	f, network := enrichmentFixture(t, true)
	device := inventoryExec(t, f.database, "INSERT INTO devices(name) VALUES ('Other') RETURNING id")
	_, err := f.database.ExecContext(f.ctx,
		"UPDATE hosts SET device_id=$2, mac_address=NULL WHERE id=$1", f.other, device)
	require.NoError(t, err)
	start := make(chan struct{})
	errs := make(chan error, 2)
	for host, ip := range map[uuid.UUID]string{f.host: macConflictIP, f.other: macConflictOtherIP} {
		target, e := f.repo.GetMACEnrichmentTarget(f.ctx, network, host, false)
		require.NoError(t, e)
		report := f.report(macEnrichmentFill)
		report.HostID, report.ObservedIP = host, ip
		go func() {
			<-start
			_, e := f.repo.RecordMACEnrichment(f.ctx, target, report)
			errs <- e
		}()
	}
	close(start)
	a, b := <-errs, <-errs
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.True(t, apierrors.IsConflict(b), "%v", b)
	var accepted, unfilled int
	require.NoError(t, f.database.QueryRowContext(f.ctx, `SELECT count(*),
		(SELECT count(*) FROM hosts WHERE mac_address IS NULL)
		FROM hosts h JOIN device_known_macs USING(device_id,mac_address)
		JOIN host_observations o ON o.host_id=h.id AND o.device_id_at_observation=h.device_id
		WHERE h.mac_address=$1 AND o.observed_mac=h.mac_address`, macEnrichmentFill).Scan(&accepted, &unfilled))
	assert.Equal(t, 1, accepted)
	assert.Equal(t, 1, unfilled)
}

func TestMACEnrichmentConcurrentRetry(t *testing.T) {
	f, network := enrichmentFixture(t, true)
	target := f.target(t, network)
	report := f.report(macEnrichmentFill)
	type outcome struct {
		result MACEnrichmentResult
		err    error
	}
	const copies = 4
	results := make(chan outcome, copies)
	start := make(chan struct{})
	for range copies {
		go func() {
			<-start
			result, err := f.repo.RecordMACEnrichment(f.ctx, target, report)
			results <- outcome{result, err}
		}()
	}
	close(start)
	var replays int
	for range copies {
		got := <-results
		assert.NoError(t, got.err)
		if got.result.Replay {
			replays++
		}
	}
	assert.Equal(t, copies-1, replays)
	f.assertAccepted(t, report, macEnrichmentFill)
}

func TestMACEnrichmentAddressEligibility(t *testing.T) {
	f, network := enrichmentFixture(t, true)
	_, err := f.database.ExecContext(f.ctx, "INSERT INTO network_exclusions(excluded_cidr) VALUES ($1)", macConflictIP)
	require.NoError(t, err)
	v6 := insertDiscoveryTestNetwork(f.ctx, t, f.database, "test v6", "2001:db8::/64")
	v4any := insertDiscoveryTestNetwork(f.ctx, t, f.database, "all v4", "0.0.0.0/0")
	v6any := insertDiscoveryTestNetwork(f.ctx, t, f.database, "all v6", "::/0")
	for _, tc := range []struct {
		network uuid.UUID
		ip      string
	}{
		{network, macConflictIP + "/24"},
		{network, "192.0.2.170/25"},
		{v6, "2001:db8::84/64"},
		{v4any, "0.0.0.0"},
		{v4any, "224.0.0.1"},
		{v6any, "::"},
		{v6any, "ff02::1"},
	} {
		id := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES($1) RETURNING id", tc.ip)
		_, err = f.repo.GetMACEnrichmentTarget(f.ctx, tc.network, id, false)
		assert.True(t, apierrors.IsNotFound(err), "%s: %v", tc.ip, err)
	}
	id := inventoryExec(t, f.database, "INSERT INTO hosts(ip_address) VALUES('2001:db8::84/128') RETURNING id")
	// The full-length form is also ambiguous until the shorter prefix retires.
	_, err = f.repo.GetMACEnrichmentTarget(f.ctx, v6, id, false)
	assert.True(t, apierrors.IsNotFound(err))
	_, err = f.database.ExecContext(f.ctx, "UPDATE hosts SET retired_at=now() WHERE ip_address='2001:db8::84/64'")
	require.NoError(t, err)
	target, err := f.repo.GetMACEnrichmentTarget(f.ctx, v6, id, false)
	require.NoError(t, err)
	require.Equal(t, "2001:db8::84", target.Address())
}

func TestMACEnrichmentNetworkScopeChange(t *testing.T) {
	f, network := enrichmentFixture(t, true)
	saved := f.target(t, network)
	_, err := f.database.ExecContext(f.ctx, "UPDATE networks SET cidr='192.0.2.128/25' WHERE id=$1", network)
	require.NoError(t, err)
	report := f.report(macEnrichmentFill)
	_, err = f.repo.RecordMACEnrichment(f.ctx, saved, report)
	require.True(t, apierrors.IsConflict(err), "%v", err)
	f.assertUntouched(t)
	_, err = f.repo.RecordMACEnrichment(f.ctx, f.target(t, network), report)
	require.NoError(t, err)
	f.assertAccepted(t, report, macEnrichmentFill)
}
