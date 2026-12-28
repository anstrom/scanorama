//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func TestIdentityCaptureLateReportAfterRetention(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	const ip = "192.0.2.12"
	host := f.host(ip)
	// Results can arrive out of order. The retained state no longer tells
	// us the listener closed, and no product was known during the scans.
	for _, age := range []int{3 * day, 5 * day} {
		job := f.job("completed", age, "")
		f.exec(`INSERT INTO port_scans (job_id, host_id, port, state, scanned_at)
			SELECT j.id, $2, p, 'closed', j.started_at FROM scan_jobs j, generate_series(1, 512) p
			WHERE j.id = $1`, job, host)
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
	report, err = repo.Host(f.ctx, host, &IdentityChange{Import: &o})
	require.NoError(t, err)
	require.Len(t, report.Current, 1)
	assert.Equal(t, "closed", report.Current[0].State)
	assert.Empty(t, report.Findings)
	require.Len(t, report.History, 2)
	assert.Equal(t, "port-scan", report.History[1].Observation.Source)
	assert.Empty(t, report.History[1].Observation.Subject.VirtualHost)
	assert.Equal(t, 512, f.count(`SELECT COUNT(*) FROM identity_port_closures`))

	again, err := repo.Host(f.ctx, host, nil)
	require.NoError(t, err)
	assert.Equal(t, report.History, again.History)
	o.ObservedAt = time.Now().Add(-time.Hour)
	report, err = repo.Host(f.ctx, host, &IdentityChange{Import: &o})
	require.NoError(t, err)
	require.Len(t, report.Current, 1)
	assert.Equal(t, "accepted", report.Current[0].State)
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
	require.Len(t, report.Current, 1)
	assert.Equal(t, "gitlab", report.Current[0].Product)
	assert.Equal(t, "closed", report.Current[0].State)
	assert.Empty(t, report.Findings)
	require.Len(t, report.History, 3)
	assert.Equal(t, "preview", report.History[0].Revision)
	assert.Equal(t, report.History[0].Observation.ID, report.Current[0].ObservationID)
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
		report.History[0].Observation.Evidence)
	require.Len(t, report.Current, 1)
	assert.Equal(t, "debian", report.Current[0].Product)
}

func TestIdentityCapturePinnedOS(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	for _, source := range []string{"manual", "confirmed"} {
		t.Run(source, func(t *testing.T) {
			host, ip := seedScanHost(t, f.db, HostStatusUp, true)
			f.exec(`UPDATE hosts SET os_source=$2, os_name='Ubuntu', os_version='22.04' WHERE id=$1`, host, source)
			repo := NewHostRepository(f.db)
			name, version, at := "Debian", "12", time.Now().Add(-time.Hour).Truncate(time.Microsecond)
			stored, err := repo.UpdateDetectedOS(f.ctx, ip.String(), EvidenceRead{}, &Host{
				ID: host, OSName: &name, OSVersion: &version, OSDetectedAt: &at,
				OSDetails: JSONB(`{"name":"Debian","generation":"12"}`),
			})
			require.NoError(t, err)
			require.True(t, stored)
			// An update without details keeps the old JSON. Neither the
			// old detection nor the user's choice is fresh evidence.
			later := at.Add(time.Minute)
			stored, err = repo.UpdateDetectedOS(f.ctx, ip.String(), EvidenceRead{},
				&Host{ID: host, OSDetectedAt: &later})
			require.NoError(t, err)
			require.True(t, stored)
			report, err := NewIdentityRepository(f.db).Host(f.ctx, host, nil)
			require.NoError(t, err)
			require.Len(t, report.History, 2)
			detection := report.History[0].Observation
			assert.True(t, detection.ObservedAt.Equal(at))
			assert.Equal(t, []identity.Evidence{{Signal: "os", Name: name, Version: version}}, detection.Evidence)
			assert.Equal(t, []identity.Evidence{{Signal: "os", Name: "Ubuntu", Version: "22.04"}},
				report.History[1].Observation.Evidence)
		})
	}
}

