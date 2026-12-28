// Unit tests for host repository operations.
package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// upsertForScanColumns mirrors the RETURNING clause in UpsertForScan.
var upsertForScanColumns = []string{
	"id", "ip_address", "hostname", "mac_address", "vendor",
	"os_family", "os_name", "os_version", "os_confidence",
	"os_detected_at", "os_method", "os_details",
	"discovery_method", "response_time_ms", "ignore_scanning",
	"first_seen", "last_seen", "status", "hostname_source",
}

// ── UpsertForScan ─────────────────────────────────────────────────────────────

func TestUpsertForScan_Unit(t *testing.T) {
	now := time.Now()
	hostID := uuid.New()
	ip := IPAddr{IP: net.ParseIP("10.0.0.1")}

	t.Run("happy path — row returned, fields populated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`INSERT INTO hosts`).
			WillReturnRows(
				sqlmock.NewRows(upsertForScanColumns).AddRow(
					hostID, "10.0.0.1", nil, nil, nil,
					nil, nil, nil, nil,
					nil, nil, nil,
					nil, nil, false,
					now, now, "up", nil,
				),
			)

		host, err := NewHostRepository(db).UpsertForScan(context.Background(), ip, "up", "", "", time.Time{})

		require.NoError(t, err)
		require.NotNil(t, host)
		assert.Equal(t, hostID, host.ID)
		assert.Equal(t, "10.0.0.1", host.IPAddress.String())
		assert.Equal(t, "up", host.Status)
		assert.Nil(t, host.Hostname)
		assert.Nil(t, host.OSFamily)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("happy path — nullable fields populated", func(t *testing.T) {
		db, mock := newMockDB(t)
		hostname := "web-01.example.com"
		osFamily := "Linux"
		osName := "Ubuntu"
		osVersion := "22.04"
		osConfidence := 90
		osMethod := "nmap"
		discoveryMethod := "ping"
		responseTimeMS := 3
		mock.ExpectQuery(`INSERT INTO hosts`).
			WillReturnRows(
				sqlmock.NewRows(upsertForScanColumns).AddRow(
					hostID, "10.0.0.1", &hostname, nil, nil,
					&osFamily, &osName, &osVersion, &osConfidence,
					&now, &osMethod, nil,
					&discoveryMethod, &responseTimeMS, false,
					now, now, "up", "ptr",
				),
			)

		host, err := NewHostRepository(db).UpsertForScan(context.Background(), ip, "up", "", "", time.Time{})

		require.NoError(t, err)
		require.NotNil(t, host.Hostname)
		assert.Equal(t, hostname, *host.Hostname)
		require.NotNil(t, host.HostnameSource)
		assert.Equal(t, "ptr", *host.HostnameSource)
		assert.Equal(t, osFamily, *host.OSFamily)
		assert.Equal(t, osConfidence, *host.OSConfidence)
		assert.Equal(t, discoveryMethod, *host.DiscoveryMethod)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no row back means a MAC conflict held the host", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`INSERT INTO hosts`).
			WithArgs("10.0.0.1", "up", "", "bc:24:11:00:00:01", "", nil, "", uuid.Nil, false, nil,
				"Proxmox Server Solutions GmbH").
			WillReturnRows(sqlmock.NewRows(upsertForScanColumns))

		host, err := NewHostRepository(db).UpsertForScan(
			context.Background(), ip, "up", "", "bc:24:11:00:00:01", time.Time{})

		require.ErrorIs(t, err, ErrHostHeld)
		assert.Nil(t, host)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped and propagated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`INSERT INTO hosts`).
			WillReturnError(fmt.Errorf("connection reset by peer"))

		host, err := NewHostRepository(db).UpsertForScan(context.Background(), ip, "up", "", "", time.Time{})

		require.Error(t, err)
		assert.Nil(t, host)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── SetPTRHostname ────────────────────────────────────────────────────────────

func TestSetPTRHostname_Unit(t *testing.T) {
	id := uuid.New()
	host := &Host{ID: id, IPAddress: IPAddr{IP: net.ParseIP("192.0.2.1")}}
	for name, result := range map[string]driver.Result{
		"exec fails":          nil,
		"rows affected fails": sqlmock.NewErrorResult(fmt.Errorf("db unavailable")),
	} {
		t.Run(name, func(t *testing.T) {
			db, mock := newMockDB(t)
			exec := mock.ExpectExec(`UPDATE hosts SET hostname`).
				WithArgs(id, "192.0.2.1", nil, nil, "ptr.example.com", "ptr")
			if result == nil {
				exec.WillReturnError(fmt.Errorf("db unavailable"))
			} else {
				exec.WillReturnResult(result)
			}

			current, err := NewHostRepository(db).SetPTRHostname(context.Background(), host, "ptr.example.com")
			require.Error(t, err)
			assert.False(t, current)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// ── HeldByMACConflict ─────────────────────────────────────────────────────────

func TestHeldByMACConflict_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("reports a held host", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT NOT .*host_mac_conflicts`).
			WithArgs(id).
			WillReturnRows(sqlmock.NewRows([]string{"held"}).AddRow(true))

		held, err := NewHostRepository(db).HeldByMACConflict(context.Background(), id)

		require.NoError(t, err)
		assert.True(t, held)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is propagated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`host_mac_conflicts`).WillReturnError(fmt.Errorf("connection reset by peer"))

		_, err := NewHostRepository(db).HeldByMACConflict(context.Background(), id)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── MarkDownForScan ───────────────────────────────────────────────────────────

func TestMarkDownForScan_Unit(t *testing.T) {
	ip := IPAddr{IP: net.ParseIP("10.0.0.7")}
	const query = `^UPDATE hosts SET status = \$2 ` +
		`WHERE ip_address = \$1 AND NOT ip_vacated AND status IS DISTINCT FROM \$2 ` +
		`AND id = \(SELECT owner FROM scan_write_owner`

	t.Run("existing host — status updated, last_seen untouched", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(query).
			WithArgs("10.0.0.7", HostStatusDown, "", uuid.Nil, false, nil).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := NewHostRepository(db).MarkDownForScan(context.Background(), ip)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("unknown or already down address — no row matched, no error", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(query).
			WithArgs("10.0.0.7", HostStatusDown, "", uuid.Nil, false, nil).
			WillReturnResult(sqlmock.NewResult(0, 0))

		err := NewHostRepository(db).MarkDownForScan(context.Background(), ip)

		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is propagated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectExec(`UPDATE hosts`).
			WillReturnError(fmt.Errorf("connection reset by peer"))

		err := NewHostRepository(db).MarkDownForScan(context.Background(), ip)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── GetHost ───────────────────────────────────────────────────────────────────

func TestGetHost_Unit(t *testing.T) {
	id := uuid.New()

	// Both error cases return before fetchHostPorts fires, so no additional
	// mock expectations are needed beyond the initial SELECT.

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT").WillReturnError(sql.ErrNoRows)

		_, err := NewHostRepository(db).GetHost(context.Background(), id)

		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound),
			"expected CodeNotFound, got: %v", err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT").WillReturnError(fmt.Errorf("db error"))

		_, err := NewHostRepository(db).GetHost(context.Background(), id)

		require.Error(t, err)
		assert.False(t, errors.IsCode(err, errors.CodeNotFound))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// ── ListHosts ─────────────────────────────────────────────────────────────────

func TestListHosts_Unit(t *testing.T) {
	t.Run("count error is propagated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT COUNT").
			WillReturnError(fmt.Errorf("count failed"))

		_, _, err := NewHostRepository(db).ListHosts(context.Background(), &HostFilters{}, 0, 10)

		require.Error(t, err)
	})

	t.Run("list query error is propagated", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("SELECT COUNT").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery("SELECT").
			WillReturnError(fmt.Errorf("list failed"))

		_, _, err := NewHostRepository(db).ListHosts(context.Background(), &HostFilters{}, 0, 10)

		require.Error(t, err)
	})
}

// ── GetByIP ───────────────────────────────────────────────────────────────────

func TestGetByIP_Unit(t *testing.T) {
	ip := IPAddr{IP: net.ParseIP("10.0.0.1")}

	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnError(fmt.Errorf("timeout"))

		_, err := NewHostRepository(db).GetByIP(context.Background(), ip)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get host")
	})

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnError(sql.ErrNoRows)

		_, err := NewHostRepository(db).GetByIP(context.Background(), ip)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	})
}

// ── GetActiveHosts ────────────────────────────────────────────────────────────

func TestGetActiveHosts_Unit(t *testing.T) {
	t.Run("db error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).WillReturnError(fmt.Errorf("connection lost"))

		_, err := NewHostRepository(db).GetActiveHosts(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get active hosts")
	})

	t.Run("empty result returns nil slice without error", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT`).
			WillReturnRows(sqlmock.NewRows([]string{
				"ip_address", "status", "last_seen", "open_ports", "total_ports_scanned",
			}))

		hosts, err := NewHostRepository(db).GetActiveHosts(context.Background())
		require.NoError(t, err)
		assert.Empty(t, hosts)
	})
}

// ── fetchHostPorts ────────────────────────────────────────────────────────────

func TestFetchHostPorts_Unit(t *testing.T) {
	hostID := uuid.New()
	now := time.Now().UTC()
	portCols := []string{"port", "protocol", "state", "service_name", "scanned_at"}

	t.Run("query error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT DISTINCT`).WillReturnError(fmt.Errorf("db error"))

		host := &Host{}
		err := NewHostRepository(db).fetchHostPorts(context.Background(), hostID, host)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "query host ports")
	})

	t.Run("scan error propagates", func(t *testing.T) {
		db, mock := newMockDB(t)
		// Return a row with wrong column count to force a scan error.
		mock.ExpectQuery(`SELECT DISTINCT`).
			WillReturnRows(sqlmock.NewRows([]string{"port"}).AddRow(80))

		host := &Host{}
		err := NewHostRepository(db).fetchHostPorts(context.Background(), hostID, host)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to scan port row")
	})

	t.Run("populates ports and counts open and observed ports", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT DISTINCT`).WillReturnRows(
			sqlmock.NewRows(portCols).
				AddRow(80, "tcp", "open", "http", now).
				AddRow(443, "tcp", "open", "https", now).
				AddRow(8080, "tcp", "closed", "", now).
				AddRow(53, "udp", "filtered", "", now))

		host := &Host{}
		err := NewHostRepository(db).fetchHostPorts(context.Background(), hostID, host)
		require.NoError(t, err)
		assert.Equal(t, 2, host.OpenPorts)
		assert.Equal(t, 4, host.ObservedPorts)
		assert.Len(t, host.Ports, 4)
		assert.Equal(t, 80, host.Ports[0].Port)
		assert.Equal(t, "http", host.Ports[0].Service)
	})
}

// ── fetchHostScanCount ────────────────────────────────────────────────────────

func TestFetchHostScanCount_Unit(t *testing.T) {
	hostID := uuid.New()

	t.Run("populates ScanCount on success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(7))

		host := &Host{}
		NewHostRepository(db).fetchHostScanCount(context.Background(), hostID, host)
		assert.Equal(t, 7, host.ScanCount)
	})

	t.Run("db error is non-fatal — ScanCount stays zero", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`SELECT COUNT`).WillReturnError(fmt.Errorf("timeout"))

		host := &Host{}
		// Should not panic or return an error — just log and continue.
		NewHostRepository(db).fetchHostScanCount(context.Background(), hostID, host)
		assert.Equal(t, 0, host.ScanCount)
	})
}

// ── UpdateHost ────────────────────────────────────────────────────────────────

func TestUpdateHost_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("begin tx error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin().WillReturnError(fmt.Errorf("tx unavailable"))

		hostname := "srv"
		_, err := NewHostRepository(db).UpdateHost(context.Background(), id, UpdateHostInput{Hostname: &hostname})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to begin transaction")
	})

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts`).
			WillReturnRows(sqlmock.NewRows([]string{"is_vip"}))
		mock.ExpectRollback()

		hostname := "srv"
		_, err := NewHostRepository(db).UpdateHost(context.Background(), id, UpdateHostInput{Hostname: &hostname})
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	})

	t.Run("empty input returns validation error without hitting DB", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts`).
			WillReturnRows(sqlmock.NewRows([]string{"is_vip"}).AddRow(false))
		mock.ExpectRollback()

		_, err := NewHostRepository(db).UpdateHost(context.Background(), id, UpdateHostInput{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no valid fields to update")
	})

	t.Run("update exec error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		hostname := "new-host"
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts`).
			WillReturnRows(sqlmock.NewRows([]string{"is_vip"}).AddRow(false))
		mock.ExpectExec(`UPDATE hosts`).WillReturnError(fmt.Errorf("constraint violation"))
		mock.ExpectRollback()

		_, err := NewHostRepository(db).UpdateHost(context.Background(), id, UpdateHostInput{Hostname: &hostname})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "update host")
	})

	t.Run("empty hostname is stored as NULL", func(t *testing.T) {
		db, mock := newMockDB(t)
		empty := ""
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts`).
			WillReturnRows(sqlmock.NewRows([]string{"is_vip"}).AddRow(false))
		mock.ExpectExec(`UPDATE hosts SET hostname = NULL, hostname_source = NULL WHERE id = \$1`).
			WithArgs(id).
			WillReturnError(fmt.Errorf("stop after update"))
		mock.ExpectRollback()

		_, err := NewHostRepository(db).UpdateHost(context.Background(), id, UpdateHostInput{Hostname: &empty})
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("non-empty hostname is bound as a parameter", func(t *testing.T) {
		db, mock := newMockDB(t)
		hostname := "web-01"
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts`).
			WillReturnRows(sqlmock.NewRows([]string{"is_vip"}).AddRow(false))
		mock.ExpectExec(`UPDATE hosts SET hostname = \$1, hostname_source = \$2 WHERE id = \$3`).
			WithArgs(hostname, "manual", id).
			WillReturnError(fmt.Errorf("stop after update"))
		mock.ExpectRollback()

		_, err := NewHostRepository(db).UpdateHost(context.Background(), id, UpdateHostInput{Hostname: &hostname})
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty notes are stored as NULL", func(t *testing.T) {
		db, mock := newMockDB(t)
		empty := ""
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts`).
			WillReturnRows(sqlmock.NewRows([]string{"is_vip"}).AddRow(false))
		mock.ExpectExec(`UPDATE hosts SET notes = NULL WHERE id = \$1`).
			WithArgs(id).
			WillReturnError(fmt.Errorf("stop after update"))
		mock.ExpectRollback()

		_, err := NewHostRepository(db).UpdateHost(context.Background(), id, UpdateHostInput{Notes: &empty})
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("non-empty notes are bound as a parameter", func(t *testing.T) {
		db, mock := newMockDB(t)
		notes := "rack 4"
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts`).
			WillReturnRows(sqlmock.NewRows([]string{"is_vip"}).AddRow(false))
		mock.ExpectExec(`UPDATE hosts SET notes = \$1 WHERE id = \$2`).
			WithArgs(notes, id).
			WillReturnError(fmt.Errorf("stop after update"))
		mock.ExpectRollback()

		_, err := NewHostRepository(db).UpdateHost(context.Background(), id, UpdateHostInput{Notes: &notes})
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("hostname and notes are both applied", func(t *testing.T) {
		db, mock := newMockDB(t)
		hostname := "web-01"
		notes := "rack 4"
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts`).
			WillReturnRows(sqlmock.NewRows([]string{"is_vip"}).AddRow(false))
		mock.ExpectExec(
			`UPDATE hosts SET hostname = \$1, hostname_source = \$2, notes = \$3 WHERE id = \$4`).
			WithArgs(hostname, "manual", notes, id).
			WillReturnError(fmt.Errorf("stop after update"))
		mock.ExpectRollback()

		_, err := NewHostRepository(db).UpdateHost(context.Background(), id,
			UpdateHostInput{Hostname: &hostname, Notes: &notes})
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("row lock error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts`).WillReturnError(fmt.Errorf("db error"))
		mock.ExpectRollback()

		hostname := "x"
		_, err := NewHostRepository(db).UpdateHost(context.Background(), id, UpdateHostInput{Hostname: &hostname})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "lock host for update")
	})
}

