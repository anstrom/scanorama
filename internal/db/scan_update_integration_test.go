//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// createUpdatableScan stores a pending connect scan of port 22 and removes it
// when the test ends.
func createUpdatableScan(t *testing.T, database *DB) *Scan {
	t.Helper()
	scan, err := NewScanRepository(database).CreateScan(context.Background(), CreateScanInput{
		Name:     "update-" + uuid.NewString(),
		Targets:  []string{"192.0.2.60"},
		ScanType: "connect",
		Ports:    "22",
	})
	require.NoError(t, err)
	// Not DeleteScan, which refuses a running scan.
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM scan_jobs WHERE id = $1`, scan.ID)
	})
	return scan
}

// TestUpdateScan_StartedScanKeepsItsDefinition checks that what a scan does
// can be changed only before the scan starts, and its labels at any time.
func TestUpdateScan_StartedScanKeepsItsDefinition(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(database)

	ports, scanType, profile, detect := "1-100", "udp", "generic-default", true
	changes := map[string]UpdateScanInput{
		"ports":        {Ports: &ports},
		"scan type":    {ScanType: &scanType},
		"profile":      {ProfileID: &profile},
		"targets":      {Targets: []string{"192.0.2.61"}},
		"options":      {Options: map[string]string{"os_detection": "true"}},
		"new option":   {Options: map[string]string{"timing": "insane"}},
		"os detection": {OSDetection: &detect},
	}

	states := []struct {
		name    string
		reach   func(t *testing.T, id uuid.UUID)
		message string
	}{
		{"queued", func(t *testing.T, id uuid.UUID) {
			require.NoError(t, repo.QueueScan(ctx, id))
		}, "waiting for a worker"},
		{"running", func(t *testing.T, id uuid.UUID) {
			require.NoError(t, repo.StartScan(ctx, id))
		}, `"running"`},
		{"completed", func(t *testing.T, id uuid.UUID) {
			require.NoError(t, repo.StartScan(ctx, id))
			require.NoError(t, repo.CompleteScan(ctx, id))
		}, `"completed"`},
		{"failed", func(t *testing.T, id uuid.UUID) {
			require.NoError(t, repo.StartScan(ctx, id))
			require.NoError(t, repo.StopScan(ctx, id))
		}, `"failed"`},
	}

	for _, state := range states {
		t.Run(state.name, func(t *testing.T) {
			scan := createUpdatableScan(t, database)
			state.reach(t, scan.ID)

			for field, input := range changes {
				_, err := repo.UpdateScan(ctx, scan.ID, input)
				require.Error(t, err, field)
				assert.True(t, errors.IsConflict(err), "%s: %v", field, err)
				assert.Contains(t, err.Error(), state.message, field)
			}

			stored, err := repo.GetScan(ctx, scan.ID)
			require.NoError(t, err)
			assert.Equal(t, "22", stored.Ports)
			assert.Equal(t, "connect", stored.ScanType)
			assert.Nil(t, stored.ProfileID)

			name, description := "renamed", "after the start"
			renamed, err := repo.UpdateScan(ctx, scan.ID, UpdateScanInput{Name: &name, Description: &description})
			require.NoError(t, err)
			assert.Equal(t, name, renamed.Name)
			assert.Equal(t, description, renamed.Description)
		})
	}

	t.Run("pending", func(t *testing.T) {
		scan := createUpdatableScan(t, database)

		updated, err := repo.UpdateScan(ctx, scan.ID, UpdateScanInput{Ports: &ports, ScanType: &scanType})

		require.NoError(t, err)
		assert.Equal(t, ports, updated.Ports)
		assert.Equal(t, scanType, updated.ScanType)
	})
}

// TestUpdateScan_ResendingStoredValuesIsNotAChange checks that a client may
// send back what a finished scan already holds, and that only a value that
// differs refuses the update (#1903).
func TestUpdateScan_ResendingStoredValuesIsNotAChange(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(database)
	scan := createUpdatableScan(t, database)
	require.NoError(t, repo.StartScan(ctx, scan.ID))
	require.NoError(t, repo.CompleteScan(ctx, scan.ID))

	ports, scanType, detect := "22", "connect", false
	name := "renamed with everything resent"
	updated, err := repo.UpdateScan(ctx, scan.ID, UpdateScanInput{
		Name:        &name,
		Ports:       &ports,
		ScanType:    &scanType,
		Targets:     []string{"192.0.2.60"},
		Options:     map[string]string{"os_detection": "false"}, // as GET reports it
		OSDetection: &detect,
	})
	require.NoError(t, err)
	assert.Equal(t, name, updated.Name)
	assert.Equal(t, "22", updated.Ports)

	otherName, otherPorts := "not applied", "1-100"
	_, err = repo.UpdateScan(ctx, scan.ID, UpdateScanInput{Name: &otherName, Ports: &otherPorts})
	require.Error(t, err)
	assert.True(t, errors.IsConflict(err), "%v", err)

	// Empty lists and maps say nothing, so they change nothing.
	_, err = repo.UpdateScan(ctx, scan.ID, UpdateScanInput{Targets: []string{}, Options: map[string]string{}})
	require.NoError(t, err)

	stored, err := repo.GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, name, stored.Name)
	assert.Equal(t, "22", stored.Ports)
}

// TestUpdateScan_WaitsForAScanThatIsStarting checks that the state check and
// the update share a row lock: a start that has not committed yet when the
// update arrives is seen by the check instead of being overwritten.
func TestUpdateScan_WaitsForAScanThatIsStarting(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewScanRepository(database)
	scan := createUpdatableScan(t, database)

	start, err := database.DB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = start.Rollback() }()
	_, err = start.ExecContext(ctx,
		`UPDATE scan_jobs SET status = 'running', started_at = NOW() WHERE id = $1`, scan.ID)
	require.NoError(t, err)

	updated := make(chan error, 1)
	go func() {
		ports := "1-100"
		_, err := repo.UpdateScan(ctx, scan.ID, UpdateScanInput{Ports: &ports})
		updated <- err
	}()

	select {
	case err := <-updated:
		t.Fatalf("update finished while the scan was starting: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, start.Commit())

	err = <-updated
	require.Error(t, err)
	assert.True(t, errors.IsConflict(err), "%v", err)

	stored, err := repo.GetScan(ctx, scan.ID)
	require.NoError(t, err)
	assert.Equal(t, "22", stored.Ports)
}
