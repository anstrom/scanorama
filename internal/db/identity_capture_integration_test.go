//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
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

func TestIdentityCaptureUpgrade(t *testing.T) {
	f := newRetentionFixture(t)
	migrator := applyMigrationsBefore(f.ctx, t, f.db, "096")
	host := f.host("192.0.2.13")
	first := f.job("completed", 2, "")
	f.exec(`INSERT INTO port_scans
		(job_id, host_id, port, protocol, state, service_product, service_version, scanned_at)
		SELECT id, $2, 443, NULL, 'open', 'GitLab', '17.8.2', started_at FROM scan_jobs WHERE id = $1`, first, host)
	f.port(f.job("completed", 1, ""), host, 443, "closed", "")
	require.NoError(t, migrator.executeMigration(f.ctx, f.db.DB, "096_product_identity.sql"))
	// A preview database can already have published the incorrect seed.
	f.exec(`UPDATE schema_migrations SET name='095_product_identity' WHERE name='096_product_identity'`)
	f.exec(`INSERT INTO identity_runs(observation_id,revision,claims) SELECT id,'preview','[]'
		FROM identity_observations WHERE host_id=$1`, host)
	require.NoError(t, migrator.Up(f.ctx))

	report, err := NewIdentityRepository(f.db).Host(f.ctx, host, nil)
	require.NoError(t, err)
	assert.Empty(t, f.resolve(host).Identity.Software)
	assert.Empty(t, report.Findings)
	require.Len(t, report.History, 1, "no synthetic closure from a previous ownership period")
	assert.Equal(t, "open", report.History[0].State)
}

func TestIdentityCaptureFreshSeed(t *testing.T) {
	f := newRetentionFixture(t)
	migrator := applyMigrationsBefore(f.ctx, t, f.db, "096")
	host := f.host("192.0.2.14")
	f.exec(`UPDATE hosts SET os_source='confirmed', os_name='Ubuntu', os_version='22.04',
		os_detected_at=now() - interval '1 hour', os_details='{"name":"Debian","generation":"12"}' WHERE id=$1`, host)
	first, last := f.job("completed", 2, ""), f.job("completed", 1, "")
	f.port(first, host, 80, "open", "")
	f.port(first, host, 443, "open", "")
	f.port(last, host, 80, "filtered", "")
	f.port(last, host, 443, "closed", "")
	f.exec(`UPDATE port_scans SET protocol=NULL WHERE (port=80 AND job_id=$1) OR (port=443 AND job_id=$2)`,
		first, last)
	require.NoError(t, migrator.Up(f.ctx))

	report, err := NewIdentityRepository(f.db).Host(f.ctx, host, nil)
	require.NoError(t, err)
	require.Len(t, report.History, 1)
	assert.Equal(t, []identity.Evidence{{Signal: "os", Name: "Debian", Version: "12"}},
		report.History[0].Evidence)
	assert.Nil(t, f.resolve(host).Identity.OS.ProductID, "no known ownership period")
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
	details := JSONB(`{"name":"Debian","generation":"12","os_family":"Linux"}`)
	at := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	for _, seen := range []time.Time{at.Add(-40 * day * time.Hour), at} {
		name, version := "Debian", "12"
		stored, err := repo.UpdateDetectedOS(f.ctx, ip.String(), f.read(seen), &Host{
			ID: id, OSName: &name, OSVersion: &version, OSDetectedAt: &seen, OSDetails: details})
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
					OSDetails: JSONB(`{"name":"Debian","generation":"12","os_family":"Linux"}`),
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

func TestIdentityCaptureResetAfterPreview(t *testing.T) {
	f := newRetentionFixture(t)
	migrator := applyMigrationsBefore(f.ctx, t, f.db, "096")
	at := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	old, preview := f.host("192.0.2.23"), f.host("192.0.2.24")
	repo := NewHostRepository(f.db)
	// The historical schema has no decisions for SetManualOS to store.
	setOverride := func(id uuid.UUID, os ManualOS) {
		t.Helper()
		f.exec(setManualOSSQL, pq.Array([]uuid.UUID{id}), os.Family, os.Name, os.Version, "")
	}
	ubuntu := ManualOS{Family: "Linux", Name: "Ubuntu", Version: "22.04"}
	f.exec(`UPDATE hosts SET os_family='Linux', os_name='Debian', os_version='12', os_detected_at=$1,
		os_details='{"name":"Debian","generation":"12","os_family":"Linux"}' WHERE id IN ($2,$3)`, at, old, preview)
	setOverride(old, ubuntu)
	require.NoError(t, migrator.executeMigration(f.ctx, f.db.DB, "096_product_identity.sql"))
	require.Zero(t, f.count(`SELECT COUNT(*) FROM identity_observations WHERE host_id=$1`, old))
	setOverride(preview, ubuntu)
	// Preview users may have changed their selection more than once.
	// Clearing the last one must not bring back an earlier selection.
	setOverride(preview, ManualOS{Family: "Linux", Name: "RouterOS", Version: "7"})
	require.Equal(t, 1, f.count(`SELECT COUNT(*) FROM identity_observations
		WHERE host_id=$1 AND state='' AND evidence->0->>'name'='Ubuntu'`, preview))
	f.exec(`INSERT INTO identity_runs(observation_id,revision,claims)
		SELECT id,'preview','[]' FROM identity_observations WHERE host_id=$1`, preview)
	require.NoError(t, migrator.Up(f.ctx))

	for _, id := range []uuid.UUID{old, preview} {
		host, err := repo.SetManualOS(f.ctx, id, nil)
		require.NoError(t, err)
		// The preview observation has no address period. It stays in the old
		// report, but cannot restore the host's OS without a new scan.
		assert.Nil(t, host.OSName)
		assert.Nil(t, host.OSSource)
		report, err := NewIdentityRepository(f.db).Host(f.ctx, id, nil)
		require.NoError(t, err)
		assert.NotEmpty(t, report.History)
		assert.Nil(t, f.resolve(id).Identity.OS.ProductID)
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