// ── DeleteHost ────────────────────────────────────────────────────────────────

func TestDeleteHost_Unit(t *testing.T) {
	id := uuid.New()

	t.Run("begin tx error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin().WillReturnError(fmt.Errorf("tx error"))

		err := NewHostRepository(db).DeleteHost(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to begin transaction")
	})

	t.Run("not found returns CodeNotFound", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT EXISTS`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectRollback()

		err := NewHostRepository(db).DeleteHost(context.Background(), id)
		require.Error(t, err)
		assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	})

	t.Run("delete exec error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT EXISTS`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectExec(`DELETE FROM hosts`).WillReturnError(fmt.Errorf("foreign key"))
		mock.ExpectRollback()

		err := NewHostRepository(db).DeleteHost(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "delete host")
	})

	t.Run("success", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT EXISTS`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectExec(`DELETE FROM hosts`).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		err := NewHostRepository(db).DeleteHost(context.Background(), id)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("existence check error is wrapped", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnError(fmt.Errorf("db error"))
		mock.ExpectRollback()

		err := NewHostRepository(db).DeleteHost(context.Background(), id)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "check host existence")
	})
}

// ── buildHostFilters — vendor filter ─────────────────────────────────────────

func TestBuildHostFilters_VendorFilter(t *testing.T) {
	t.Run("vendor filter adds ILIKE clause", func(t *testing.T) {
		whereClause, args := buildHostFilters(&HostFilters{Vendor: "Cisco"})
		assert.Contains(t, whereClause, "h.vendor ILIKE")
		assert.Contains(t, args, "%Cisco%")
	})

	t.Run("vendor filter combined with status filter", func(t *testing.T) {
		whereClause, args := buildHostFilters(&HostFilters{Status: "up", Vendor: "Apple"})
		assert.Contains(t, whereClause, "h.status")
		assert.Contains(t, whereClause, "h.vendor ILIKE")
		assert.Len(t, args, 2)
		assert.Equal(t, "up", args[0])
		assert.Equal(t, "%Apple%", args[1])
	})

	t.Run("empty vendor does not add WHERE clause", func(t *testing.T) {
		whereClause, args := buildHostFilters(&HostFilters{Vendor: ""})
		assert.Empty(t, whereClause)
		assert.Nil(t, args)
	})

	t.Run("vendor pattern wraps value in percent signs", func(t *testing.T) {
		_, args := buildHostFilters(&HostFilters{Vendor: "Dell"})
		require.Len(t, args, 1)
		assert.Equal(t, "%Dell%", args[0])
	})
}

// ── ListHosts — vendor filter ─────────────────────────────────────────────────

func TestListHosts_WithVendorFilter(t *testing.T) {
	db, mock := newMockDB(t)

	// COUNT query issued first.
	mock.ExpectQuery("SELECT COUNT").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	// SELECT query issued second — return empty rows so scanHostRows exits cleanly.
	mock.ExpectQuery("SELECT").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	hosts, total, err := NewHostRepository(db).ListHosts(
		context.Background(),
		&HostFilters{Vendor: "Apple"},
		0, 10,
	)

	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.Empty(t, hosts)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A sort by a column with many equal values needs a tiebreaker, or hosts
// repeat or vanish across page boundaries.
func TestListHosts_OrdersTiesByID(t *testing.T) {
	for _, sortBy := range []string{"", "status", "vendor"} {
		t.Run("sort_by="+sortBy, func(t *testing.T) {
			db, mock := newMockDB(t)
			mock.ExpectQuery("SELECT COUNT").
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			mock.ExpectQuery(`ORDER BY \S+ (ASC|DESC) NULLS LAST, h\.id LIMIT`).
				WillReturnRows(sqlmock.NewRows([]string{"id"}))

			_, _, err := NewHostRepository(db).ListHosts(
				context.Background(), &HostFilters{SortBy: sortBy}, 0, 10)

			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestListHosts_SortsByID(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery("SELECT COUNT").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`ORDER BY h\.id ASC NULLS LAST LIMIT`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	_, _, err := NewHostRepository(db).ListHosts(
		context.Background(), &HostFilters{SortBy: "id", SortOrder: "asc"}, 0, 10)

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── GetHost success path (exercises applyHostScanVars) ────────────────────────

// getHostColumns lists the columns returned by the GetHost SELECT in the
// same order they are scanned into hostScanVars / Host fields.
var getHostColumns = []string{
	"id", "ip_address", "hostname", "mac_address", "vendor",
	"os_family", "os_name", "os_version", "os_confidence",
	"os_detected_at", "os_method", "os_details",
	"discovery_method",
	"response_time_ms", "response_time_min_ms", "response_time_max_ms", "response_time_avg_ms",
	"ignore_scanning", "exclude_scheduled_scans", "ip_vacated", "is_vip", "vip_reason",
	"first_seen", "last_seen", "status",
	"status_changed_at", "previous_status", "timeout_count",
	"tags",
	"knowledge_score", "last_port_scan_at", "last_port_scan_ports",
	"mdns_name", "mdns_model", "mdns_osxvers",
	"custom_name", "hostname_source", "notes",
	"device_type", "device_type_source", "device_type_confidence", "hardware_override", "shared_mac",
	"open_port_keys",
	"device_type_evidence", "vip_hint",
	"os_source", "mac_source", "scan_duration_ms", "scan_port_count", "slow",
}

func TestGetHost_Success(t *testing.T) {
	id := uuid.New()
	now := time.Now().UTC()

	hostname := "web-01.example.com"
	vendor := "Apple"
	osFamily := "Linux"
	osName := "Ubuntu"
	osVersion := "22.04"
	osConfidence := 90
	osMethod := "nmap"
	discovery := "arp"
	rtt := 12
	rttMin := 8
	rttMax := 20
	rttAvg := 14
	ignore := false
	prevStatus := "down"
	notes := "rack 4, owned by infra"

	db, mock := newMockDB(t)

	// Main SELECT — one fully-populated row (includes tags and mDNS columns).
	mock.ExpectQuery(`SELECT`).
		WillReturnRows(sqlmock.NewRows(getHostColumns).AddRow(
			id, "10.0.0.1", &hostname, nil, &vendor,
			&osFamily, &osName, &osVersion, &osConfidence,
			&now, &osMethod, nil,
			&discovery,
			&rtt, &rttMin, &rttMax, &rttAvg,
			&ignore, true, false, false, nil,
			now, now, "up",
			&now, &prevStatus, 3,
			pq.StringArray{},
			60,         // knowledge_score
			&now, 1000, // last_port_scan_at, last_port_scan_ports
			nil,             // mdns_name
			"Mac14,2", "23", // mdns_model, mdns_osxvers
			nil,                                   // custom_name
			nil,                                   // hostname_source
			&notes,                                // notes
			"printer", "inferred", 85, nil, false, // device_type, device_type_source, device_type_confidence
			pq.StringArray{"9100/tcp"},                                    // open_port_keys
			[]byte(`[{"source":"port","detail":"9100/tcp","points":25}]`), // device_type_evidence
			"", "manual", "arp_router", 42000, 100, true, // os_source, mac_source, scan timing
		))

	// fetchHostPorts — return empty result set (no ports for this host).
	mock.ExpectQuery(`SELECT DISTINCT`).
		WillReturnRows(sqlmock.NewRows([]string{"port", "protocol", "state", "service_name", "scanned_at"}))

	// fetchHostScanCount — return a scan count.
	mock.ExpectQuery(`SELECT COUNT`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(5))

	// GetHostGroups — return empty result set (host belongs to no groups).
	mock.ExpectQuery(`SELECT hg.id`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "color"}))

	host, err := NewHostRepository(db).GetHost(context.Background(), id)

	require.NoError(t, err)
	require.NotNil(t, host)
	assert.Equal(t, id, host.ID)
	assert.Equal(t, "10.0.0.1", host.IPAddress.String())
	assert.Equal(t, "up", host.Status)
	require.NotNil(t, host.Hostname)
	assert.Equal(t, hostname, *host.Hostname)
	require.NotNil(t, host.Vendor)
	assert.Equal(t, vendor, *host.Vendor)
	require.NotNil(t, host.OSFamily)
	assert.Equal(t, osFamily, *host.OSFamily)
	require.NotNil(t, host.ResponseTimeMS)
	assert.Equal(t, rtt, *host.ResponseTimeMS)
	require.NotNil(t, host.ResponseTimeMinMS)
	assert.Equal(t, rttMin, *host.ResponseTimeMinMS)
	require.NotNil(t, host.PreviousStatus)
	assert.Equal(t, prevStatus, *host.PreviousStatus)
	assert.Equal(t, 3, host.TimeoutCount)
	assert.True(t, host.ExcludeScheduledScans)
	assert.Equal(t, 5, host.ScanCount)
	assert.Equal(t, "Mac14,2", *host.MDNSModel)
	assert.Equal(t, "23", *host.MDNSOSXVersion)
	assert.Equal(t, 42000, *host.ScanDurationMs)
	require.NotNil(t, host.Notes)
	assert.Equal(t, notes, *host.Notes)
	require.NotNil(t, host.DeviceType)
	assert.Equal(t, "printer", *host.DeviceType)
	require.NotNil(t, host.DeviceTypeSource)
	assert.Equal(t, "inferred", *host.DeviceTypeSource)
	require.NotNil(t, host.DeviceTypeConfidence)
	assert.Equal(t, 85, *host.DeviceTypeConfidence)
	assert.JSONEq(t, `[{"source":"port","detail":"9100/tcp","points":25}]`, string(host.DeviceTypeEvidence))
	require.NotNil(t, host.OSSource)
	assert.Equal(t, "manual", *host.OSSource)
	require.NotNil(t, host.MACSource)
	assert.Equal(t, MACSourceRouterARP, *host.MACSource)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBuildHostFilters_OSFamily(t *testing.T) {
	t.Run("exact family uses the column", func(t *testing.T) {
		where, args := buildHostFilters(&HostFilters{OSFamily: "Embedded"})
		assert.Equal(t, "WHERE h.os_family = $1", where)
		assert.Equal(t, []interface{}{"Embedded"}, args)
	})
	t.Run("names from before normalization are normalized", func(t *testing.T) {
		where, args := buildHostFilters(&HostFilters{OSFamily: "FreeBSD"})
		assert.Equal(t, "WHERE h.os_family = $1", where)
		assert.Equal(t, []interface{}{"BSD"}, args)
		_, args = buildHostFilters(&HostFilters{OSFamily: "linux"})
		assert.Equal(t, []interface{}{"Linux"}, args)
	})
	t.Run("unknown selects hosts without a family", func(t *testing.T) {
		where, args := buildHostFilters(&HostFilters{OSFamily: "unknown"})
		assert.Equal(t, "WHERE COALESCE(NULLIF(h.os_family, ''), 'Unknown') = $1", where)
		assert.Equal(t, []interface{}{"Unknown"}, args)
	})
}

func TestBuildHostUpdateSet_OSFieldsMarkTheOSManual(t *testing.T) {
	family := "Linux"
	parts, args := buildHostUpdateSet(UpdateHostInput{OSFamily: &family})
	assert.Equal(t, []string{
		"os_family = $1", "os_source = 'manual'", "os_confidence = NULL", "os_details = " + manualOSDetailsSQL,
	}, parts, "an OS saved here drops the reason an earlier manual OS was set with and nmap's confidence")
	assert.Equal(t, []interface{}{"Linux"}, args)

	notes := "x"
	parts, _ = buildHostUpdateSet(UpdateHostInput{Notes: &notes})
	assert.NotContains(t, parts, "os_source = 'manual'", "other fields leave the OS source alone")
}

func TestBuildHostFilters_DeviceTypeSourceAndConfidence(t *testing.T) {
	maxConf := 59
	where, args := buildHostFilters(&HostFilters{Status: "up", DeviceTypeSource: "inferred", MaxConfidence: &maxConf})
	assert.Equal(t, "WHERE h.status = $1 AND h.device_type_source = $2 AND "+
		"h.device_type_source = 'inferred' AND COALESCE(h.device_type_confidence, 0) <= $3", where)
	assert.Equal(t, []interface{}{"up", "inferred", 59}, args)

	where, args = buildHostFilters(&HostFilters{DeviceTypeSource: "unclassified"})
	assert.Equal(t, "WHERE h.device_type_source IS NULL", where)
	assert.Empty(t, args)

	where, _ = buildHostFilters(&HostFilters{DeviceTypeSource: "manual"})
	assert.Equal(t, "WHERE h.device_type_source = $1", where)
}

func TestValidHostSortColumns_DeviceTypeConfidence(t *testing.T) {
	assert.Equal(t, "h.device_type_confidence", validHostSortColumns["device_type_confidence"])
}

func TestSlowTargetsLookupFailure(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery("SELECT host").WillReturnError(sql.ErrConnDone)
	_, _, err := NewHostRepository(database).ListHosts(
		context.Background(), &HostFilters{SlowTargets: []string{"::1"}}, 0, 1)
	require.ErrorContains(t, err, "look up slow targets")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateHost_VIPCleanupFailureRollsBack(t *testing.T) {
	database, mock := newMockDB(t)
	id, flag := uuid.New(), true
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT is_vip FROM hosts").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"is_vip"}).AddRow(false))
	mock.ExpectExec("UPDATE hosts SET is_vip").WithArgs(true, id).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("DELETE FROM host_mac_conflicts").WithArgs(id).WillReturnError(context.Canceled)
	mock.ExpectRollback()
	_, err := NewHostRepository(database).UpdateHost(context.Background(), id, UpdateHostInput{IsVIP: &flag})
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_UpdateHost_ExpectedNotes(t *testing.T) {
	id, notes, expected := uuid.New(), "new", "old"
	mockStored := func(mock sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT is_vip FROM hosts WHERE id = \$1 FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"is_vip"}).AddRow(false))
		return mock.ExpectQuery(`SELECT COALESCE\(notes, ''\) FROM hosts`).WithArgs(id)
	}
	update := func(db *DB) error {
		_, err := NewHostRepository(db).UpdateHost(context.Background(), id,
			UpdateHostInput{Notes: &notes, ExpectedNotes: &expected})
		return err
	}

	t.Run("other notes stored", func(t *testing.T) {
		db, mock := newMockDB(t)
		mockStored(mock).WillReturnRows(sqlmock.NewRows([]string{"notes"}).AddRow("other"))
		mock.ExpectRollback()
		assert.True(t, errors.IsConflict(update(db)))
		require.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("read error", func(t *testing.T) {
		db, mock := newMockDB(t)
		mockStored(mock).WillReturnError(fmt.Errorf("connection reset"))
		mock.ExpectRollback()
		err := update(db)
		require.Error(t, err)
		assert.False(t, errors.IsConflict(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestHostRepository_AppendNotes_DBError(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectExec(`UPDATE hosts SET notes`).WillReturnError(fmt.Errorf("connection reset"))
	_, err := NewHostRepository(db).AppendNotes(context.Background(), uuid.New(), "x")
	assert.True(t, errors.IsCode(err, errors.CodeDatabaseQuery))
	require.NoError(t, mock.ExpectationsWereMet())
}
