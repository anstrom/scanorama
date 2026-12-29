//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func TestIdentityCaptureLateReportAfterRetention(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.12"
	host := f.host(ip)
	f.exec(`UPDATE address_periods SET changed_at=now()-interval '7 days' WHERE ip_address=$1`, ip)
	// Results can arrive out of order. The retained state no longer tells
	// us the listener closed, and no product was known during the scans.
	for _, age := range []int{3 * day, 5 * day} {
		job := f.job("completed", age, "")
		f.exec(`INSERT INTO port_scans (job_id, host_id, port, state, scanned_at,origin)
 SELECT j.id,$2,p,'closed',j.started_at,
 ROW(h.ip_address,NULL,j.started_at,address_period(h.ip_address))::evidence_origin
 FROM hosts h,scan_jobs j,generate_series(1,512) p
			WHERE j.id = $1 AND h.id=$2`, job, host)
	}
	f.port(f.job("completed", 2*day, ""), host, 443, "filtered", "")
	f.purge(RetentionLimits{MaxAgeDays: 1})
	require.Zero(t, f.count(`SELECT COUNT(*) FROM port_scans`))
	require.Equal(t, 1, f.count(`SELECT COUNT(*) FROM retained_port_states WHERE port=443 AND state='filtered'`))

	repo := NewIdentityRepository(f.db)
	report, err := repo.Host(f.ctx, host, nil)
	require.NoError(t, err)
	require.Empty(t, report.History)

	o := identity.Observation{
		Subject: identity.Subject{Address: ip, Port: 443, Transport: "tcp", VirtualHost: "git.example"},
		State:   "open", ObservedAt: time.Now().Add(-4 * day * time.Hour),
		Evidence: []identity.Evidence{{Signal: "imported-application", Name: "GitLab", Version: "17.8.2"}},
	}
	report, err = repo.Host(f.ctx, host, &o)
	require.NoError(t, err)
	assert.Empty(t, f.resolve(host).Identity.Software)
	assert.Empty(t, report.Findings)
	require.Len(t, report.History, 1)
	assert.Equal(t, 512, f.count(`SELECT COUNT(*) FROM address_ports WHERE closed_at IS NOT NULL`))

	again, err := repo.Host(f.ctx, host, nil)
	require.NoError(t, err)
	assert.Equal(t, report.History, again.History)
	o.ObservedAt = time.Now().Add(-time.Hour)
	report, err = repo.Host(f.ctx, host, &o)
	require.NoError(t, err)
	require.Len(t, f.resolve(host).Identity.Software, 1)
	assert.Len(t, report.History, 2)
}

func TestIdentityCapturePinnedOS(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	for _, source := range []string{"manual", "confirmed"} {
		t.Run(source, func(t *testing.T) {
			host, ip := seedScanHost(t, f.db, HostStatusUp, true)
			f.exec(`UPDATE hosts SET os_source=$2, os_name='Ubuntu', os_version='22.04' WHERE id=$1`, host, source)
			repo := NewHostRepository(f.db)
			name, version, at := "Debian", "12", time.Now().Add(-time.Hour).Truncate(time.Microsecond)
			stored, err := repo.UpdateDetectedOS(f.ctx, ip.String(), f.read(at), &Host{
				ID: host, OSName: &name, OSVersion: &version, OSDetectedAt: &at,
				OSDetails: JSONB(`{"name":"Debian","generation":"12"}`),
			})
			require.NoError(t, err)
			require.True(t, stored)
			report, err := NewIdentityRepository(f.db).Host(f.ctx, host, nil)
			require.NoError(t, err)
			require.Len(t, report.History, 1)
			detection := report.History[0]
			assert.True(t, detection.ObservedAt.Equal(at))
			assert.Equal(t, []identity.Evidence{{Signal: "os", Name: name, Version: version}}, detection.Evidence)
		})
	}
}

