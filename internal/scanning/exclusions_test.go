package scanning

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

const applicableExclusionsQuery = `SELECT DISTINCT e.excluded_cidr::text\s+FROM network_exclusions e`

// guardNmap runs a fake nmap in place of the real one that only records that
// it ran, and returns the file it writes. Asserting the file is absent proves
// a test never launched nmap, and keeps a regression from probing the network.
func guardNmap(t *testing.T) (ranMarker string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake nmap is a POSIX shell script")
	}
	dir := t.TempDir()
	ranMarker = filepath.Join(dir, "nmap-ran")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + ranMarker + "'\nexit 1\n"
	binary := filepath.Join(dir, "nmap")
	require.NoError(t, os.WriteFile(binary, []byte(script), 0o700))
	nmapexec.SetForTest(t, nmapexec.BinaryRunner(binary))
	return ranMarker
}

func TestApplyExclusions_DropsCoveredTargetsAndExcludesTheRest(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mock.ExpectQuery(applicableExclusionsQuery).
		WithArgs(pq.Array([]string{"10.0.1.0/24", "10.0.1.250/32", "10.0.2.5/32"}), false, pq.Array([]string(nil))).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).
			AddRow("10.0.1.250/32").AddRow("10.0.2.0/24"))

	cfg := &ScanConfig{Targets: []string{"10.0.1.0/24", "10.0.1.250", "10.0.2.5"}}
	require.NoError(t, applyExclusions(context.Background(), database, cfg))

	// The /24 stays a target, with its excluded host passed to --exclude.
	assert.Equal(t, []string{"10.0.1.0/24"}, cfg.Targets)
	assert.Equal(t, []string{"10.0.1.250/32", "10.0.2.0/24"}, cfg.Exclusions)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyExclusions_NoExclusionsLeavesConfigAlone(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mock.ExpectQuery(applicableExclusionsQuery).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}))

	cfg := &ScanConfig{Targets: []string{"10.0.1.0/24"}}
	require.NoError(t, applyExclusions(context.Background(), database, cfg))
	assert.Equal(t, []string{"10.0.1.0/24"}, cfg.Targets)
	assert.Empty(t, cfg.Exclusions)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunScanWithContext_PartlyExcludedRunsNmapWithExclude(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mock.ExpectQuery(applicableExclusionsQuery).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow("10.0.1.250/32"))
	mock.ExpectQuery("SELECT pg_current_snapshot").WillReturnRows(sqlmock.NewRows([]string{"snapshot"}).AddRow("1:1:"))
	ranMarker := guardNmap(t)

	// The fake nmap fails, so the scan does too; what matters is its arguments.
	_, _ = RunScanWithContext(context.Background(), &ScanConfig{
		Targets:  []string{"10.0.1.0/24"},
		Ports:    "80",
		ScanType: scanTypeConnect,
	}, database)

	raw, err := os.ReadFile(ranMarker)
	require.NoError(t, err, "nmap should run for the remaining targets")
	assert.Contains(t, string(raw), "--exclude\n10.0.1.250/32\n")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBuildScanOptions_PassesExclusionsToNmap(t *testing.T) {
	cfg := &ScanConfig{
		Targets:    []string{"10.0.1.0/24"},
		Ports:      "80",
		ScanType:   scanTypeConnect,
		Exclusions: []string{"10.0.1.250/32", "10.0.1.128/28"},
	}
	args := scanArgs(t, buildScanOptions(cfg))

	assert.Contains(t, args, "--exclude")
	assert.Contains(t, args, "10.0.1.250/32,10.0.1.128/28")

	cfg.Exclusions = nil
	assert.NotContains(t, scanArgs(t, buildScanOptions(cfg)), "--exclude")
}

func TestRunScanWithContext_AllTargetsExcluded(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mock.ExpectQuery(applicableExclusionsQuery).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow("10.0.1.250/32"))

	ranMarker := guardNmap(t)

	// nmap must not run: the scan finishes with no hosts and stores nothing.
	result, err := RunScanWithContext(context.Background(), &ScanConfig{
		Targets:  []string{"10.0.1.250"},
		Ports:    "80",
		ScanType: scanTypeConnect,
	}, database)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Empty(t, result.Hosts)
	assert.NoFileExists(t, ranMarker, "nmap must not run when every target is excluded")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunScanWithContext_ExclusionLookupFails(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()

	mock.ExpectQuery(applicableExclusionsQuery).WillReturnError(errors.New("connection reset"))
	ranMarker := guardNmap(t)

	result, err := RunScanWithContext(context.Background(), &ScanConfig{
		Targets:  []string{"10.0.1.250"},
		Ports:    "80",
		ScanType: scanTypeConnect,
	}, database)
	require.Error(t, err)
	assert.Nil(t, result)
	assert.True(t, apierrors.IsCode(err, apierrors.CodeScanFailed))
	assert.Contains(t, err.Error(), "exclusions")
	assert.NoFileExists(t, ranMarker, "a scan must fail closed without its exclusions")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyExclusionsPreservesOneRunExclusions(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()
	mock.ExpectQuery(applicableExclusionsQuery).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow("192.0.2.1/32"))
	scan := &db.Scan{
		Targets:    []string{"192.0.2.0/24"},
		RunOptions: &db.ScanRunOptions{ExcludedIPs: []string{"192.0.2.11"}},
	}
	require.False(t, scan.RunOptions.IsZero())
	cfg := ConfigFromScan(scan, "")
	require.NoError(t, applyExclusions(context.Background(), database, cfg))
	assert.ElementsMatch(t, []string{"192.0.2.11/32", "192.0.2.1/32"}, cfg.Exclusions)
	assert.Equal(t, []string{"192.0.2.0/24"}, cfg.Targets)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunScanWithContext_StoredTargetsNowExcluded(t *testing.T) {
	database, mock, cleanup := newMockScanDB(t)
	defer cleanup()
	mock.ExpectQuery(applicableExclusionsQuery).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow("192.0.2.1/32"))
	ran := guardNmap(t)
	id := uuid.New()
	cfg := &ScanConfig{ScanID: &id, Targets: []string{"192.0.2.1"}, ScanType: scanTypeConnect}
	_, err := RunScanWithContext(t.Context(), cfg, database)
	require.ErrorContains(t, err, "every scan target is excluded")
	assert.NoFileExists(t, ran)
	require.NoError(t, mock.ExpectationsWereMet())
}
