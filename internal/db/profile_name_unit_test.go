package db

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func TestCreateProfile_Name(t *testing.T) {
	rejected := []string{
		".", "..", "a/b", `a\b`, "a?b", "a#b", "100% TCP", "a%2Fb",
		"a\x00b", "a\tb", "a\nb", "a\x7fb", "a\u0085b",
	}
	for _, name := range rejected {
		t.Run("rejects "+name, func(t *testing.T) {
			database, mock := newMockDB(t)
			_, err := NewProfileRepository(database).CreateProfile(context.Background(),
				CreateProfileInput{Name: name, ScanType: "connect"})
			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	accepted := map[string]string{
		"Web v1.2":      "web-v1.2",
		"...":           "...",
		".hidden":       ".hidden",
		"Lab (copy)":    "lab-(copy)",
		"A & B: C+D=E@": "a-&-b:-c+d=e@",
		"Skann Ærø 界":   "skann-ærø-界",
	}
	for name, id := range accepted {
		t.Run("accepts "+name, func(t *testing.T) {
			database, mock := newMockDB(t)
			mock.ExpectExec(`INSERT INTO scan_profiles`).WillReturnResult(sqlmock.NewResult(1, 1))

			profile, err := NewProfileRepository(database).CreateProfile(context.Background(),
				CreateProfileInput{Name: name, ScanType: "connect"})
			require.NoError(t, err)
			assert.Equal(t, id, profile.ID)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
