package db

import (
	"context"
	"database/sql"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const wantListGatewayNetworksSQL = `
	SELECT id, cidr::text, host(gateway_ip) FROM networks
	WHERE is_active AND gateway_ip IS NOT NULL AND ($1 = '' OR cidr && NULLIF($1, '')::cidr) ORDER BY name`

const wantListRouterARPCandidatesSQL = `
	SELECT id, host(ip_address), COALESCE(mac_address::text, ''),
	EXISTS(SELECT 1 FROM host_mac_conflicts WHERE host_id = hosts.id
		AND (mac_source = $2 OR last_seen < NOW() - INTERVAL '24 hours'))
	FROM hosts
	WHERE ip_address <<= $1::cidr AND NOT ip_vacated AND (mac_address IS NULL OR mac_source = $2)`

const wantLockRouterARPHostSQL = `
	SELECT COALESCE(h.mac_address::text, ''), COALESCE(h.mac_source, ''),
	EXISTS(SELECT 1 FROM host_known_macs m WHERE m.host_id = h.id AND m.mac_address = $3::macaddr), h.is_vip
	FROM hosts h WHERE h.id = $1 AND h.ip_address = $2::inet AND NOT h.ip_vacated FOR UPDATE OF h`

const wantSetRouterARPMACSQL = `
	UPDATE hosts SET
		vendor = CASE WHEN $3 <> '' THEN $3 WHEN mac_address = $2::macaddr THEN vendor ELSE NULL END,
		mac_address = $2::macaddr, mac_source = $4
	WHERE id = $1`

const wantRouterARPConflictSQL = `
	INSERT INTO host_mac_conflicts (host_id, reported_mac, vendor, mac_source, first_seen, last_seen)
	VALUES ($1, $2::macaddr, NULLIF($3, ''), $4, NOW(), NOW())
	ON CONFLICT (host_id, reported_mac) DO UPDATE SET last_seen = NOW(),
	vendor = COALESCE(NULLIF(EXCLUDED.vendor, ''), host_mac_conflicts.vendor)`

const wantClearRouterARPConflictsSQL = `
	DELETE FROM host_mac_conflicts WHERE host_id = $1
	AND (mac_source = $2 OR last_seen < NOW() - INTERVAL '24 hours')`

const wantUpsertKnownMACSQL = `
	INSERT INTO host_known_macs (host_id, mac_address, first_seen, last_seen)
	VALUES ($1, $2::macaddr, NOW(), NOW())
	ON CONFLICT (host_id, mac_address) DO UPDATE SET last_seen = NOW()`

func TestNetworkRepository_ListGatewayNetworks(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectQuery(exactSQL(wantListGatewayNetworksSQL)).WithArgs("192.168.0.0/23").
		WillReturnRows(sqlmock.NewRows([]string{"id", "cidr", "gateway"}).
			AddRow(id, "192.168.0.0/24", "10.0.0.1"))

	got, err := NewNetworkRepository(database).ListGatewayNetworks(context.Background(), "192.168.0.0/23")

	require.NoError(t, err)
	assert.Equal(t, []GatewayNetwork{{ID: id, CIDR: "192.168.0.0/24", GatewayIP: "10.0.0.1"}}, got)
	require.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery(exactSQL(wantListGatewayNetworksSQL)).WillReturnError(errNetworkRepo)
	_, err = NewNetworkRepository(database).ListGatewayNetworks(context.Background(), "")
	require.ErrorIs(t, err, errNetworkRepo)
}

func TestHostRepository_ListRouterARPCandidates(t *testing.T) {
	database, mock := newMockDB(t)
	withMAC, withoutMAC := uuid.New(), uuid.New()
	mock.ExpectQuery(exactSQL(wantListRouterARPCandidatesSQL)).
		WithArgs("192.168.0.0/24", MACSourceRouterARP).
		WillReturnRows(sqlmock.NewRows([]string{"id", "host", "mac", "conflict"}).
			AddRow(withoutMAC, "192.168.0.10", "", false).
			AddRow(withMAC, "192.168.0.11", "00:11:22:33:44:55", true))

	got, err := NewHostRepository(database).ListRouterARPCandidates(context.Background(), "192.168.0.0/24")

	require.NoError(t, err)
	assert.Equal(t, []RouterARPCandidate{
		{ID: withoutMAC, IP: "192.168.0.10"},
		{ID: withMAC, IP: "192.168.0.11", MAC: "00:11:22:33:44:55", EndableConflict: true},
	}, got)
	require.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery(exactSQL(wantListRouterARPCandidatesSQL)).WillReturnError(errNetworkRepo)
	_, err = NewHostRepository(database).ListRouterARPCandidates(context.Background(), "192.168.0.0/24")
	require.ErrorIs(t, err, errNetworkRepo)
}

func TestRouterARPOutcome(t *testing.T) {
	const mac = "bc:24:11:00:00:01"
	tests := []struct {
		name            string
		current, source string
		known           bool
		want            RouterARPOutcome
	}{
		{"no mac yet", "", "", false, RouterARPStored},
		{"same router mac", mac, MACSourceRouterARP, true, RouterARPUnchanged},
		{"same router mac, other case", "BC:24:11:00:00:01", MACSourceRouterARP, true, RouterARPUnchanged},
		{"local mac", "00:11:22:33:44:55", MACSourceARP, false, RouterARPUnchanged},
		{"legacy mac without a source", "00:11:22:33:44:55", "", true, RouterARPUnchanged},
		{"router mac changed to a known one", "00:11:22:33:44:55", MACSourceRouterARP, true, RouterARPStored},
		{"router mac changed to an unknown one", "00:11:22:33:44:55", MACSourceRouterARP, false, RouterARPConflict},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, routerARPOutcome(tc.current, tc.source, mac, tc.known))
		})
	}
}

