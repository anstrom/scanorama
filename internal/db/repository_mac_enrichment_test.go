package db

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestMACEnrichmentValidation(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewHostRepository(database)
	ctx := t.Context()
	host, network := uuid.New(), uuid.New()
	_, err := repo.GetMACEnrichmentTarget(ctx, uuid.Nil, host, false)
	require.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
	_, err = repo.GetMACEnrichmentTarget(ctx, network, uuid.Nil, false)
	require.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
	target := MACEnrichmentTarget{hostID: host, ipAddress: "192.0.2.1", networkID: network}
	report := MACEnrichmentReport{HostID: host, ObservedIP: target.Address(), RunID: uuid.New(),
		ObserverID: uuid.New(), ObserverName: "Office", ObservedAt: time.Now()}
	_, err = repo.RecordMACEnrichment(ctx, target, report)
	require.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
	report.MAC = "02:00:00:00:00:02"
	_, err = repo.RecordMACEnrichment(ctx, MACEnrichmentTarget{}, report)
	require.True(t, apierrors.IsConflict(err))

	failure := errors.New("private database detail")
	mock.ExpectQuery("FROM hosts h JOIN networks").WithArgs(network, host, true).WillReturnError(failure)
	_, err = repo.GetMACEnrichmentTarget(ctx, network, host, true)
	require.ErrorIs(t, err, failure)
	assert.NotContains(t, err.Error(), failure.Error())
	mock.ExpectBegin().WillReturnError(failure)
	_, err = repo.RecordMACEnrichment(ctx, target, report)
	require.ErrorIs(t, err, failure)
	assert.NotContains(t, err.Error(), failure.Error())
	require.NoError(t, mock.ExpectationsWereMet())
}
