package db

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestDecisionConflictErrorIsAConflict(t *testing.T) {
	err := fmt.Errorf("decide: %w", &DecisionConflictError{Current: []string{"a", "b"}})
	assert.True(t, apierrors.IsConflict(err))
	var conflict *DecisionConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, []string{"a", "b"}, conflict.Current)
}

// A failure at any point stores nothing and hides the text of the database.
func TestDecideHidesDatabaseErrors(t *testing.T) {
	broken := errors.New("connection to 192.0.2.99 lost")
	choice, err := identity.CheckDecision(identity.OperatorDecision{
		Action: identity.ActionSelect, Kind: productcatalog.Hardware, Scope: identity.HostScope(),
		Target: identity.Target{Label: "a"},
	}, nil)
	require.NoError(t, err)
	locked := func(mock sqlmock.Sqlmock) {
		mock.ExpectBegin()
		mock.ExpectQuery("FOR NO KEY UPDATE").WillReturnRows(sqlmock.NewRows([]string{"host"}).AddRow("192.0.2.10"))
	}
	for name, expect := range map[string]func(mock sqlmock.Sqlmock){
		"begin": func(mock sqlmock.Sqlmock) { mock.ExpectBegin().WillReturnError(broken) },
		"lock": func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			mock.ExpectQuery("FOR NO KEY UPDATE").WillReturnError(broken)
			mock.ExpectRollback()
		},
		"live": func(mock sqlmock.Sqlmock) {
			locked(mock)
			mock.ExpectQuery("FROM identity_decisions").WillReturnError(broken)
			mock.ExpectRollback()
		},
		"insert": func(mock sqlmock.Sqlmock) {
			locked(mock)
			mock.ExpectQuery("FROM identity_decisions").WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
			mock.ExpectExec("INSERT INTO identity_decisions").WillReturnError(broken)
			mock.ExpectRollback()
		},
	} {
		t.Run(name, func(t *testing.T) {
			database, mock := newMockDB(t)
			expect(mock)
			stored, err := NewDecisionRepository(database).Decide(context.Background(), uuid.New(), choice)
			assert.Nil(t, stored)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "192.0.2.99")
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
