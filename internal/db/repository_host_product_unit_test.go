package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

var productConfirmationColumns = []string{
	"product_confirmation_status", "product_confirmation_id",
	"product_confirmation_reason", "product_confirmed_at",
}

func TestGetHostProductConfirmation(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		row  []any
		want *HostProductConfirmation
	}{
		{"confirmed", []any{"confirmed", "wiim-pro", "the box says so", at},
			&HostProductConfirmation{Status: ProductConfirmed, ProductID: "wiim-pro",
				Reason: "the box says so", ConfirmedAt: at}},
		{"none without reason", []any{"none", nil, nil, at},
			&HostProductConfirmation{Status: ProductNone, ConfirmedAt: at}},
		{"unset", []any{nil, nil, nil, nil}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, mock := newMockDB(t)
			id := uuid.New()
			row := sqlmock.NewRows(productConfirmationColumns).
				AddRow(tc.row[0], tc.row[1], tc.row[2], tc.row[3])
			mock.ExpectQuery(`SELECT product_confirmation_status`).WithArgs(id).WillReturnRows(row)

			got, err := NewHostRepository(database).GetHostProductConfirmation(context.Background(), id)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestGetHostProductConfirmation_Errors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cause    error
		notFound bool
	}{
		{"missing host", sql.ErrNoRows, true},
		{"query failure", stderrors.New("connection lost"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, mock := newMockDB(t)
			mock.ExpectQuery(`SELECT product_confirmation_status`).WillReturnError(tc.cause)

			got, err := NewHostRepository(database).GetHostProductConfirmation(context.Background(), uuid.New())
			require.Error(t, err)
			assert.Nil(t, got)
			assert.Equal(t, tc.notFound, errors.IsNotFound(err))
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSetHostProductConfirmation(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`UPDATE hosts\s+SET product_confirmation_status = \$2,.*`+
		`product_confirmed_at = NOW\(\)\s+WHERE id = \$1\s+RETURNING product_confirmed_at`).
		WithArgs(id, "confirmed", "wiim-pro", "label on the back").
		WillReturnRows(sqlmock.NewRows([]string{"product_confirmed_at"}).AddRow(at))

	got, err := NewHostRepository(database).SetHostProductConfirmation(context.Background(), id,
		HostProductConfirmation{Status: ProductConfirmed, ProductID: "wiim-pro", Reason: "label on the back"})
	require.NoError(t, err)
	assert.Equal(t, &HostProductConfirmation{Status: ProductConfirmed, ProductID: "wiim-pro",
		Reason: "label on the back", ConfirmedAt: at}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSetHostProductConfirmation_Errors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cause    error
		notFound bool
	}{
		{"missing host", sql.ErrNoRows, true},
		{"query failure", stderrors.New("connection lost"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, mock := newMockDB(t)
			mock.ExpectQuery(`UPDATE hosts`).WillReturnError(tc.cause)

			_, err := NewHostRepository(database).SetHostProductConfirmation(context.Background(), uuid.New(),
				HostProductConfirmation{Status: ProductUnknown})
			require.Error(t, err)
			assert.Equal(t, tc.notFound, errors.IsNotFound(err))
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestClearHostProductConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rows     int64
		notFound bool
	}{
		{"cleared", 1, false},
		{"missing host", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, mock := newMockDB(t)
			id := uuid.New()
			mock.ExpectExec(`SET product_confirmation_status = NULL`).WithArgs(id).
				WillReturnResult(sqlmock.NewResult(0, tc.rows))

			err := NewHostRepository(database).ClearHostProductConfirmation(context.Background(), id)
			assert.Equal(t, tc.notFound, errors.IsNotFound(err))
			if !tc.notFound {
				assert.NoError(t, err)
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestClearHostProductConfirmation_QueryFailure(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectExec(`UPDATE hosts`).WillReturnError(stderrors.New("connection lost"))

	err := NewHostRepository(database).ClearHostProductConfirmation(context.Background(), uuid.New())
	require.Error(t, err)
	assert.False(t, errors.IsNotFound(err))
	assert.NoError(t, mock.ExpectationsWereMet())
}
