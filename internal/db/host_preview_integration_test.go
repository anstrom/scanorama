//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
)

func TestHostDecisionPreview(t *testing.T) {
	for _, action := range []string{"merge", MACConflictActionSameHost, MACConflictActionNewHost} {
		t.Run(action, func(t *testing.T) {
			f := newMigratedRetentionFixture(t)
			hosts := NewHostRepository(f.db)
			repo := NewIdentityRepository(f.db)
			catalog, err := repo.supportCatalog(f.ctx)
			require.NoError(t, err)
			a := f.host("192.0.2.17")
			f.exec(`UPDATE hosts SET mac_address='02:00:00:00:00:01', vendor='Old adapter',
				tags='{blue}', notes='first', status='down', last_seen=NOW()-INTERVAL '1 day' WHERE id=$1`, a)
			const mac = "02:00:00:00:00:02"
			f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac,vendor,mac_source)
				VALUES ($1,$2,'New adapter','arp_router')`, a, mac)
			req := HostDecision{Action: action, MAC: mac}
			if action == "merge" {
				b := f.host("192.0.2.18")
				f.exec(`UPDATE hosts SET mac_address=$2, vendor='New adapter', tags='{green}',
					notes='second', last_seen=NOW(), device_type='printer', device_type_source='manual'
					WHERE id=$1`, b, mac)
				req = HostDecision{Action: action, SourceHostID: &b}
			}
			before := inventorySnapshot(f)
			preview, err := repo.PreviewHostDecision(f.ctx, a, req, catalog)
			require.NoError(t, err)
			require.Equal(t, before, inventorySnapshot(f))
			require.Equal(t, "Old adapter", preview.Current.Vendor)
			require.Equal(t, 1, preview.Current.PendingMACConflicts)
			require.Equal(t, "New adapter", preview.Result.Vendor)
			require.Equal(t, mac, preview.Result.MAC)
			require.Zero(t, preview.Result.PendingMACConflicts)
			resultID := a
			if action == "merge" {
				require.Equal(t, "192.0.2.18", preview.Duplicate.IPAddress)
				require.Equal(t, preview.Duplicate.IPAddress, preview.Result.IPAddress)
				require.Equal(t, "first\n\nsecond", preview.Result.Notes)
				require.Equal(t, []string{"blue", "green"}, preview.Result.Tags)
				_, err = hosts.MergeHosts(f.ctx, a, *req.SourceHostID)
				require.NoError(t, err)
			} else {
				require.Equal(t, mac, preview.Report.ReportedMAC)
				result, err := hosts.ResolveHostMACConflict(f.ctx, a, mac, action)
				require.NoError(t, err)
				if result.NewHostID != nil {
					require.True(t, preview.Vacated.IPVacated)
					require.Equal(t, HostStatusGone, preview.Vacated.Status)
					require.Empty(t, preview.Result.Tags)
					resultID = *result.NewHostID
				}
			}
			require.NoError(t, hosts.RefreshDeviceType(f.ctx, resultID))
			checkPreviewResult(t, repo, catalog, resultID, preview.Result)
		})
	}
}

func inventorySnapshot(f *retentionFixture) string {
	f.t.Helper()
	var snapshot string
	require.NoError(f.t, f.db.GetContext(f.ctx, &snapshot, `SELECT jsonb_build_array(
		(SELECT jsonb_agg(h ORDER BY h.id) FROM hosts h),
		(SELECT jsonb_agg(c) FROM host_mac_conflicts c),
		(SELECT jsonb_agg(m) FROM host_known_macs m),
		(SELECT jsonb_agg(i) FROM host_ip_history i),
		(SELECT jsonb_agg(e ORDER BY e.id) FROM host_status_events e))::text`))
	return snapshot
}

func checkPreviewResult(t *testing.T, r *IdentityRepository, catalog SupportCatalog, id uuid.UUID, want *PreviewHost) {
	t.Helper()
	tx, err := r.database.BeginTx(t.Context())
	require.NoError(t, err)
	defer rollbackTx(tx)
	got, err := r.previewHosts(t.Context(), tx, []uuid.UUID{id}, catalog, time.Now())
	require.NoError(t, err)
	require.Equal(t, want, got[id])
}

func TestHostDecisionPreviewResolvesBothChoices(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewIdentityRepository(f.db)
	catalog, err := repo.supportCatalog(f.ctx)
	require.NoError(t, err)
	a, b := f.host("192.0.2.7"), f.host("192.0.2.8")
	store := NewDecisionRepository(f.db)
	for id, label := range map[uuid.UUID]string{a: "Lab Panel", b: "Lab Console"} {
		choice, err := identity.CheckDecision(hardwareChoice(label), catalog.Products)
		require.NoError(t, err)
		_, err = store.Decide(f.ctx, id, choice)
		require.NoError(t, err)
	}
	preview, err := repo.PreviewHostDecision(f.ctx, a, HostDecision{Action: "merge", SourceHostID: &b}, catalog)
	require.NoError(t, err)
	require.Equal(t, "Lab Panel", *preview.Current.Identity.Hardware.Label)
	require.Equal(t, "Lab Console", *preview.Duplicate.Identity.Hardware.Label)
	require.Equal(t, identity.AnswerDisputed, preview.Result.Identity.Hardware.State)
	require.Len(t, preview.Result.Identity.Hardware.Choices, 2)
	live, err := store.Live(f.ctx, []uuid.UUID{a, b})
	require.NoError(t, err)
	require.Len(t, live[a], 1)
	require.Len(t, live[b], 1)
}

func TestHostDecisionPreviewRefusesConflictAndBusyHost(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewIdentityRepository(f.db)
	catalog, err := repo.supportCatalog(f.ctx)
	require.NoError(t, err)
	a, b := f.host("192.0.2.1"), f.host("192.0.2.2")
	req := HostDecision{Action: MACConflictActionNewHost, MAC: "02:00:00:00:00:12"}
	f.exec(`UPDATE hosts SET mac_address=$2 WHERE id=$1`, b, req.MAC)
	f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac) VALUES($1,$2)`, a, req.MAC)
	_, err = repo.PreviewHostDecision(f.ctx, a, req, catalog)
	require.True(t, apierrors.IsConflict(err), "%v", err)
	tx, err := f.db.BeginTx(f.ctx)
	require.NoError(t, err)
	defer rollbackTx(tx)
	_, err = tx.ExecContext(f.ctx, "SELECT FROM hosts WHERE id=$1 FOR UPDATE", a)
	require.NoError(t, err)
	start := time.Now()
	_, err = repo.PreviewHostDecision(f.ctx, a, HostDecision{Action: "merge", SourceHostID: &b}, catalog)
	require.ErrorIs(t, err, ErrPreviewBusy)
	require.Less(t, time.Since(start), 2*time.Second)
}

func TestHostDecisionPreviewChangedBeforeLock(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewIdentityRepository(f.db)
	catalog, err := repo.supportCatalog(f.ctx)
	require.NoError(t, err)
	a, b := f.host(mergeIPA), f.host(mergeIPB)
	choice, err := identity.CheckDecision(hardwareChoice("Lab panel"), catalog.Products)
	require.NoError(t, err)
	_, err = NewDecisionRepository(f.db).Decide(f.ctx, a, choice)
	require.NoError(t, err)

	// Visibility is checked after the snapshot read and before mergeHostsTx.
	// Commit a concurrent edit on the other connection in that interval.
	catalog.Hidden = func(identity.OperatorDecision) bool {
		f.exec("UPDATE hosts SET notes='edited' WHERE id=$1", a)
		return false
	}
	_, err = repo.PreviewHostDecision(f.ctx, a, HostDecision{Action: "merge", SourceHostID: &b}, catalog)
	require.ErrorIs(t, err, ErrPreviewBusy)
	require.Equal(t, 1, f.count("SELECT count(*) FROM hosts WHERE id=$1 AND notes='edited'", a))
	require.Equal(t, 2, f.count("SELECT count(*) FROM hosts"))
}

func TestHostDecisionPreviewDeadline(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewIdentityRepository(f.db)
	catalog, err := repo.supportCatalog(f.ctx)
	require.NoError(t, err)
	a, b := f.host(mergeIPA), f.host(mergeIPB)
	f.exec(`CREATE FUNCTION delay_delete() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_sleep(5); RETURN OLD; END $$`)
	f.exec(`CREATE TRIGGER delay_delete BEFORE DELETE ON hosts FOR EACH ROW EXECUTE FUNCTION delay_delete()`)
	before := inventorySnapshot(f)
	ctx, cancel := context.WithTimeout(f.ctx, 300*time.Millisecond)
	defer cancel()
	_, err = repo.PreviewHostDecision(ctx, a, HostDecision{Action: "merge", SourceHostID: &b}, catalog)
	require.ErrorIs(t, err, ErrPreviewTimeout)
	require.Equal(t, before, inventorySnapshot(f))
}
