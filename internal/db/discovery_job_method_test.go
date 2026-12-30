package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiscoveryJobMethod(t *testing.T) {
	for in, want := range map[string]string{
		"":                  DiscoveryMethodTCP,
		"tcp_connect":       DiscoveryMethodTCP,
		DiscoveryMethodPing: DiscoveryMethodPing,
	} {
		got, err := DiscoveryJobMethod(in)
		require.NoError(t, err)
		assert.Equal(t, want, got, "%q", in)
	}
}

// An unknown method is refused before a job is written.
func TestUnknownDiscoveryMethodIsNotStored(t *testing.T) {
	const unknown = "carrier-pigeon"
	const message = `invalid discovery method "carrier-pigeon"`
	db, mock := newMockDB(t)
	repo := NewDiscoveryRepository(db)

	_, err := repo.CreateDiscoveryJob(t.Context(), CreateDiscoveryJobInput{
		Networks: []string{"192.0.2.0/24"}, Method: unknown,
	})
	require.ErrorContains(t, err, message)
	require.ErrorContains(t, repo.SaveDiscoveryJob(t.Context(), &DiscoveryJob{Method: unknown}), message)

	method := unknown
	id := uuid.New()
	mock.ExpectQuery("SELECT EXISTS").WithArgs(id).WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(true))
	_, err = repo.UpdateDiscoveryJob(t.Context(), id, UpdateDiscoveryJobInput{Method: &method})
	require.ErrorContains(t, err, message)
	require.NoError(t, mock.ExpectationsWereMet())
}