func TestIdentityCaptureRepeatedPinnedDetection(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	repo := NewHostRepository(f.db)
	for _, path := range []string{"UpdateDetectedOS", "CreateOrUpdate"} {
		t.Run(path, func(t *testing.T) {
			id, ip := seedScanHost(t, f.db, HostStatusUp, true)
			_, err := repo.SetManualOS(f.ctx, id, &ManualOS{Family: "Linux", Name: "Ubuntu", Reason: "operator"})
			require.NoError(t, err)
			write := func(at time.Time, details JSONB) {
				t.Helper()
				name, version := "Debian", "12"
				report := &Host{ID: id, IPAddress: ip, Status: HostStatusUp,
					OSName: &name, OSVersion: &version, OSDetectedAt: &at, OSDetails: details}
				if path == "CreateOrUpdate" {
					require.NoError(t, repo.CreateOrUpdate(f.ctx, report))
					return
				}
				stored, err := repo.UpdateDetectedOS(f.ctx, ip.String(), EvidenceRead{}, report)
				require.NoError(t, err)
				require.True(t, stored)
			}
			details := JSONB(`{"name":"Debian","generation":"12","os_family":"Linux"}`)
			at := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
			write(at.Add(-40*day*time.Hour), details)
			write(at, details)
			write(at.Add(time.Minute), nil)
			report, err := NewIdentityRepository(f.db).Host(f.ctx, id, nil)
			require.NoError(t, err)
			require.Len(t, report.History, 3)
			latest := report.History[1].Observation
			assert.True(t, latest.ObservedAt.Equal(at))
			assert.Equal(t, []identity.Evidence{{Signal: "os", Name: "Debian", Version: "12"}}, latest.Evidence)
			_, err = repo.SetManualOS(f.ctx, id, nil)
			require.NoError(t, err)
			report, err = NewIdentityRepository(f.db).Host(f.ctx, id, nil)
			require.NoError(t, err)
			require.Len(t, report.Current, 1)
			assert.Equal(t, latest.ID, report.Current[0].ObservationID)
			assert.Equal(t, "accepted", report.Current[0].State)
		})
	}
}

func TestIdentityCaptureResetManualOS(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	repo := NewHostRepository(f.db)
	products := NewIdentityRepository(f.db)
	for _, initial := range []string{"Debian", ""} {
		t.Run("automatic="+initial, func(t *testing.T) {
			id, ip := seedScanHost(t, f.db, HostStatusUp, true)
			at := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
			if initial != "" {
				family, version := "Linux", "12"
				stored, err := repo.UpdateDetectedOS(f.ctx, ip.String(), EvidenceRead{}, &Host{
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
			require.Len(t, pinned.Current, 1)
			require.Equal(t, "ubuntu", pinned.Current[0].Product)

			_, err = repo.SetManualOS(f.ctx, id, nil)
			require.NoError(t, err)
			reset := read()
			require.Len(t, reset.Current, len(before.Current))
			require.Len(t, reset.History, len(pinned.History)+1)
			last := len(pinned.History) - 1
			require.Equal(t, "override", pinned.History[last].Observation.State)
			pinned.History[last].Observation.State = "withdrawn"
			assert.Equal(t, pinned.History, reset.History[:len(pinned.History)])
			if initial != "" {
				require.Len(t, reset.Current, 1)
				assert.Equal(t, before.Current[0].ID, reset.Current[0].ID)
				assert.Equal(t, "debian", reset.Current[0].Product)
				assert.True(t, reset.Current[0].ObservedAt.Equal(at))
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
	// Seed the historical schema without SetManualOS's read of the current
	// host columns. Exercise that read after the upgrade below.
	setOverride := func(id uuid.UUID, os ManualOS) {
		t.Helper()
		n, err := repo.BulkSetOS(f.ctx, []uuid.UUID{id}, &os)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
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
		require.NotNil(t, host.OSName)
		assert.Equal(t, "Debian", *host.OSName)
		report, err := NewIdentityRepository(f.db).Host(f.ctx, id, nil)
		require.NoError(t, err)
		require.Len(t, report.Current, 1)
		assert.Equal(t, "debian", report.Current[0].Product)
		assert.Equal(t, "12", report.Current[0].Version)
		assert.True(t, report.Current[0].ObservedAt.Equal(at))
	}
	assert.Equal(t, 3, f.count(`SELECT COUNT(*) FROM identity_runs WHERE revision='preview'`))
}

func TestIdentityCaptureMergeAfterSourceReset(t *testing.T) {
	f := newRetentionFixture(t).migrate()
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
	report, err := NewIdentityRepository(f.db).Host(f.ctx, target, nil)
	require.NoError(t, err)
	require.Len(t, report.Current, 1)
	assert.Equal(t, "ubuntu", report.Current[0].Product)
}
