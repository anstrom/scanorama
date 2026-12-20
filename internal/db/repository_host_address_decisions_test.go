package db

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestHostAddressDecisionInvalid(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	for _, decision := range []HostAddressDecision{
		{Action: decisionReplace, EvidenceVersion: "v1"},
		{Action: decisionReplace, EvidenceVersion: "v1", ConfirmedMAC: "02-00-00-00-00-22"},
		{Action: decisionReplace, EvidenceVersion: "v1", ConfirmedMAC: "00:00:00:00:00:00"},
		{Action: decisionMerge, EvidenceVersion: "v1", ConfirmedMAC: "02:00:00:00:00:22"},
		{Action: decisionSeparate, EvidenceVersion: "v1", ConfirmedMAC: "02:00:00:00:00:22"},
		{Action: "unexpected", EvidenceVersion: "v1"},
		{Action: decisionSeparate},
	} {
		err := repo.DecideHostAddressCandidate(t.Context(), uuid.New(), uuid.New(), decision, DecisionActor{})
		require.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostAddressDecisionDatabaseErrors(t *testing.T) {
	host, candidate := uuid.New(), uuid.New()
	decision := HostAddressDecision{Action: decisionSeparate, EvidenceVersion: "v1"}
	failure := errors.New("private query detail")
	for _, step := range []string{"begin", "replay", "comparison"} {
		t.Run(step, func(t *testing.T) {
			database, mock := newMockDB(t)
			begin := mock.ExpectBegin()
			if step == "begin" {
				begin.WillReturnError(failure)
			} else {
				mock.ExpectQuery("FOR NO KEY UPDATE").WithArgs(host).
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(host))
				query := mock.ExpectQuery("FROM host_address_decisions").WithArgs(host, candidate)
				if step == "comparison" {
					query.WillReturnRows(sqlmock.NewRows([]string{"action", "basis_version"}))
					query = mock.ExpectQuery("WITH reports AS").WithArgs(host, 1, 0, candidate)
				}
				query.WillReturnError(failure)
				mock.ExpectRollback()
			}
			err := NewHostRepository(database).DecideHostAddressCandidate(t.Context(),
				host, candidate, decision, DecisionActor{Kind: "config_key"})
			require.ErrorIs(t, err, failure)
			assert.NotContains(t, err.Error(), failure.Error())
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
