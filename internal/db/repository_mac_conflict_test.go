package db

import (
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestMACConflictReportValidation(t *testing.T) {
	valid := MACConflictReport{
		HostID: uuid.New(), RunID: uuid.New(), ObserverID: uuid.New(), ObserverName: " Office ",
		ObservedIP: "2001:db8:0:0::1", MAC: " 0200.0000.00AB ", ObservedAt: time.Now(),
	}
	cases := map[string]func(*MACConflictReport){
		"host":         func(r *MACConflictReport) { r.HostID = uuid.Nil },
		"run":          func(r *MACConflictReport) { r.RunID = uuid.Nil },
		"observer":     func(r *MACConflictReport) { r.ObserverID = uuid.Nil },
		"blank":        func(r *MACConflictReport) { r.ObserverName = " \t" },
		"nul":          func(r *MACConflictReport) { r.ObserverName = "office\x00" },
		"encoding":     func(r *MACConflictReport) { r.ObserverName = "\xff" },
		"time":         func(r *MACConflictReport) { r.ObservedAt = time.Time{} },
		"out of range": func(r *MACConflictReport) { r.ObservedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) },
		"scope":        func(r *MACConflictReport) { r.ObservedIP = "fe80::1%eth0" },
		"subnet":       func(r *MACConflictReport) { r.ObservedIP = "192.0.2.0/24" },
		"unspecified":  func(r *MACConflictReport) { r.ObservedIP = "::" },
		"multicast":    func(r *MACConflictReport) { r.ObservedIP = "ff02::1" },
		"missing MAC":  func(r *MACConflictReport) { r.MAC = "" },
		"zero":         func(r *MACConflictReport) { r.MAC = "00:00:00:00:00:00" },
		"broadcast":    func(r *MACConflictReport) { r.MAC = "ff:ff:ff:ff:ff:ff" },
		"group":        func(r *MACConflictReport) { r.MAC = "01:00:5e:00:00:01" },
		"EUI-64":       func(r *MACConflictReport) { r.MAC = "02:00:00:00:00:00:00:01" },
	}
	database, mock := newMockDB(t)
	for name, edit := range cases {
		report := valid
		edit(&report)
		id, err := NewHostRepository(database).RecordMACConflict(t.Context(), report)
		assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), "%s: %v", name, err)
		assert.Equal(t, uuid.Nil, id, name)
	}
	require.NoError(t, mock.ExpectationsWereMet())
	require.NoError(t, valid.normalize())
	assert.Equal(t, "Office", valid.ObserverName)
	assert.Equal(t, "2001:db8::1", valid.ObservedIP)
	assert.Equal(t, "02:00:00:00:00:ab", valid.MAC)
}

func TestRecordMACConflictDatabaseErrors(t *testing.T) {
	report := MACConflictReport{
		HostID: uuid.New(), RunID: uuid.New(), ObserverID: uuid.New(), ObserverName: "Office",
		ObservedIP: "192.0.2.10", MAC: "02:00:00:00:00:ab", ObservedAt: time.Now(),
	}
	failure := errors.New("private database error")
	for _, step := range []string{"begin", "replay", "comparison", "commit"} {
		t.Run(step, func(t *testing.T) {
			database, mock := newMockDB(t)
			expectMACWriteFailure(mock, step, failure)
			got, err := NewHostRepository(database).RecordMACConflict(t.Context(), report)
			require.ErrorIs(t, err, failure)
			assert.NotContains(t, err.Error(), failure.Error())
			assert.Equal(t, uuid.Nil, got)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func expectMACWriteFailure(mock sqlmock.Sqlmock, step string, failure error) {
	begin := mock.ExpectBegin()
	if step == "begin" {
		begin.WillReturnError(failure)
		return
	}
	mock.ExpectQuery("FOR NO KEY UPDATE").WillReturnRows(
		sqlmock.NewRows([]string{"matches", "retired", "mac", "device"}).
			AddRow(true, false, "02:00:00:00:00:cd", nil))
	replay := mock.ExpectQuery("FROM host_observations")
	if step == "replay" {
		replay.WillReturnError(failure)
		mock.ExpectRollback()
		return
	}
	replay.WillReturnRows(sqlmock.NewRows([]string{"id", "same_report"}))
	save := mock.ExpectQuery("INSERT INTO host_address_candidates")
	if step == "comparison" {
		save.WillReturnError(failure)
		mock.ExpectRollback()
		return
	}
	save.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uuid.New()))
	mock.ExpectExec("INSERT INTO host_address_candidate_observations").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit().WillReturnError(failure)
}
