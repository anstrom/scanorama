//go:build integration

package discovery

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestImportReport_FailedHostLookup(t *testing.T) {
	ctx := t.Context()
	database := connectIntegrationDB(t)
	cidr, host := importNetwork(t, database)
	repo := db.NewDiscoveryRepository(database)
	require.NoError(t, repo.InsertDiscoveredHost(ctx,
		&db.DiscoveredHost{IPAddress: host(2), Status: db.HostStatusUp, Method: methodARP}))
	lastKnownBefore(t, database, cidr, time.Hour)

	// Hide status_changed_at on this connection only. PostgreSQL rejects
	// the lookup, but the job can still be started and finished.
	database.SetMaxOpenConns(1)
	_, err := database.ExecContext(ctx, `CREATE TEMP VIEW hosts AS
		SELECT id, ip_address, status, ip_vacated FROM public.hosts`)
	require.NoError(t, err)
	engine := NewEngine(database)
	observer := newRecordingObserver()
	engine.SetJobObserver(observer)
	stored := make(chan struct{}, 1)
	engine.SetResultsStoredHook(func() { stored <- struct{}{} })

	job, err := engine.ImportReport(ctx, ImportInput{
		Network: cidr, Method: methodARP, Report: sweepXML(time.Now().Add(-time.Minute), host(1)),
	})

	const reason = "could not check for newer host state, so no hosts were saved"
	assert.Nil(t, job)
	assert.EqualError(t, err, reason)
	finished := observer.waitFinished(t)
	assert.EqualError(t, finished.err, reason)
	assert.Equal(t, db.DiscoveryJobStatusFailed, finished.job.Status)
	failed, err := repo.GetDiscoveryJob(ctx, finished.job.ID)
	require.NoError(t, err)
	assert.Equal(t, db.DiscoveryJobStatusFailed, failed.Status)
	require.NotNil(t, failed.ErrorMessage)
	assert.Equal(t, reason, *failed.ErrorMessage)
	assert.NotNil(t, failed.CompletedAt)
	assert.Equal(t, 1, failed.HostsResponsive)
	assert.Zero(t, failed.HostsDiscovered)
	_, err = database.ExecContext(ctx, `DROP VIEW pg_temp.hosts`)
	require.NoError(t, err)
	var count int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT count(*) FROM hosts WHERE ip_address <<= $1::cidr`, cidr).Scan(&count))
	assert.Equal(t, 1, count)
	status, _, _, _ := hostRow(t, database, host(2))
	assert.Equal(t, db.HostStatusUp, status)
	select {
	case <-stored:
		t.Fatal("results hook ran after a failed lookup")
	case <-time.After(200 * time.Millisecond):
	}
}
