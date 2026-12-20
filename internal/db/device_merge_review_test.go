package db

import (
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestDeviceMergeReviewValidation(t *testing.T) {
	src, dst := uuid.New(), uuid.New()
	req := DeviceMergeRequest{EvidenceVersion: strings.Repeat("a", 64), Reason: strings.Repeat("ø", 500)}
	require.NoError(t, req.Validate(src, dst))
	require.Error(t, req.Validate(src, src))
	require.Error(t, req.Validate(uuid.Nil, dst))
	req.Reason += "x"
	require.Error(t, req.Validate(src, dst))
	req.Reason = "duplicate"
	for _, invalid := range []string{"", strings.Repeat("a", 63), strings.Repeat("A", 64), strings.Repeat("g", 64)} {
		req.EvidenceVersion = invalid
		require.Error(t, req.Validate(src, dst))
	}
}

func TestDeviceMergeReviewReadFailures(t *testing.T) {
	database, mock := newMockDB(t)
	repo := NewDeviceRepository(database)
	src, dst := uuid.New(), uuid.New()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT d.id, d.name").WithArgs(src).WillReturnRows(sqlmock.NewRows(deviceCols))
	mock.ExpectRollback()
	preview, err := repo.PreviewDeviceMerge(t.Context(), src, dst)
	require.Nil(t, preview)
	require.True(t, apierrors.IsNotFound(err))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id FROM devices .* ORDER BY id FOR UPDATE").WillReturnError(sqlmock.ErrCancelled)
	mock.ExpectRollback()
	req := DeviceMergeRequest{EvidenceVersion: strings.Repeat("b", 64), Reason: "duplicate"}
	err = repo.MergeDevices(t.Context(), src, dst, req, DecisionActor{Kind: "config_key"})
	require.ErrorContains(t, err, "lock merged devices")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMergeWarningReadErrors(t *testing.T) {
	database, mock := newMockDB(t)
	p := DeviceMergePreview{Source: DeviceMergeDevice{ID: uuid.New()}}
	for _, stage := range []string{"shared", "pending"} {
		mock.ExpectBegin()
		tx, err := database.Beginx()
		require.NoError(t, err)
		shared := mock.ExpectQuery("SELECT DISTINCT observed_mac").WithArgs(p.Source.ID)
		if stage == "shared" {
			shared.WillReturnError(sqlmock.ErrCancelled)
		} else {
			shared.WillReturnRows(sqlmock.NewRows([]string{"mac"}))
			mock.ExpectQuery("SELECT c.id::text").WithArgs(p.Source.ID).WillReturnError(sqlmock.ErrCancelled)
		}
		require.ErrorContains(t, p.loadWarnings(t.Context(), tx), stage)
		mock.ExpectRollback()
		require.NoError(t, tx.Rollback())
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMergeVersionBindsComparisonIDs(t *testing.T) {
	p := DeviceMergePreview{PendingMACComparisons: 1, pendingIDs: []string{uuid.NewString()}}
	before, err := p.version()
	require.NoError(t, err)
	p.pendingIDs[0] = uuid.NewString()
	after, err := p.version()
	require.NoError(t, err)
	require.NotEqual(t, before, after)
}
