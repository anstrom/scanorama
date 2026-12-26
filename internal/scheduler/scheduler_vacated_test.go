package scheduler

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v3"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
	"github.com/anstrom/scanorama/internal/scanning"
)

const holdsAddressQuery = `SELECT EXISTS \(\s*SELECT 1 FROM hosts\s+` +
	`WHERE id = \$1 AND ip_address = \$2::inet AND NOT ip_vacated\)`

func expectHoldsAddress(mock sqlmock.Sqlmock, host *db.Host, holds bool) {
	mock.ExpectQuery(holdsAddressQuery).WithArgs(host.ID, host.IPAddress.String()).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(holds))
}

func expectScanProfile(mock sqlmock.Sqlmock, id string) {
	mock.ExpectQuery("SELECT").WithArgs(id).WillReturnRows(sqlmock.NewRows([]string{
		"id", "name", "description", "os_family", "os_pattern", "ports", "scan_type", "timing", "scripts",
		"options", "priority", "built_in", "created_at", "updated_at",
	}).AddRow(id, id, "", pq.StringArray{}, pq.StringArray{}, "22", "connect", "normal",
		pq.StringArray{}, []byte(`{}`), 0, false, time.Now(), time.Now()))
}

// A long run reaches its last hosts well after it selected them, so a host
// can lose its address in between.
func TestProcessHostsViaQueue_SkipsHostVacatedSinceSelection(t *testing.T) {
	mgr, profileMock := newMockProfileManager(t)
	database, mock := newMockDB(t)
	vacated, holder := hostWithIP("192.0.2.10"), hostWithIP("192.0.2.11")
	expectHoldsAddress(mock, vacated, false)
	expectHoldsAddress(mock, holder, true)
	expectScanProfile(profileMock, "p1")

	queue := scanning.NewScanQueue(1, 5)
	queue.Start(context.Background())
	t.Cleanup(queue.Stop)
	s := NewScheduler(database, nil, mgr).WithScanQueue(queue)
	var mu sync.Mutex
	var targets []string
	s.scanRunner = func(_ context.Context, cfg *scanning.ScanConfig, _ *db.DB) (*scanning.ScanResult, error) {
		mu.Lock()
		defer mu.Unlock()
		targets = append(targets, cfg.Targets...)
		return &scanning.ScanResult{}, nil
	}

	succeeded, failed := s.processHostsViaQueue(
		context.Background(), []*db.Host{vacated, holder}, &ScanJobConfig{ProfileID: "p1"})

	assert.Equal(t, 1, succeeded)
	assert.Zero(t, failed, "a skipped host is not a failed scan")
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"192.0.2.11"}, targets)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProcessHostsForScanning_SkipsHostVacatedSinceSelection(t *testing.T) {
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		t.Error("the address belongs to another host and must not be scanned")
		return nil, nil, errors.New("not scanned")
	})
	mgr, profileMock := newMockProfileManager(t)
	database, mock := newMockDB(t)
	vacated := hostWithIP("192.0.2.10")
	expectHoldsAddress(mock, vacated, false)
	expectScanProfile(profileMock, "p1")

	succeeded, failed, err := NewScheduler(database, nil, mgr).processHostsForScanning(
		context.Background(), []*db.Host{vacated}, &ScanJobConfig{ProfileID: "p1"})

	require.NoError(t, err)
	assert.Zero(t, succeeded)
	assert.Zero(t, failed)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Without an answer the address may be another host's, so it is not scanned.
func TestHostProfile_AddressCheckFails(t *testing.T) {
	mgr, _ := newMockProfileManager(t)
	database, mock := newMockDB(t)
	lookupErr := errors.New("connection reset")
	mock.ExpectQuery(holdsAddressQuery).WillReturnError(lookupErr)

	profile, err := NewScheduler(database, nil, mgr).hostProfile(
		context.Background(), hostWithIP("192.0.2.10"), "p1")

	require.ErrorIs(t, err, lookupErr)
	assert.Nil(t, profile)
}
