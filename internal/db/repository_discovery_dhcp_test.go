package db

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiscoveryRepository_RecordDiscoveredHost_MovesByMAC(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)
	moverID := uuid.New()
	const (
		oldIP = "192.168.1.42"
		newIP = "192.168.1.55"
		mac   = "bc:24:11:00:00:01"
	)

	mock.ExpectBegin()
	// No current host at newIP.
	mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).WithArgs(newIP).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}))
	// Unique existing host owns mac in the swept subnet.
	mock.ExpectQuery(`SELECT h\.id, host\(h\.ip_address\)`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ip"}).AddRow(moverID, oldIP))
	expectCurrentSweep(mock)
	mock.ExpectExec(`INSERT INTO host_ip_history`).WithArgs(moverID, oldIP, false).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE host_ip_history SET is_current = FALSE`).WithArgs(moverID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE hosts SET\s+ip_address = \$1::inet`).
		WithArgs(newIP, HostStatusUp, DiscoveryMethodARP, "Proxmox", mac, nil, true, MACSourceARP, moverID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_ip_history`).WithArgs(moverID, newIP, true).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(moverID, mac).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM host_mac_conflicts WHERE host_id = \$1`).WithArgs(moverID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("SELECT record_adapter_sighting").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := repo.RecordDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress:  newIP,
		Status:     HostStatusUp,
		Method:     DiscoveryMethodARP,
		MACAddress: mac,
		Vendor:     "Proxmox",
	}, "192.168.1.0/24", nil, true)
	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, outcome.VacatedHostID)
	assert.Equal(t, oldIP, outcome.MovedFromIP)
	assert.False(t, outcome.RecordedConflict)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscoveryRepository_RecordDiscoveredHost_UnknownMACConflict(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)
	incumbentID := uuid.New()
	const (
		ip          = "192.168.1.42"
		storedMAC   = "bc:24:11:00:00:01"
		reportedMAC = "bc:24:11:00:00:99"
	)

	mock.ExpectBegin()
	expectLookup := func() {
		mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).WithArgs(ip).
			WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).
				AddRow(incumbentID, storedMAC, false))
		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM host_known_macs`).WithArgs(incumbentID, reportedMAC).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		// No other known host owns reportedMAC.
		mock.ExpectQuery(`SELECT h\.id, host\(h\.ip_address\)`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "ip"}))
	}
	expectLookup()
	mock.ExpectQuery("SELECT id FROM hosts WHERE id = ANY.*ORDER BY id FOR UPDATE").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(incumbentID))
	expectLookup()
	// Conflict recorded; incumbent hosts row is NOT overwritten.
	expectCurrentSweep(mock)
	mock.ExpectExec(`INSERT INTO host_mac_conflicts`).
		WithArgs(incumbentID, reportedMAC, "Dell", MACSourceARP, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := repo.RecordDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress:  ip,
		Status:     HostStatusUp,
		Method:     DiscoveryMethodARP,
		MACAddress: reportedMAC,
		Vendor:     "Dell",
	}, "192.168.1.0/24", nil, true)
	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, outcome.VacatedHostID)
	assert.True(t, outcome.RecordedConflict)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscoveryRepository_RecordDiscoveredHost_ReusedIPSwap(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)
	incumbentID := uuid.New()
	moverID := uuid.New()
	const (
		ip          = "192.168.1.42"
		moverOldIP  = "192.168.1.50"
		storedMAC   = "bc:24:11:00:00:01"
		incomingMAC = "bc:24:11:00:00:02"
	)

	mock.ExpectBegin()
	expectLookup := func() {
		mock.ExpectQuery(`SELECT id, mac_address::text, is_vip FROM hosts`).WithArgs(ip).
			WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).
				AddRow(incumbentID, storedMAC, false))
		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM host_known_macs`).WithArgs(incumbentID, incomingMAC).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(`SELECT h\.id, host\(h\.ip_address\)`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "ip"}).AddRow(moverID, moverOldIP))
	}
	expectLookup()
	mock.ExpectQuery("SELECT id FROM hosts WHERE id = ANY.*ORDER BY id FOR UPDATE").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(incumbentID).AddRow(moverID))
	expectLookup()
	// Vacate incumbent without flipping status mid-sweep.
	expectCurrentSweep(mock)
	mock.ExpectExec(`SELECT FROM lock_host_count_networks`).WithArgs(moverOldIP, ip).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE hosts SET ip_vacated = TRUE WHERE id = \$1`).WithArgs(incumbentID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE host_ip_history SET is_current = FALSE`).WithArgs(incumbentID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Move known host onto ip.
	mock.ExpectExec(`INSERT INTO host_ip_history`).WithArgs(moverID, moverOldIP, false).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE host_ip_history SET is_current = FALSE`).WithArgs(moverID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE hosts SET\s+ip_address = \$1::inet`).
		WithArgs(ip, HostStatusUp, DiscoveryMethodARP, nil, incomingMAC, 7, true, MACSourceARP, moverID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_ip_history`).WithArgs(moverID, ip, true).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO host_known_macs`).WithArgs(moverID, incomingMAC).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM host_mac_conflicts WHERE host_id = \$1`).WithArgs(moverID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("SELECT record_adapter_sighting").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := repo.RecordDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress:      ip,
		Status:         HostStatusUp,
		Method:         DiscoveryMethodARP,
		MACAddress:     incomingMAC,
		ResponseTimeMS: 7,
	}, "192.168.1.0/24", nil, true)
	require.NoError(t, err)
	assert.Equal(t, incumbentID, outcome.VacatedHostID)
	assert.Equal(t, moverOldIP, outcome.MovedFromIP)
	assert.False(t, outcome.RecordedConflict)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDiscoveryRepository_MarkVacatedHostsGone(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDiscoveryRepository(database)

	// Empty slice is a no-op.
	require.NoError(t, repo.MarkVacatedHostsGone(context.Background(), nil))

	ids := []uuid.UUID{uuid.New()}
	mock.ExpectExec(`UPDATE hosts\s+SET status = \$1\s+WHERE id IN \( SELECT id FROM hosts `+
		`WHERE id = ANY\(\$2::uuid\[\]\) AND ip_vacated.*ORDER BY id FOR NO KEY UPDATE`).
		WithArgs(HostStatusGone, pq.Array(ids)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, repo.MarkVacatedHostsGone(context.Background(), ids))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRecordDiscoveredHost_VIPFollowsIP(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	const ip, mac = "192.0.2.77", "bc:24:11:00:00:02"
	mock.ExpectBegin()
	expectLookup := func() {
		mock.ExpectQuery("SELECT id, mac_address::text, is_vip FROM hosts").WithArgs(ip).
			WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).
				AddRow(id, "bc:24:11:00:00:01", true))
	}
	expectLookup()
	mock.ExpectQuery("SELECT id FROM hosts WHERE id = ANY.*ORDER BY id FOR UPDATE").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	expectLookup()
	// No lookup for a movable node and no conflict insert, even with moves enabled.
	expectCurrentSweep(mock)
	mock.ExpectExec("UPDATE hosts SET status").
		WithArgs(id, HostStatusUp, DiscoveryMethodARP, "Beta", mac, nil, true, MACSourceARP).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO host_ip_history").WithArgs(id, ip, true).
		WillReturnResult(sqlmock.NewResult(0, 1))
		// Backing node MACs are observations only, never VIP identity.
	mock.ExpectExec("SELECT record_adapter_sighting").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	out, err := NewDiscoveryRepository(database).RecordDiscoveredHost(context.Background(), &DiscoveredHost{
		IPAddress: ip, MACAddress: mac, Status: HostStatusUp, Method: DiscoveryMethodARP, Vendor: "Beta",
	}, "192.0.2.0/24", nil, true)
	require.NoError(t, err)
	assert.Empty(t, out)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Seeing the host itself again ends all its pending conflicts, in the same
// transaction as the sighting.
func TestRecordDiscoveredHost_OwnMACEndsConflicts(t *testing.T) {
	const ip, mac = "192.0.2.78", "bc:24:11:00:00:01"
	id := uuid.New()
	expectSighting := func(mock sqlmock.Sqlmock) *sqlmock.ExpectedExec {
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT id, mac_address::text, is_vip FROM hosts").WithArgs(ip).
			WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address", "is_vip"}).AddRow(id, mac, false))
		expectCurrentSweep(mock)
		mock.ExpectExec("UPDATE hosts SET").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec("INSERT INTO host_ip_history").WithArgs(id, ip, true).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec("INSERT INTO host_known_macs").WithArgs(id, mac).
			WillReturnResult(sqlmock.NewResult(0, 1))
		return mock.ExpectExec(`DELETE FROM host_mac_conflicts WHERE host_id = \$1$`).WithArgs(id)
	}
	record := func(database *DB) error {
		_, err := NewDiscoveryRepository(database).RecordDiscoveredHost(context.Background(), &DiscoveredHost{
			IPAddress: ip, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac,
		}, "192.0.2.0/24", nil, false)
		return err
	}

	t.Run("deletes them", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectSighting(mock).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec("SELECT record_adapter_sighting").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		require.NoError(t, record(database))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an error rolls the sighting back", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectSighting(mock).WillReturnError(errNetworkRepo)
		mock.ExpectRollback()
		require.ErrorIs(t, record(database), errNetworkRepo)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func expectCurrentSweep(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT EXISTS .*FROM hosts h JOIN address_periods").
		WillReturnRows(sqlmock.NewRows([]string{"newer"}).AddRow(false))
}
