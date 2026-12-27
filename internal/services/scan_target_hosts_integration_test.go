//go:build integration

package services

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/scanning"
)

func TestQueuedHostOwnershipAfterRestart(t *testing.T) {
	database, closeDB := setupTestDB(t)
	t.Cleanup(closeDB)
	ctx := context.Background()
	repo := db.NewScanRepository(database)
	seed := uuid.New()
	addr := func(n int) string { return fmt.Sprintf("127.%d.%d.%d", seed[0], seed[1], n) }
	insert := func(ip string) uuid.UUID {
		id := uuid.New()
		_, err := database.ExecContext(ctx, "INSERT INTO hosts (id,ip_address,status) VALUES ($1,$2,'up')", id, ip)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", id)
			require.NoError(t, err)
		})
		return id
	}
	moved, vacated := insert(addr(1)), insert(addr(2))
	gone, deleted, held := insert(addr(3)), insert(addr(4)), insert(addr(5))
	plain, cidr := insert(addr(6)), insert(addr(7))
	ids := map[string]uuid.UUID{addr(1): moved, addr(2): vacated, addr(3): gone, addr(4): deleted, addr(5): held}
	// Queue on a full dispatcher. A fresh dispatcher must recover the selection
	// from the database, even if ownership changes after it builds the job.
	queue := func(targets []string, owners map[string]uuid.UUID) *db.Scan {
		scan, err := NewScanService(repo, slog.Default()).CreateScan(ctx, db.CreateScanInput{
			Name: "Selected hosts", Targets: targets, TargetHostIDs: owners, ScanType: "connect", Ports: "1",
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := database.ExecContext(ctx, "DELETE FROM scan_jobs WHERE id=$1", scan.ID)
			require.NoError(t, err)
		})
		_, err = NewScanDispatcher(repo, &fakeJobQueue{}, database, slog.Default()).Enqueue(ctx, scan.ID)
		require.NoError(t, err)
		stored, err := repo.GetScan(ctx, scan.ID)
		require.NoError(t, err)
		require.Equal(t, owners, stored.TargetHostIDs)
		return stored
	}
	mixed := queue([]string{addr(1), addr(2), addr(3), addr(4), addr(5), addr(6), addr(7) + "/32"}, ids)
	rejected := queue([]string{addr(2), "missing.invalid"}, map[string]uuid.UUID{addr(2): vacated})
	single := queue([]string{addr(2)}, map[string]uuid.UUID{addr(2): vacated})
	d := NewScanDispatcher(repo, &fakeJobQueue{}, database, slog.Default())
	var sent []string
	d.WithRunner(func(ctx context.Context, cfg *scanning.ScanConfig, database *db.DB) (*scanning.ScanResult, error) {
		result, err := scanning.RunScanWithContext(ctx, cfg, database)
		sent = cfg.Targets
		return result, err
	})
	mixedJob, singleJob := d.buildJob(mixed), d.buildJob(single)
	_, err := database.ExecContext(ctx, "UPDATE hosts SET ip_address=$1 WHERE id=$2", addr(8), moved)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "UPDATE hosts SET ip_vacated=true WHERE id=$1", vacated)
	require.NoError(t, err)
	insert(addr(2))
	_, err = database.ExecContext(ctx, "UPDATE hosts SET status='gone' WHERE id=$1", gone)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, "DELETE FROM hosts WHERE id=$1", deleted)
	require.NoError(t, err)

	// With real nmap, verify which hosts reached enrichment and let it finish
	// before removing the test hosts and closing the database.
	enriched := make(chan []uuid.UUID, 1)
	useRealNmap := os.Getenv(nmapexec.RealNmapEnv) == "1"
	if useRealNmap {
		scanning.SetPostScanHook(func(source *db.DB, hosts []uuid.UUID) {
			if source == database {
				enriched <- hosts
			}
		})
		t.Cleanup(func() { scanning.SetPostScanHook(nil) })
	} else {
		nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
			run := &nmap.Run{}
			run.Stats.Hosts.Total = 3
			run.Stats.Hosts.Down = run.Stats.Hosts.Total
			return run, nil, nil
		})
	}
	require.NoError(t, mixedJob.Execute(ctx))
	if useRealNmap {
		select {
		case hosts := <-enriched:
			require.ElementsMatch(t, []uuid.UUID{held, plain, cidr}, hosts)
		case <-time.After(30 * time.Second):
			t.Fatal("timed out waiting for post-scan enrichment")
		}
	}
	require.Equal(t, []string{addr(5), addr(6), addr(7) + "/32"}, sent)
	stored, err := repo.GetScan(ctx, mixed.ID)
	require.NoError(t, err)
	require.Equal(t, 4, stored.SkippedTargetCount)
	require.Len(t, stored.SkippedTargets, 4)
	for i, target := range stored.SkippedTargets {
		require.Equal(t, addr(i+1), target.Target)
		require.Contains(t, target.Reason, "selected host")
	}
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		return nil, nil, &nmapexec.NoTargetsError{
			Skipped: nmapexec.SkippedTargets([]string{`Failed to resolve "missing.invalid".`}),
		}
	})
	var noTargets *nmapexec.NoTargetsError
	require.ErrorAs(t, d.buildJob(rejected).Execute(ctx), &noTargets)
	require.Equal(t, 2, noTargets.Skipped.Total)
	require.Equal(t, []string{"missing.invalid"}, sent)
	rejectedScan, err := repo.GetScan(ctx, rejected.ID)
	require.NoError(t, err)
	require.NotNil(t, rejectedScan.ErrorMessage)
	require.Contains(t, *rejectedScan.ErrorMessage, "missing.invalid (host name does not resolve)")
	require.Contains(t, *rejectedScan.ErrorMessage, addr(2)+" (selected host")
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		t.Fatal("nmap called for a vacated address")
		return nil, nil, nil
	})
	require.Error(t, singleJob.Execute(ctx))
	failed, err := repo.GetScan(ctx, single.ID)
	require.NoError(t, err)
	require.NotNil(t, failed.ErrorMessage)
	require.Contains(t, *failed.ErrorMessage, addr(2)+" (selected host")
}

