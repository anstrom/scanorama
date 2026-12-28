package db

import (
	"context"
	"fmt"
	"net"
	"testing"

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
