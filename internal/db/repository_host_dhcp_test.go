package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestHostRepository_GetHostIPHistory(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	hostID := uuid.New()
	entryID := uuid.New()
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT EXISTS`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	cols := []string{"id", "host_id", "ip_address", "first_seen", "last_seen", "is_current"}
	mock.ExpectQuery(`FROM host_ip_history`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows(cols).
			AddRow(entryID, hostID, "192.168.1.50", now.Add(-time.Hour), now, true))

	entries, err := repo.GetHostIPHistory(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "192.168.1.50", entries[0].IPAddress)
	assert.True(t, entries[0].IsCurrent)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_GetHostIPHistory_NotFound(t *testing.T) {
	database, mock := newMockDB(t)
	hostID := uuid.New()
	mock.ExpectQuery(`SELECT EXISTS`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	_, err := NewHostRepository(database).GetHostIPHistory(context.Background(), hostID)
	require.Error(t, err)
	assert.True(t, apierrors.IsNotFound(err))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_GetHostMACConflicts_EmptyIsNotNil(t *testing.T) {
	database, mock := newMockDB(t)
	hostID := uuid.New()
	mock.ExpectQuery(`SELECT EXISTS`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`FROM host_mac_conflicts`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"host_id", "reported_mac", "vendor", "first_seen", "last_seen"}))

	conflicts, err := NewHostRepository(database).GetHostMACConflicts(context.Background(), hostID)
	require.NoError(t, err)
	assert.NotNil(t, conflicts)
	assert.Empty(t, conflicts)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_ResolveHostMACConflict_Validation(t *testing.T) {
	database, _ := newMockDB(t)
	repo := NewHostRepository(database)
	hostID := uuid.New()

	_, err := repo.ResolveHostMACConflict(context.Background(), hostID, "not-a-mac", MACConflictActionSameHost)
	require.Error(t, err)
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation))

	// EUI-64 (8-byte) MACs must be rejected before Postgres ::macaddr fails with 500.
	_, err = repo.ResolveHostMACConflict(
		context.Background(), hostID, "00:11:22:33:44:55:66:77", MACConflictActionSameHost)
	require.Error(t, err)
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation))

	_, err = repo.ResolveHostMACConflict(context.Background(), hostID, "aa:bb:cc:dd:ee:ff", "invalid")
	require.Error(t, err)
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
}

func TestHostRepository_ResolveHostMACConflict_SameHost(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	hostID := uuid.New()
	const (
		oldMAC = "aa:bb:cc:dd:ee:01"
		newMAC = "aa:bb:cc:dd:ee:02"
	)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT host\(ip_address\), ip_vacated, mac_address::text`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"ip", "vacated", "mac"}).AddRow("192.168.1.42", false, oldMAC))
	mock.ExpectQuery(`SELECT vendor, COALESCE\(mac_source, \$3\),`).
		WithArgs(hostID, newMAC, MACSourceARP).
		WillReturnRows(sqlmock.NewRows([]string{"vendor", "mac_source", "discovered"}).
			AddRow("Apple", MACSourceARP, true))
	mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(hostID, oldMAC).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE hosts\s+SET mac_address = \$2::macaddr,\s+mac_source  = \$4`).
		WithArgs(hostID, newMAC, "Apple", MACSourceARP).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(hostID, newMAC).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM host_mac_conflicts`).WithArgs(hostID, newMAC).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := repo.ResolveHostMACConflict(
		context.Background(), hostID, "AA:BB:CC:DD:EE:02", MACConflictActionSameHost)
	require.NoError(t, err)
	assert.Equal(t, MACConflictActionSameHost, res.Action)
	assert.Equal(t, hostID, res.HostID)
	assert.Nil(t, res.NewHostID)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A replacement MAC with no known vendor (no conflict vendor, no OUI match)
