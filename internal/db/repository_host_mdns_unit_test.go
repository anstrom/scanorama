package db

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostRepository_UpdateMDNSInfo(t *testing.T) {
	db, mock := newMockDB(t)
	id, ip := uuid.New(), IPAddr{IP: net.ParseIP("192.0.2.7")}
	ctx, repo := context.Background(), NewHostRepository(db)
	const update = `UPDATE hosts SET mdns_name = COALESCE.*` +
		`mdns_model = CASE.*mdns_osxvers = COALESCE.*` +
		`WHERE id = \(SELECT id FROM held\)`
	mock.ExpectExec(update).WithArgs(id, "192.0.2.7", "1:1:", nil, time.UnixMilli(1000).UTC(),
		"mac.local", "Mac14,2", "23", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	saved, err := repo.UpdateMDNSInfo(ctx, id, ip, MDNSInfo{Name: "mac.local", Model: "Mac14,2", OSXVersion: "23",
		Snapshot: "1:1:", ObservedAt: time.UnixMilli(1000)})
	require.NoError(t, err)
	assert.True(t, saved)

	mock.ExpectExec(update).WithArgs(id, "192.0.2.7", nil, nil, nil, "", "iPad13,4", "",
		`[[{"Source":"mdns.device.model","ParserRef":"mdns.device.v1","Value":"iPad13,4"}]]`).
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
