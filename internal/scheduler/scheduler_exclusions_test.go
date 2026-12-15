package scheduler

import (
	"context"
	"errors"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

const applicableExclusionsQuery = `SELECT DISTINCT e.excluded_cidr::text\s+FROM network_exclusions e`

func TestDropExcludedHosts(t *testing.T) {
	database, mock := newMockDB(t)
	s := &Scheduler{db: database}
	kept, excluded := hostWithIP("10.0.1.5"), hostWithIP("10.0.1.250")

	mock.ExpectQuery(applicableExclusionsQuery).
		WithArgs(pq.Array([]string{"10.0.1.5/32", "10.0.1.250/32"}), false).
		WillReturnRows(sqlmock.NewRows([]string{"excluded_cidr"}).AddRow("10.0.1.248/29"))

	got, err := s.dropExcludedHosts(context.Background(), "nightly", []*db.Host{kept, excluded})
	require.NoError(t, err)
	assert.Equal(t, []*db.Host{kept}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDropExcludedHosts_LookupFails(t *testing.T) {
	database, mock := newMockDB(t)
	s := &Scheduler{db: database}
	lookupErr := errors.New("connection reset")
	mock.ExpectQuery(applicableExclusionsQuery).WillReturnError(lookupErr)

	_, err := s.dropExcludedHosts(context.Background(), "nightly", []*db.Host{hostWithIP("10.0.1.5")})
	require.ErrorIs(t, err, lookupErr)
}

func TestDropExcludedHosts_NoDatabase(t *testing.T) {
	hosts := []*db.Host{hostWithIP("10.0.1.5")}
	got, err := (&Scheduler{}).dropExcludedHosts(context.Background(), "nightly", hosts)
	require.NoError(t, err)
	assert.Equal(t, hosts, got)
}