// clears the vendor the host had for its old MAC.
func TestHostRepository_ResolveHostMACConflict_SameHostClearsStaleVendor(t *testing.T) {
	database, mock := newMockDB(t)
	hostID := uuid.New()
	const (
		oldMAC = "aa:bb:cc:dd:ee:01"
		newMAC = "fc:ff:ff:00:00:02" // unassigned OUI: no vendor
	)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT host\(ip_address\), ip_vacated, mac_address::text`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"ip", "vacated", "mac"}).AddRow("192.168.1.42", false, oldMAC))
	mock.ExpectQuery(`FROM host_mac_conflicts`).WithArgs(hostID, newMAC, MACSourceARP).
		WillReturnRows(sqlmock.NewRows([]string{"vendor", "mac_source", "discovered"}).AddRow(nil, MACSourceARP, true))
	mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(hostID, oldMAC).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)UPDATE hosts\s+SET mac_address .*WHEN \$3 <> '' THEN \$3\s+`+
		`WHEN mac_address = \$2::macaddr THEN vendor\s+ELSE NULL`).
		WithArgs(hostID, newMAC, "", MACSourceARP).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(hostID, newMAC).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM host_mac_conflicts`).WithArgs(hostID, newMAC).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	_, err := NewHostRepository(database).ResolveHostMACConflict(
		context.Background(), hostID, newMAC, MACConflictActionSameHost)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestHostRepository_ResolveHostMACConflict_TakesConflictSource checks that
// the host given a conflict's MAC takes the conflict's mac_source, not the
// incumbent's: a local sighting on a routed host becomes arp, and a router
// report on a host seen locally becomes arp_router.
func TestHostRepository_ResolveHostMACConflict_TakesConflictSource(t *testing.T) {
	const (
		oldMAC = "aa:bb:cc:dd:ee:01"
		newMAC = "aa:bb:cc:dd:ee:02"
		ip     = "192.168.1.42"
	)
	for _, source := range []string{MACSourceARP, MACSourceRouterARP} {
		t.Run("same host from "+source, func(t *testing.T) {
			database, mock := newMockDB(t)
			hostID := uuid.New()
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT host\(ip_address\), ip_vacated, mac_address::text`).WithArgs(hostID).
				WillReturnRows(sqlmock.NewRows([]string{"ip", "vacated", "mac"}).AddRow(ip, false, oldMAC))
			mock.ExpectQuery(`FROM host_mac_conflicts`).WithArgs(hostID, newMAC, MACSourceARP).
				WillReturnRows(sqlmock.NewRows([]string{"vendor", "mac_source", "discovered"}).
					AddRow("Apple", source, source == MACSourceARP))
			mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(hostID, oldMAC).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`UPDATE hosts\s+SET mac_address`).WithArgs(hostID, newMAC, "Apple", source).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(hostID, newMAC).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`DELETE FROM host_mac_conflicts`).WithArgs(hostID, newMAC).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			_, err := NewHostRepository(database).ResolveHostMACConflict(
				context.Background(), hostID, newMAC, MACConflictActionSameHost)
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		})

		t.Run("new host from "+source, func(t *testing.T) {
			database, mock := newMockDB(t)
			hostID, newHostID := uuid.New(), uuid.New()
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT host\(ip_address\), ip_vacated, mac_address::text`).WithArgs(hostID).
				WillReturnRows(sqlmock.NewRows([]string{"ip", "vacated", "mac"}).AddRow(ip, false, oldMAC))
			mock.ExpectQuery(`FROM host_mac_conflicts`).WithArgs(hostID, newMAC, MACSourceARP).
				WillReturnRows(sqlmock.NewRows([]string{"vendor", "mac_source", "discovered"}).
					AddRow("Apple", source, source == MACSourceARP))
			mock.ExpectQuery(`SELECT h\.id\s+FROM hosts h`).WithArgs(hostID, newMAC).
				WillReturnError(sql.ErrNoRows)
			mock.ExpectExec(`UPDATE hosts\s+SET status`).WithArgs(hostID, HostStatusGone).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`UPDATE host_ip_history SET is_current = FALSE`).WithArgs(hostID).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(`INSERT INTO hosts`).
				WithArgs(ip, newMAC, "Apple", HostStatusUp, source, source == MACSourceARP).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(newHostID))
			mock.ExpectExec(`INSERT INTO host_ip_history`).WithArgs(newHostID, ip, true).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(newHostID, newMAC).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`DELETE FROM host_mac_conflicts`).WithArgs(hostID, newMAC).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			_, err := NewHostRepository(database).ResolveHostMACConflict(
				context.Background(), hostID, newMAC, MACConflictActionNewHost)
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestHostRepository_ResolveHostMACConflict_NewHost(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	hostID := uuid.New()
	newHostID := uuid.New()
	const newMAC = "11:22:33:44:55:66"

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT host\(ip_address\), ip_vacated, mac_address::text`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"ip", "vacated", "mac"}).
			AddRow("192.168.1.42", false, "aa:bb:cc:dd:ee:01"))
	mock.ExpectQuery(`SELECT vendor, COALESCE\(mac_source, \$3\),`).
		WithArgs(hostID, newMAC, MACSourceARP).
		WillReturnRows(sqlmock.NewRows([]string{"vendor", "mac_source", "discovered"}).
			AddRow("Raspberry Pi", MACSourceARP, true))
	mock.ExpectQuery(`SELECT h\.id\s+FROM hosts h`).WithArgs(hostID, newMAC).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(`UPDATE hosts\s+SET status = \$2, ip_vacated = TRUE`).WithArgs(hostID, HostStatusGone).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE host_ip_history SET is_current = FALSE`).WithArgs(hostID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO hosts`).
		WithArgs("192.168.1.42", newMAC, "Raspberry Pi", HostStatusUp, MACSourceARP, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(newHostID))
	mock.ExpectExec(`INSERT INTO host_ip_history`).WithArgs(newHostID, "192.168.1.42", true).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(newHostID, newMAC).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM host_mac_conflicts`).WithArgs(hostID, newMAC).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := repo.ResolveHostMACConflict(context.Background(), hostID, newMAC, MACConflictActionNewHost)
	require.NoError(t, err)
	assert.Equal(t, MACConflictActionNewHost, res.Action)
	require.NotNil(t, res.NewHostID)
	assert.Equal(t, newHostID, *res.NewHostID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_ResolveHostMACConflict_NewHostExistingMACOwner(t *testing.T) {
	database, mock := newMockDB(t)
	hostID := uuid.New()
	existingOwner := uuid.New()
	const newMAC = "11:22:33:44:55:66"

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT host\(ip_address\), ip_vacated, mac_address::text`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"ip", "vacated", "mac"}).
			AddRow("192.168.1.42", false, "aa:bb:cc:dd:ee:01"))
	mock.ExpectQuery(`SELECT vendor, COALESCE\(mac_source, \$3\),`).
		WithArgs(hostID, newMAC, MACSourceARP).
		WillReturnRows(sqlmock.NewRows([]string{"vendor", "mac_source", "discovered"}).
			AddRow("Raspberry Pi", MACSourceARP, true))
	mock.ExpectQuery(`SELECT h\.id\s+FROM hosts h`).WithArgs(hostID, newMAC).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(existingOwner))
	mock.ExpectRollback()

	_, err := NewHostRepository(database).ResolveHostMACConflict(
		context.Background(), hostID, newMAC, MACConflictActionNewHost)
	require.Error(t, err)
	assert.True(t, apierrors.IsCode(err, apierrors.CodeConflict))
	assert.Contains(t, err.Error(), existingOwner.String())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_ResolveHostMACConflict_ConflictNotFound(t *testing.T) {
	database, mock := newMockDB(t)
	hostID := uuid.New()
	const mac = "11:22:33:44:55:66"

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT host\(ip_address\)`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"ip", "vacated", "mac"}).AddRow("192.168.1.42", false, nil))
	mock.ExpectQuery(`SELECT vendor, COALESCE\(mac_source, \$3\),`).
		WithArgs(hostID, mac, MACSourceARP).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()

	_, err := NewHostRepository(database).ResolveHostMACConflict(
		context.Background(), hostID, mac, MACConflictActionSameHost)
	require.Error(t, err)
	assert.True(t, apierrors.IsNotFound(err))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_GetHostDuplicates(t *testing.T) {
	database, mock := newMockDB(t)
	hostID := uuid.New()
	otherID := uuid.New()
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT EXISTS`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`WITH my_macs`).WithArgs(hostID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "ip", "ip_vacated", "hostname", "custom_name",
			"mac", "vendor", "status", "first_seen", "last_seen", "signals",
		}).AddRow(
			otherID, "192.168.1.99", false, "nas.local", nil,
			"aa:bb:cc:dd:ee:ff", "Synology", "up", now, now,
			[]byte(`[{"kind":"mac","values":["aa:bb:cc:dd:ee:ff"]},{"kind":"name","values":["nas.local"]}]`),
		))

	matches, err := NewHostRepository(database).GetHostDuplicates(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, otherID, matches[0].HostID)
	assert.Equal(t, "192.168.1.99", matches[0].IPAddress)
	require.Len(t, matches[0].Signals, 2)
	assert.Equal(t, "mac", matches[0].Signals[0].Kind)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_DismissHostDuplicate(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	a, b := uuid.New(), uuid.New()
	low, high := orderedUUIDs(a, b)

	assert.True(t, apierrors.IsCode(repo.DismissHostDuplicate(context.Background(), a, a), apierrors.CodeValidation))

	mock.ExpectQuery(`SELECT EXISTS`).WithArgs(a).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`SELECT EXISTS`).WithArgs(b).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(`INSERT INTO host_dismissed_duplicates`).WithArgs(low, high).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, repo.DismissHostDuplicate(context.Background(), a, b))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_MergeHosts_SelfRejected(t *testing.T) {
	database, _ := newMockDB(t)
	id := uuid.New()
	_, err := NewHostRepository(database).MergeHosts(context.Background(), id, id)
	require.Error(t, err)
	assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
}