func TestIdentityCaptureRepeatedPinnedDetection(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewHostRepository(f.db)
	id, ip := seedScanHost(t, f.db, HostStatusUp, true)
	_, err := repo.SetManualOS(f.ctx, id, &ManualOS{Family: "Linux", Name: "Ubuntu", Reason: "operator"})
	require.NoError(t, err)
	details := JSONB(`{"name":"Debian","generation":"12","os_family":"Linux","open_and_closed_tcp":true}`)
	at := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	for _, seen := range []time.Time{at.Add(-40 * day * time.Hour), at} {
		name, version := "Debian", "12"
		stored, err := repo.UpdateDetectedOS(f.ctx, ip.String(), f.read(seen), &Host{
			ID: id, OSName: &name, OSVersion: &version, OSDetectedAt: &seen,
			OSConfidence: new(100), OSDetails: details})
		require.NoError(t, err)
		require.True(t, stored)
	}
	report, err := NewIdentityRepository(f.db).Host(f.ctx, id, nil)
	require.NoError(t, err)
	require.Len(t, report.History, 2)
	latest := report.History[1]
	assert.True(t, latest.ObservedAt.Equal(at))
	assert.Equal(t, []identity.Evidence{{Signal: "os", Name: "Debian", Version: "12"}}, latest.Evidence)
	_, err = repo.SetManualOS(f.ctx, id, nil)
	require.NoError(t, err)
	report, err = NewIdentityRepository(f.db).Host(f.ctx, id, nil)
	require.NoError(t, err)
	assert.Equal(t, latest.ID, report.History[1].ID)
	assert.Equal(t, "debian", *f.resolve(id).Identity.OS.ProductID)
}

func TestIdentityCaptureResetManualOS(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewHostRepository(f.db)
	products := NewIdentityRepository(f.db)
	for _, initial := range []string{"Debian", ""} {
		t.Run("automatic="+initial, func(t *testing.T) {
			id, ip := seedScanHost(t, f.db, HostStatusUp, true)
			at := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
			if initial != "" {
				family, version := "Linux", "12"
				stored, err := repo.UpdateDetectedOS(f.ctx, ip.String(), f.read(at), &Host{
					ID: id, OSName: &initial, OSFamily: &family, OSVersion: &version, OSDetectedAt: &at,
					OSConfidence: new(100),
					OSDetails:    JSONB(`{"open_and_closed_tcp":true}`),
				})
				require.NoError(t, err)
				require.True(t, stored)
			}
			read := func() *IdentityReport {
				t.Helper()
				report, err := products.Host(f.ctx, id, nil)
				require.NoError(t, err)
				return report
			}
			before := read()
			_, err := repo.SetManualOS(f.ctx, id, &ManualOS{Family: "Linux", Name: "Ubuntu", Version: "22.04"})
			require.NoError(t, err)
			pinned := read()
			require.Equal(t, "ubuntu", *f.resolve(id).Identity.OS.ProductID)
			require.Equal(t, before.History, pinned.History)

			_, err = repo.SetManualOS(f.ctx, id, nil)
			require.NoError(t, err)
			reset := read()
			assert.Equal(t, before.History, reset.History)
			os := f.resolve(id).Identity.OS
			if initial != "" {
				require.Equal(t, "debian", *os.ProductID)
				assert.True(t, os.Evidence.ObservedAt.Equal(at))
			} else {
				assert.Nil(t, os.ProductID)
			}
		})
	}
}

func TestIdentityCaptureMergeAfterSourceReset(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	target, source := f.host("192.0.2.41"), f.host("192.0.2.42")
	repo := NewHostRepository(f.db)
	_, err := repo.SetManualOS(f.ctx, target, &ManualOS{Family: "Linux", Name: "Ubuntu"})
	require.NoError(t, err)
	_, err = repo.SetManualOS(f.ctx, source, &ManualOS{Family: "Linux", Name: "Debian"})
	require.NoError(t, err)
	_, err = repo.SetManualOS(f.ctx, source, nil)
	require.NoError(t, err)
	_, err = repo.MergeHosts(f.ctx, target, source)
	require.NoError(t, err)
	assert.Equal(t, "ubuntu", *f.resolve(target).Identity.OS.ProductID)
}

func TestIdentityReevaluationManualChoice(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	host := f.host("192.0.2.27")
	d := hardwareChoice("")
	d.Target.ProductID = "apple-iphone-6"
	f.choose(host, d)
	require.Zero(t, f.count("SELECT count(*) FROM identity_observations WHERE host_id=$1", host))
	require.Zero(t, f.count("SELECT count(*) FROM identity_findings WHERE host_id=$1", host))

	repo := NewIdentityRepository(f.db)
	repo.Policy.SnapshotMaxAge = 100 * 365 * 24 * time.Hour
	require.NoError(t, repo.Reevaluate(f.ctx, false))

	// Read storage directly because reading the host would itself evaluate findings.
	var state, product string
	require.NoError(t, f.db.QueryRowContext(f.ctx, `SELECT findings->0->>'state', findings->0->>'product'
		FROM identity_findings WHERE host_id=$1`, host).Scan(&state, &product))
	assert.Equal(t, "open", state)
	assert.Equal(t, d.Target.ProductID, product)
}
