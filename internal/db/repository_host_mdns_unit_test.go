package db

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ownerRow is what evidence_owner returns for a read of host.
func ownerRow(host uuid.UUID, origin any) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"owner", "origin"}).AddRow(host, origin)
}

func TestHostRepository_UpdateMDNSInfo(t *testing.T) {
	const (
		lock   = `SELECT owner, origin FROM evidence_owner`
		update = `UPDATE hosts SET mdns_name = CASE.*mdns_model = CASE.*mdns_osxvers = CASE.*WHERE id = \$1`
		origin = `(192.0.2.7,,"1970-01-01 00:00:01+00",3)`
	)
	id, ip, lost := uuid.New(), IPAddr{IP: net.ParseIP("192.0.2.7")}, errors.New("connection lost")
	full := MDNSInfo{Name: "mac.local", Model: "Mac14,2", OSXVersion: "23",
		Snapshot: "1:1:", ObservedAt: time.UnixMilli(1000)}
	for _, tc := range []struct {
		name  string
		info  MDNSInfo
		mock  func(sqlmock.Sqlmock)
		saved bool
		err   error
	}{
		{name: "saved", info: full, saved: true, mock: func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectQuery(lock).WithArgs(id, "192.0.2.7", "1:1:", nil, time.UnixMilli(1000).UTC()).
				WillReturnRows(ownerRow(id, origin))
			m.ExpectExec(update).WithArgs(id, origin, "mac.local", "Mac14,2", "23",
				`[[{"Source":"mdns.device.model","ParserRef":"mdns.device.v1","Value":"Mac14,2"},`+
					`{"Source":"mdns.device.osxvers","ParserRef":"mdns.device.v1","Value":"23"}]]`,
				`[{"Source":"mdns.name","ParserRef":"","Value":"mac.local"}]`).WillReturnResult(sqlmock.NewResult(0, 1))
			m.ExpectCommit()
		}},
		{name: "not the holder of the address", info: MDNSInfo{Model: "iPad13,4"}, mock: func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectQuery(lock).WithArgs(id, "192.0.2.7", nil, nil, nil).
				WillReturnRows(sqlmock.NewRows([]string{"owner", "origin"}))
			m.ExpectRollback()
		}},
		{name: "begin fails", info: full, err: lost, mock: func(m sqlmock.Sqlmock) {
			m.ExpectBegin().WillReturnError(lost)
		}},
		{name: "lock fails", info: full, err: lost, mock: func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectQuery(lock).WillReturnError(lost)
			m.ExpectRollback()
		}},
		{name: "write fails", info: full, err: lost, mock: func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectQuery(lock).WillReturnRows(ownerRow(id, nil))
			m.ExpectExec(update).WillReturnError(lost)
			m.ExpectRollback()
		}},
		{name: "commit fails", info: full, err: lost, mock: func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectQuery(lock).WillReturnRows(ownerRow(id, nil))
			m.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, 1))
			m.ExpectCommit().WillReturnError(lost)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMockDB(t)
			tc.mock(mock)
			saved, err := NewHostRepository(db).UpdateMDNSInfo(t.Context(), id, ip, tc.info)
			assert.Equal(t, tc.saved, saved)
			assert.Equal(t, tc.err != nil, err != nil, "error %v", err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