func TestHostRepository_SetRouterARPMAC(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	const ip, mac, vendor = "192.168.0.10", "bc:24:11:00:00:01", "Proxmox Server Solutions GmbH"
	lockCols := []string{"mac", "source", "known", "is_vip"}

	t.Run("stores the mac and records it as known", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).WithArgs(id, ip, mac).
			WillReturnRows(sqlmock.NewRows(lockCols).AddRow("", "", false, false))
		mock.ExpectExec(exactSQL(wantSetRouterARPMACSQL)).WithArgs(id, mac, vendor, MACSourceRouterARP).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(exactSQL(wantUpsertKnownMACSQL)).WithArgs(id, mac).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(exactSQL(wantClearRouterARPConflictsSQL)).WithArgs(id, MACSourceRouterARP).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		got, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.NoError(t, err)
		assert.Equal(t, RouterARPStored, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("VIP failover replaces the router mac without learning the backing node", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).WithArgs(id, ip, mac).
			WillReturnRows(sqlmock.NewRows(lockCols).AddRow("00:11:22:33:44:55", MACSourceRouterARP, false, true))
		mock.ExpectExec(exactSQL(wantSetRouterARPMACSQL)).WithArgs(id, mac, vendor, MACSourceRouterARP).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		got, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.NoError(t, err)
		assert.Equal(t, RouterARPStored, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// A different, unknown router MAC may be another device that took the
	// address: it is held for review and the host keeps its MAC.
	t.Run("records a changed router mac as a conflict", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).WithArgs(id, ip, mac).
			WillReturnRows(sqlmock.NewRows(lockCols).AddRow("00:11:22:33:44:55", MACSourceRouterARP, false, false))
		mock.ExpectExec(exactSQL(wantRouterARPConflictSQL)).WithArgs(id, mac, vendor, MACSourceRouterARP).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		got, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.NoError(t, err)
		assert.Equal(t, RouterARPConflict, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	// The host is back at its address: its pending conflicts are over.
	for _, tc := range []struct {
		name, current, source string
		known                 bool
	}{
		{"its current mac", "BC:24:11:00:00:01", MACSourceRouterARP, false},
		{"a known mac of a host seen locally", "00:11:22:33:44:55", MACSourceARP, true},
	} {
		t.Run("ends conflicts for "+tc.name, func(t *testing.T) {
			database, mock := newMockDB(t)
			mock.ExpectBegin()
			mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).WithArgs(id, ip, mac).
				WillReturnRows(sqlmock.NewRows(lockCols).AddRow(tc.current, tc.source, tc.known, false))
			mock.ExpectExec(exactSQL(wantClearRouterARPConflictsSQL)).WithArgs(id, MACSourceRouterARP).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()

			got, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

			require.NoError(t, err)
			assert.Equal(t, RouterARPUnchanged, got, "the MAC itself did not change")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("clear error rolls back", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).
			WillReturnRows(sqlmock.NewRows(lockCols).AddRow(mac, MACSourceRouterARP, true, false))
		mock.ExpectExec(exactSQL(wantClearRouterARPConflictsSQL)).WillReturnError(errNetworkRepo)
		mock.ExpectRollback()

		_, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.ErrorIs(t, err, errNetworkRepo)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("leaves a VIP already on the mac", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).
			WillReturnRows(sqlmock.NewRows(lockCols).AddRow(mac, MACSourceRouterARP, false, true))
		mock.ExpectRollback()

		got, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.NoError(t, err)
		assert.Equal(t, RouterARPUnchanged, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("leaves a host with a local mac", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).
			WillReturnRows(sqlmock.NewRows(lockCols).AddRow("00:11:22:33:44:55", MACSourceARP, false, false))
		mock.ExpectRollback()

		got, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.NoError(t, err)
		assert.Equal(t, RouterARPUnchanged, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("leaves a host that left the address", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		got, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.NoError(t, err)
		assert.Equal(t, RouterARPUnchanged, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("lock error", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).WillReturnError(errNetworkRepo)
		mock.ExpectRollback()

		_, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.ErrorIs(t, err, errNetworkRepo)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("known mac error rolls back", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).
			WillReturnRows(sqlmock.NewRows(lockCols).AddRow("", "", false, false))
		mock.ExpectExec(exactSQL(wantSetRouterARPMACSQL)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(exactSQL(wantUpsertKnownMACSQL)).WillReturnError(errNetworkRepo)
		mock.ExpectRollback()

		got, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.ErrorIs(t, err, errNetworkRepo)
		assert.Equal(t, RouterARPUnchanged, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("conflict error rolls back", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(exactSQL(wantLockRouterARPHostSQL)).
			WillReturnRows(sqlmock.NewRows(lockCols).AddRow("00:11:22:33:44:55", MACSourceRouterARP, false, false))
		mock.ExpectExec(exactSQL(wantRouterARPConflictSQL)).WillReturnError(errNetworkRepo)
		mock.ExpectRollback()

		_, err := NewHostRepository(database).SetRouterARPMAC(ctx, id, ip, mac, vendor)

		require.ErrorIs(t, err, errNetworkRepo)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