func TestIPv6RefusalCreatesNoJob(t *testing.T) {
	database, closeDB := setupTestDB(t)
	t.Cleanup(closeDB)
	repo := db.NewScanRepository(database)
	svc := NewScanService(repo, slog.Default())
	in := validCreateInput()
	in.Name = uuid.NewString()
	for _, target := range []string{"2001:db8::1", "[2001:db8::1]", "2001:db8::/120", "::ffff:192.0.2.1"} {
		for _, targets := range [][]string{{target}, {"192.0.2.1", target}} {
			in.Targets = targets
			_, err := svc.CreateScan(t.Context(), in)
			require.ErrorContains(t, err, "IPv6 targets are not supported")
			require.ErrorContains(t, err, target)
		}
	}
	_, count, err := repo.ListScans(t.Context(), db.ScanFilters{Search: in.Name}, 0, 1)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestStoredIPv6JobFails(t *testing.T) {
	database, closeDB := setupTestDB(t)
	t.Cleanup(closeDB)
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		t.Fatal("stored IPv6 targets reached nmap")
		return nil, nil, nil
	})
	repo := db.NewScanRepository(database)
	input := validCreateInput()
	input.Targets = []string{"192.0.2.1", "2001:db8::1"}
	scan, err := repo.CreateScan(t.Context(), input)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, repo.DeleteScan(context.Background(), scan.ID)) })
	q := &fakeJobQueue{capacity: 1}
	dispatcher := NewScanDispatcher(repo, q, database, slog.Default())
	_, err = dispatcher.Enqueue(t.Context(), scan.ID)
	require.NoError(t, err)
	require.ErrorContains(t, q.runNext(t), "IPv6 targets are not supported")
	stored, err := repo.GetScan(t.Context(), scan.ID)
	require.NoError(t, err)
	require.Equal(t, db.ScanJobStatusFailed, stored.Status)
	require.Equal(t, input.Targets, stored.Targets)
	require.NotNil(t, stored.ErrorMessage)
	require.Contains(t, *stored.ErrorMessage, `IPv6 targets are not supported: "2001:db8::1"`)
}
