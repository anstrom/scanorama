package db

import (
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListHostIDsAfter(t *testing.T) {
	db, mock := newMockDB(t)
	last, next := uuid.New(), uuid.New()
	mock.ExpectQuery(`SELECT id FROM hosts WHERE id > \$1 ORDER BY id LIMIT \$2`).WithArgs(last, 2).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(next))
	ids, err := NewHostRepository(db).ListHostIDsAfter(t.Context(), last, 2)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{next}, ids)

	mock.ExpectQuery(`FROM hosts`).WillReturnError(sql.ErrConnDone)
	_, err = NewHostRepository(db).ListHostIDsAfter(t.Context(), last, 2)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// The names are read between the start and the end of the evidence read.
func TestNamedEvidence(t *testing.T) {
	id := uuid.New()
	ids := []uuid.UUID{id}
	evidence := func(m sqlmock.Sqlmock) {
		m.ExpectBegin()
		expectSignalsOf(m, ids)
		m.ExpectQuery(`JOIN reverse_name_observations`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		m.ExpectQuery(`FROM certificates`).WillReturnRows(sqlmock.NewRows(currentCertCols))
	}
	names := func(m sqlmock.Sqlmock) {
		m.ExpectQuery(`SELECT h.id, h.ip_address, h.hostname`).WithArgs(pq.Array(ids)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "ip_address", "hostname", "hostname_source", "custom_name",
				"mdns_name", "vendor", "device_type", "last_seen", "is_vip"}).
				AddRow(id, "192.0.2.1", nil, nil, "Kitchen", nil, nil, nil, time.Now(), false))
		m.ExpectQuery(`FROM dns_zone_records|r.fqdn`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		m.ExpectQuery(`FROM host_snmp_data`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		m.ExpectQuery(`FROM certificates`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		m.ExpectQuery(`FROM host_dns_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		m.ExpectQuery("SELECT host_id,host").WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	}
	db, mock := newMockDB(t)
	evidence(mock)
	names(mock)
	mock.ExpectQuery(`FROM host_ip_history`).WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"host_id", "alias"}).AddRow(id, "192.0.2.9").AddRow(id, "Shelf"))
	mock.ExpectRollback()
	hosts, err := NewHostRepository(db).NamedEvidence(t.Context(), ids, time.Now())
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	assert.Equal(t, "manual", hosts[id].Source)
	assert.Equal(t, "Kitchen", *hosts[id].Host.CustomName)
	assert.Equal(t, []string{"192.0.2.9", "Shelf"}, hosts[id].Aliases)

	hosts, err = NewHostRepository(db).NamedEvidence(t.Context(), nil, time.Now())
	require.NoError(t, err)
	assert.Empty(t, hosts)
	require.NoError(t, mock.ExpectationsWereMet())

	for name, expect := range map[string]func(sqlmock.Sqlmock){
		"begin": func(m sqlmock.Sqlmock) { m.ExpectBegin().WillReturnError(sql.ErrConnDone) },
		"evidence": func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectQuery(`FROM hosts`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
		"names": func(m sqlmock.Sqlmock) {
			evidence(m)
			m.ExpectQuery(`FROM hosts h`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
		"aliases": func(m sqlmock.Sqlmock) {
			evidence(m)
			names(m)
			m.ExpectQuery(`FROM host_ip_history`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock := newMockDB(t)
			expect(mock)
			hosts, err := NewHostRepository(db).NamedEvidence(t.Context(), ids, time.Now())
			require.Error(t, err)
			assert.Nil(t, hosts, "evidence without its names could reach a draft")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
