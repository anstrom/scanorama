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

func TestMergeHosts_SupportHistory(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	target, source := f.host("192.0.2.121"), f.host("192.0.2.122")
	repo := NewIdentityRepository(f.db)
	repo.Policy.SnapshotMaxAge = 100 * 365 * 24 * time.Hour
	for _, id := range []uuid.UUID{target, source} {
		d := hardwareChoice("")
		d.Target.ProductID = "apple-iphone-6"
		f.choose(id, d)
		report, err := repo.Host(f.ctx, id, nil)
		require.NoError(t, err)
		require.Len(t, report.Findings, 1)
	}
	_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
	require.NoError(t, err)
	got, err := repo.Host(f.ctx, target, nil)
	require.NoError(t, err)
	require.Len(t, got.Findings, 1)
	finding := got.Findings[0]
	assert.Equal(t, target.String(), finding.Subject.HostID)
	require.Len(t, finding.Events, 2)
	assert.NotEqual(t, finding.Events[0].DecisionIDs, finding.Events[1].DecisionIDs)
}

func TestMergeHosts_DisputedSupportHistory(t *testing.T) {
	f := newMergeFixture(t)
	repo := NewIdentityRepository(f.db)
	repo.Policy.SnapshotMaxAge = 100 * 365 * 24 * time.Hour
	for _, tc := range []struct {
		name                              string
		readBefore, readAfter, rejectBoth bool
		want                              string
		events                            int
	}{
		{name: "open before withdrawal", readBefore: true, want: "needs-review", events: 4},
		{name: "open after withdrawal", readAfter: true, want: "needs-review", events: 4},
		{name: "only withdrawal evaluated", want: "needs-review", events: 3},
		{name: "both withdrawn", readBefore: true, rejectBoth: true, want: "withdrawn", events: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.mergeDirections(t, "", "", func(t *testing.T, m mergePair) {
				read := func(id uuid.UUID) identity.Finding {
					t.Helper()
					report, err := repo.Host(f.ctx, id, nil)
					require.NoError(t, err)
					require.Len(t, report.Findings, 1)
					return report.Findings[0]
				}
				choice := hardwareChoice("")
				choice.Target.ProductID = "apple-iphone-6"
				a, b := f.choose(m.a, choice), f.choose(m.b, choice)
				reject := func(id uuid.UUID, decision string) {
					t.Helper()
					rejection := choice
					rejection.Action, rejection.Supersedes = identity.ActionReject, []string{decision}
					f.choose(id, rejection)
					require.Equal(t, "withdrawn", read(id).State)
				}
				if tc.readBefore {
					require.Equal(t, "open", read(m.a).State)
				}
				require.Equal(t, "open", read(m.b).State)
				reject(m.b, b.ID)
				if tc.readAfter {
					require.Equal(t, "open", read(m.a).State)
				}
				if tc.rejectBoth {
					reject(m.a, a.ID)
				}
				f.merge(t, m.target, m.source)
				if !tc.rejectBoth {
					require.Equal(t, identity.AnswerDisputed, f.resolve(m.target).Identity.Hardware.State)
				}
				got := read(m.target)
				require.Equal(t, tc.want, got.State)
				require.Len(t, got.Events, tc.events)
				again := read(m.target)
				assert.Equal(t, got.State, again.State)
				assert.Equal(t, got.Events, again.Events)
			})
		})
	}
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
				o := &got.History[i]
				if o.Source == "host-os" {
					osAddresses = append(osAddresses, o.Subject.Address)
				}
			}
			assert.Equal(t, []string{sourceIP}, osAddresses)
			f := &retentionFixture{t: t, ctx: ctx, db: database}
			software := f.resolve(target).Identity.Software
			require.Len(t, software, 1)
			assert.Equal(t, tc.active, software[0].Scope.Address)
			assert.Equal(t, identity.AnswerAccepted, software[0].State)
			assert.Len(t, got.History, 4)
		})
	}
}

func TestMergeHosts_IdentityPortClosures(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.126"
	target, source := f.host("192.0.2.125"), f.host(ip)
	f.exec(`UPDATE hosts SET ip_vacated = true WHERE id = $1`, target)
	f.exec(`UPDATE address_periods SET changed_at=now()-interval '4 hours' WHERE ip_address=$1`, ip)
	f.listener(source, 443, "closed", time.Now().Add(-2*time.Hour))
	_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
	require.NoError(t, err)

	// A late report must not reopen the listener closed by the source.
	_, err = NewIdentityRepository(f.db).Host(f.ctx, target, &identity.Observation{
		Subject:    identity.Subject{Address: ip, Transport: "tcp", Port: 443},
		ObservedAt: time.Now().Add(-3 * time.Hour), State: "open",
		Evidence: []identity.Evidence{{Signal: "service", Name: "GitLab"}},
	})
	require.NoError(t, err)
	assert.Empty(t, f.resolve(target).Identity.Software)
}

func TestMergeHosts_FindingFailureRollsBack(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	target, source := f.host("192.0.2.127"), f.host("192.0.2.128")
	f.detectedOS(source, "Ubuntu")
	f.exec(`INSERT INTO identity_findings (host_id, findings) VALUES ($1, '{}')`, source)
	_, err := NewHostRepository(f.db).MergeHosts(f.ctx, target, source)
	require.Error(t, err)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM identity_observations WHERE host_id = $1`, source))
	assert.Zero(t, f.count(`SELECT count(*) FROM identity_observations WHERE host_id = $1`, target))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM identity_findings WHERE host_id = $1`, source))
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
