package db

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// deviceCols are the columns returned by the devices SELECT.
var deviceCols = []string{"id", "name", "notes", "created_at", "updated_at"}

func makeDeviceRow(id uuid.UUID, name string) *sqlmock.Rows {
	now := time.Now().UTC()
	return sqlmock.NewRows(deviceCols).AddRow(id, name, nil, now, now)
}

// ── NewDeviceRepository ───────────────────────────────────────────────────

func TestDeviceRepository_New(t *testing.T) {
	db, _ := newMockDB(t)
	repo := NewDeviceRepository(db)
	require.NotNil(t, repo)
}

// ── CreateDevice ─────────────────────────────────────────────────────────

func TestDeviceRepository_CreateDevice_Success(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()

	mock.ExpectQuery(`INSERT INTO devices`).
		WithArgs("My Router", nil).
		WillReturnRows(makeDeviceRow(id, "My Router"))

	device, err := NewDeviceRepository(db).CreateDevice(context.Background(), CreateDeviceInput{
		Name: "My Router",
	})

	require.NoError(t, err)
	assert.Equal(t, "My Router", device.Name)
	assert.Equal(t, id, device.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeviceRepository_CreateDevice_UniqueConflict(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery(`INSERT INTO devices`).
		WillReturnError(&pq.Error{Code: pqerror.UniqueViolation})

	_, err := NewDeviceRepository(db).CreateDevice(context.Background(), CreateDeviceInput{Name: "Router"})

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeConflict))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── GetDevice ─────────────────────────────────────────────────────────────

func TestDeviceRepository_GetDevice_Success(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()

	mock.ExpectQuery(`SELECT id, name, notes, created_at, updated_at FROM devices WHERE id`).
		WithArgs(id).
		WillReturnRows(makeDeviceRow(id, "Switch"))

	device, err := NewDeviceRepository(db).GetDevice(context.Background(), id)

	require.NoError(t, err)
	assert.Equal(t, id, device.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeviceRepository_GetDevice_NotFound(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery(`SELECT id, name, notes, created_at, updated_at FROM devices WHERE id`).
		WillReturnRows(sqlmock.NewRows(deviceCols)) // empty

	_, err := NewDeviceRepository(db).GetDevice(context.Background(), uuid.New())

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── UpdateDevice ─────────────────────────────────────────────────────────

func TestDeviceRepository_UpdateDevice_Success(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	newName := "Updated Router"

	mock.ExpectQuery(`UPDATE devices SET`).
		WithArgs(id, &newName, (*string)(nil)).
		WillReturnRows(makeDeviceRow(id, newName))

	device, err := NewDeviceRepository(db).UpdateDevice(context.Background(), id, UpdateDeviceInput{
		Name: &newName,
	})

	require.NoError(t, err)
	assert.Equal(t, newName, device.Name)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeviceRepository_UpdateDevice_NotFound(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery(`UPDATE devices SET`).
		WillReturnRows(sqlmock.NewRows(deviceCols)) // empty = no match

	_, err := NewDeviceRepository(db).UpdateDevice(context.Background(), uuid.New(), UpdateDeviceInput{})

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── DeleteDevice ─────────────────────────────────────────────────────────

func TestDeviceRepository_DeleteDevice_Success(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()

	mock.ExpectExec(`DELETE FROM devices`).
		WithArgs(id).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := NewDeviceRepository(db).DeleteDevice(context.Background(), id)

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeviceRepository_DeleteDevice_NotFound(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectExec(`DELETE FROM devices`).
		WillReturnResult(sqlmock.NewResult(0, 0)) // 0 rows affected

	err := NewDeviceRepository(db).DeleteDevice(context.Background(), uuid.New())

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── AttachHost ────────────────────────────────────────────────────────────

func TestDeviceRepository_AttachHost_Success(t *testing.T) {
	db, mock := newMockDB(t)
	deviceID, hostID := uuid.New(), uuid.New()

	mock.ExpectExec(`UPDATE hosts SET device_id`).
		WithArgs(deviceID, hostID).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := NewDeviceRepository(db).AttachHost(context.Background(), deviceID, hostID)

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeviceRepository_AttachHost_NotFound(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectExec(`UPDATE hosts SET device_id`).
		WillReturnResult(sqlmock.NewResult(0, 0))

	err := NewDeviceRepository(db).AttachHost(context.Background(), uuid.New(), uuid.New())

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeviceRepository_AttachHost_DeviceNotFound(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectExec(`UPDATE hosts SET device_id`).
		WillReturnError(&pq.Error{Code: pqerror.ForeignKeyViolation})

	err := NewDeviceRepository(db).AttachHost(context.Background(), uuid.New(), uuid.New())

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeNotFound))
	assert.ErrorContains(t, err, "device not found")
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── DetachHost ────────────────────────────────────────────────────────────

func TestDeviceRepository_DetachHost_Success(t *testing.T) {
	db, mock := newMockDB(t)
	deviceID, hostID := uuid.New(), uuid.New()

	mock.ExpectExec(`UPDATE hosts SET device_id = NULL`).
		WithArgs(hostID, deviceID).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := NewDeviceRepository(db).DetachHost(context.Background(), deviceID, hostID)

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ListDevices ───────────────────────────────────────────────────────────

func TestDeviceRepository_ListDevices_Empty(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery(`SELECT d.id, d.name`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "mac_count", "host_count"}))

	result, err := NewDeviceRepository(db).ListDevices(context.Background())

	require.NoError(t, err)
	assert.Empty(t, result)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeviceRepository_ListDevices_ReturnsRows(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()

	mock.ExpectQuery(`SELECT d.id, d.name`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "mac_count", "host_count"}).
			AddRow(id, "Router", 2, 3))

	result, err := NewDeviceRepository(db).ListDevices(context.Background())

	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "Router", result[0].Name)
	assert.Equal(t, 2, result[0].MACCount)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── FindDeviceByMAC ───────────────────────────────────────────────────────

func TestDeviceRepository_FindDeviceByMAC_Found(t *testing.T) {
	hostID := uuid.New()
	db, mock := newMockDB(t)
	id := uuid.New()

	mock.ExpectQuery(`SELECT d.id, d.name, d.notes, d.created_at, d.updated_at`).
		WithArgs(hostID).
		WillReturnRows(makeDeviceRow(id, "Router"))

	device, err := NewDeviceRepository(db).FindDeviceByMAC(context.Background(), hostID)

	require.NoError(t, err)
	require.NotNil(t, device)
	assert.Equal(t, id, device.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeviceRepository_FindDeviceByMAC_NotFound(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery(`SELECT d.id, d.name, d.notes, d.created_at, d.updated_at`).
		WillReturnRows(sqlmock.NewRows(deviceCols)) // empty

	device, err := NewDeviceRepository(db).FindDeviceByMAC(context.Background(), uuid.New())

	require.NoError(t, err)
	assert.Nil(t, device, "no match should return nil, nil")
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── FindDevicesByName ─────────────────────────────────────────────────────

func TestDeviceRepository_FindDevicesByName_Results(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()

	mock.ExpectQuery(`SELECT d.id, d.name, d.notes, d.created_at, d.updated_at`).
		WithArgs("router.local", "mdns").
		WillReturnRows(makeDeviceRow(id, "Router"))

	devices, err := NewDeviceRepository(db).FindDevicesByName(context.Background(), "router.local", "mdns")

	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.Equal(t, id, devices[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── GetDeviceDetail ──────────────────────────────────────────────────────────

func TestDeviceRepository_GetDeviceDetail_HostDeviceTypes(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	now := time.Now().UTC()
	manual := "manual"

	mock.ExpectQuery(`SELECT id, name, notes, created_at, updated_at FROM devices WHERE id`).
		WithArgs(id).
		WillReturnRows(makeDeviceRow(id, "Printer"))
	mock.ExpectQuery(`FROM device_known_macs`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"id", "device_id", "mac_address", "first_seen", "last_seen"}))
	mock.ExpectQuery(`FROM device_known_names`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"id", "device_id", "name", "source", "first_seen", "last_seen"}))
	mock.ExpectQuery(`COALESCE\(device_type, 'unknown'\), device_type_source\s+FROM hosts WHERE device_id`).
		WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "ip_address", "mac_address", "hostname", "status", "os_family",
			"vendor", "first_seen", "last_seen", "device_type", "device_type_source",
		}).
			AddRow(uuid.New(), "10.0.0.5", nil, nil, "up", nil, nil, now, now, "printer", &manual).
			AddRow(uuid.New(), "10.0.0.6", nil, nil, "up", nil, nil, now, now, "unknown", nil))

	detail, err := NewDeviceRepository(db).GetDeviceDetail(context.Background(), id)
	require.NoError(t, err)
	require.Len(t, detail.Hosts, 2)
	assert.Equal(t, "printer", detail.Hosts[0].DeviceType)
	require.NotNil(t, detail.Hosts[0].DeviceTypeSource)
	assert.Equal(t, "manual", *detail.Hosts[0].DeviceTypeSource)
	assert.Equal(t, "unknown", detail.Hosts[1].DeviceType)
	assert.Nil(t, detail.Hosts[1].DeviceTypeSource)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeviceRepository_UpdateMDNSInfo(t *testing.T) {
	db, mock := newMockDB(t)
	id, ip := uuid.New(), IPAddr{IP: net.ParseIP("192.0.2.7")}
	ctx, repo := context.Background(), NewDeviceRepository(db)
	const update = `UPDATE hosts SET mdns_name = COALESCE.*` +
		`mdns_model = COALESCE.*mdns_osxvers = COALESCE.*` +
		`WHERE id = \(SELECT owner FROM held\)`
	mock.ExpectExec(update).WithArgs(id, "192.0.2.7", "mac.local", "Mac14,2", "23", "",
		sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	saved, err := repo.UpdateMDNSInfo(ctx, id, ip, MDNSInfo{Name: "mac.local", Model: "Mac14,2", OSXVersion: "23"})
	require.NoError(t, err)
	assert.True(t, saved)

	mock.ExpectExec(update).WithArgs(id, "192.0.2.7", "", "iPad13,4", "", "",
		sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	saved, err = repo.UpdateMDNSInfo(ctx, id, ip, MDNSInfo{Model: "iPad13,4"})
	require.NoError(t, err)
	assert.False(t, saved, "the host no longer holds the address")

	for _, failure := range []func(*sqlmock.ExpectedExec){
		func(e *sqlmock.ExpectedExec) { e.WillReturnError(fmt.Errorf("write failed")) },
		func(e *sqlmock.ExpectedExec) { e.WillReturnResult(sqlmock.NewErrorResult(fmt.Errorf("no count"))) },
	} {
		failure(mock.ExpectExec(update))
		saved, err = repo.UpdateMDNSInfo(ctx, id, ip, MDNSInfo{Model: "iPad13,4"})
		require.Error(t, err)
		assert.False(t, saved)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