func TestHostRepository_MergeHosts_DBErrorRollsBack(t *testing.T) {
	database, mock := newMockDB(t)
	targetID, sourceID := uuid.New(), uuid.New()
	low, high := orderedUUIDs(targetID, sourceID)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id, host\(ip_address\), ip_vacated, mac_address::text, status`).
		WithArgs(low, high).WillReturnError(errors.New("db down"))
	mock.ExpectRollback()

	_, err := NewHostRepository(database).MergeHosts(context.Background(), targetID, sourceID)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// The API shows the message of the error, so one that comes up while the two
// hosts are read must not carry what the driver said. The cause stays available
// for the log.
func TestHostRepository_MergeHosts_ReadErrorsAreSanitized(t *testing.T) {
	targetID, sourceID := uuid.New(), uuid.New()
	columns := []string{"id", "status"}
	deadlock := &pq.Error{Code: pqerror.TRDeadlockDetected, Message: "deadlock detected"}
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
		raw  string
	}{
		{"a row that does not fit", sqlmock.NewRows(columns).AddRow(targetID, nil), "Scan error"},
		{"an error between rows", sqlmock.NewRows(columns).AddRow(targetID, "up").AddRow(sourceID, "up").
			RowError(1, deadlock), deadlock.Message},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, mock := newMockDB(t)
			mock.ExpectBegin()
			mock.ExpectQuery(`FROM hosts\s+WHERE id IN \(\$1, \$2\) ORDER BY id FOR UPDATE`).WillReturnRows(tc.rows)
			mock.ExpectRollback()

			_, err := NewHostRepository(database).MergeHosts(t.Context(), targetID, sourceID)
			var dbErr *apierrors.DatabaseError
			require.ErrorAs(t, err, &dbErr)
			assert.Equal(t, apierrors.CodeDatabaseQuery, dbErr.Code)
			assert.Equal(t, "Database operation failed: lock hosts for merge", dbErr.Message)
			assert.NotContains(t, err.Error(), tc.raw)
			assert.ErrorContains(t, dbErr.Cause, tc.raw)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
