//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/osfamily"
)

func TestMergeHosts_IdentityReviews(t *testing.T) {
	ctx := t.Context()
	database := newHostScratchDB(t)
	target, source := uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, status)
		VALUES ($1, '192.0.2.121', 'up'), ($2, '192.0.2.122', 'up')`, target, source)
	require.NoError(t, err)
	repo := NewIdentityRepository(database)
	repo.Policy.SnapshotMaxAge = 100 * 365 * 24 * time.Hour
	review := func(id uuid.UUID, actor string) *IdentityReport {
		report, err := repo.Host(ctx, id, &IdentityChange{
			Actor: actor, Manual: &identity.Evidence{Name: "gitlab", Version: "17.8.2"},
		})
		require.NoError(t, err)
		require.Len(t, report.Decisions, 2)
		require.Len(t, report.Findings, 1)
		return report
	}
	first := review(target, "alice")
	second := review(source, "bob")
	_, err = NewHostRepository(database).MergeHosts(ctx, target, source)
	require.NoError(t, err)

	got, err := repo.Host(ctx, target, nil)
	require.NoError(t, err)
	assert.Equal(t, append(first.Decisions, second.Decisions...), got.Decisions)
	require.Len(t, got.History, 3)
	for i := range got.History {
		record := &got.History[i]
		assert.Equal(t, target.String(), record.Observation.Subject.HostID)
		if record.Observation.State == "retired" {
			assert.Equal(t, "192.0.2.122", record.Observation.Subject.Address)
			continue
		}
		require.Len(t, record.Claims, 1)
		assert.Equal(t, target.String(), record.Claims[0].Subject.HostID)
	}
	require.Len(t, got.Current, 1)
	assert.Equal(t, second.Current[0].ID, got.Current[0].ID)
	assert.Equal(t, second.Current[0].DecisionIDs, got.Current[0].DecisionIDs)
	require.Len(t, got.Findings, 1)
	assert.Equal(t, target.String(), got.Findings[0].Subject.HostID)
	assert.Equal(t, first.Findings[0].ID, got.Findings[0].ID)
	assert.Equal(t, append(first.Findings[0].Events, second.Findings[0].Events...), got.Findings[0].Events)
}

func TestMergeHosts_IdentityAddresses(t *testing.T) {
	const targetIP, sourceIP = "192.0.2.123", "192.0.2.124"
	for _, tc := range []struct{ status, active, retired string }{
		{"up", targetIP, sourceIP},
		{"down", sourceIP, targetIP},
	} {
		t.Run(tc.status, func(t *testing.T) {
			ctx := t.Context()
			database := newHostScratchDB(t)
			target, source := uuid.New(), uuid.New()
			_, err := database.ExecContext(ctx, `
				INSERT INTO hosts (id, ip_address, status, last_seen)
				VALUES ($1, $2, $3, now() - interval '2 hours'), ($4, $5, 'up', now())`,
				target, targetIP, tc.status, source, sourceIP)
			require.NoError(t, err)
			(&retentionFixture{t: t, ctx: ctx, db: database}).detectedOS(source, "RouterOS")
			job, err := NewScanRepository(database).CreateScan(ctx, CreateScanInput{
				Name: "identity-merge", Targets: []string{targetIP, sourceIP}, ScanType: "connect", Ports: "443",
			})
			require.NoError(t, err)
			// A collision on job, port and protocol drops one raw scan. Both
			// observations and their original addresses must survive the merge.
			_, err = database.ExecContext(ctx, `
				INSERT INTO port_scans (job_id, host_id, port, protocol, state, service_product, scanned_at)
				VALUES ($1, $2, 443, 'tcp', 'open', 'GitLab', now() - interval '1 hour'),
				       ($1, $3, 443, 'tcp', 'open', 'GitLab', now() - interval '1 hour')`, job.ID, target, source)
			require.NoError(t, err)
			_, err = database.ExecContext(ctx, `
				UPDATE port_scans s
				SET state = s.state, origin =
				    ROW(h.ip_address, h.mac_address, s.scanned_at, address_period(h.ip_address))::evidence_origin
				FROM hosts h WHERE h.id = s.host_id`)
			require.NoError(t, err)
			repo := NewIdentityRepository(database)
			_, err = repo.Host(ctx, source, nil)
			require.NoError(t, err)
			_, err = NewHostRepository(database).MergeHosts(ctx, target, source)
			require.NoError(t, err)
			got, err := repo.Host(ctx, target, nil)
			require.NoError(t, err)
			var osAddresses []string
			for i := range got.History {
				o := &got.History[i].Observation
				if o.Source == "host-os" {
					osAddresses = append(osAddresses, o.Subject.Address)
				}
			}
			assert.Equal(t, []string{sourceIP}, osAddresses)
			listeners := make(map[string]string)
			for i := range got.Current {
				c := &got.Current[i]
				if c.Subject.Port != 0 {
					assert.Equal(t, target.String(), c.Subject.HostID)
					listeners[c.Subject.Address] = c.State
				}
			}
			assert.Equal(t, map[string]string{tc.active: "accepted", tc.retired: "closed"}, listeners)
		})
	}
}

func TestMergeHosts_IdentityPortClosures(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.126"
	target, source := f.host("192.0.2.125"), f.host(ip)
	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, target)
	// The source owns the address today, but both records have seen it.
	f.exec(`INSERT INTO identity_port_closures (host_id, address, port, transport, observed_at)
		VALUES ($1, $3, 443, 'tcp', now() - interval '4 hours'),
		       ($2, $3, 443, 'tcp', now() - interval '2 hours')`, target, source, ip)
	_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
	require.NoError(t, err)

	// A late report must not reopen the listener closed by the source.
	report, err := NewIdentityRepository(f.db).Host(f.ctx, target, &IdentityChange{Import: &identity.Observation{
		Subject:    identity.Subject{Address: ip, Transport: "tcp", Port: 443},
		ObservedAt: time.Now().Add(-3 * time.Hour), State: "open",
		Evidence: []identity.Evidence{{Signal: "service", Name: "GitLab"}},
	}})
	require.NoError(t, err)
	require.Len(t, report.Current, 1)
	assert.Equal(t, "closed", report.Current[0].State)
}

func TestMergeHosts_IdentityReviewFailureRollsBack(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	target, source := f.host("192.0.2.127"), f.host("192.0.2.128")
	f.detectedOS(source, "Ubuntu")
	f.exec(`INSERT INTO identity_reviews (host_id, decisions) VALUES ($1, '{}')`, source)
	_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
	require.Error(t, err)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM identity_observations WHERE host_id = $1`, source))
	assert.Zero(t, f.count(`SELECT count(*) FROM identity_observations WHERE host_id = $1`, target))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM identity_reviews WHERE host_id = $1`, source))
}

func TestMergeHosts_OperatingSystems(t *testing.T) {
	f := newMergeFixture(t)
	p := &precedence{f.retentionFixture, f.hosts, NewIdentityRepository(f.db)}
	for _, name := range []string{"detections", "confirmed and manual"} {
		t.Run(name, func(t *testing.T) {
			f.mergeDirections(t, mergeRoleUp, mergeRoleStale, func(t *testing.T, m mergePair) {
				at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
				require.True(t, p.detect(m.a, detection{Family: osfamily.Linux, Name: "Ubuntu", At: at}))
				later := at.Add(time.Minute)
				require.True(t, p.detect(m.b, detection{Family: osfamily.Linux, Name: "Debian", At: later}))
				if name == "confirmed and manual" {
					_, err := f.hosts.ConfirmOS(f.ctx, m.a, SeenOS{Family: osfamily.Linux, Name: "Ubuntu"})
					require.NoError(t, err)
					p.pin(m.b, &ManualOS{Family: osfamily.Linux, Name: "Debian", Reason: "label"})
				}

				const reports = `SELECT (to_jsonb(o) - 'host_id')::text FROM identity_observations o
					WHERE source = 'host-os' ORDER BY id`
				before := f.texts(t, reports)
				require.Len(t, before, 2)
				f.merge(t, m.target, m.source)
				assert.Equal(t, before, f.texts(t, reports))
				if name == "confirmed and manual" {
					live, err := NewDecisionRepository(f.db).Live(f.ctx, []uuid.UUID{m.target})
					require.NoError(t, err)
					require.Len(t, live[m.target], 2)
					assert.True(t, live[m.target][0].Confirmed)
					assert.Equal(t, "label", live[m.target][1].Reason)
					p.pin(m.target, nil)
				}
				host, err := f.hosts.GetHost(f.ctx, m.target)
				require.NoError(t, err)
				assert.Equal(t, new("Ubuntu"), host.OSName)
				require.NotNil(t, host.OSDetectedAt)
				assert.True(t, host.OSDetectedAt.Equal(at))
			})
		})
	}
}
