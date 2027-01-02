package auth

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateKeyNotes(t *testing.T) {
	for _, notes := range []string{"", "first line\nsecond line\r\n\ttabbed", "blåbær 🔑"} {
		assert.NoError(t, ValidateKeyNotes(notes), "%q", notes)
	}
	assert.EqualError(t, ValidateKeyNotes("secret \xff"), "key notes are not valid UTF-8")
	assert.EqualError(t, ValidateKeyNotes("secret \x00"), "key notes contain a NUL byte")
}

func TestAPIKeyRepositoryRefusesUnstorableNotes(t *testing.T) {
	for label, notes := range map[string]string{"invalid UTF-8": "secret \xff", "NUL": "secret \x00"} {
		t.Run(label, func(t *testing.T) {
			// No statement is expected, so any query fails the test.
			repo, mock, cleanup := newMockRepo(t)
			defer cleanup()

			generatedKey, err := GenerateAPIKey("Unstorable notes", RoleAdmin)
			require.NoError(t, err)
			generatedKey.KeyInfo.Notes = notes

			_, createErr := repo.CreateAPIKey(generatedKey)
			_, updateErr := repo.UpdateAPIKey("12345678-1234-1234-1234-123456789abc",
				map[string]interface{}{"notes": notes})

			for _, err := range []error{createErr, updateErr} {
				require.ErrorContains(t, err, "invalid key notes")
				assert.NotContains(t, err.Error(), "secret")
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAPIKeyRepositoryStoresMultilineNotes(t *testing.T) {
	repo, mock, cleanup := newMockRepo(t)
	defer cleanup()

	const id, notes = "12345678-1234-1234-1234-123456789abc", "first line\nsecond line"
	mock.ExpectExec("UPDATE").
		WithArgs(nil, notes, nil, false, nil, sqlmock.AnyArg(), id, true).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows(apiKeyColumns).
		AddRow(id, "Name", "sk_aaaaaaaa...", time.Now(), time.Now(), nil, nil, true, 0,
			nil, nil, notes, nil, RoleAdmin))

	key, err := repo.UpdateAPIKey(id, map[string]interface{}{"notes": notes})

	require.NoError(t, err)
	assert.Equal(t, notes, key.Notes)
	assert.NoError(t, mock.ExpectationsWereMet())
}
