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

	"github.com/anstrom/scanorama/internal/devicetype"
)

// sqlmock fails on any query that is not expected, so these pin the number of
// queries whatever the number of hosts.
func TestDeviceTypeSignals_QueriesDoNotGrowWithHosts(t *testing.T) {
	for _, count := range []int{1, 50} {
		db, mock := newMockDB(t)
		ids := make([]uuid.UUID, count)
		hosts := sqlmock.NewRows(deviceTypeHostCols)
		banners := sqlmock.NewRows(deviceTypeBannerCols)
		for i := range ids {
			ids[i] = uuid.New()
			hosts.AddRow(ids[i], "", "", "", 0, "", "", "", "printer", "manual", "", "", "", "", "", "")
			banners.AddRow(ids[i], "ssh OpenSSH", ids[i].String())
		}
		at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		since := at.Add(-30 * 24 * time.Hour)
		mock.ExpectBegin()
		mock.ExpectQuery(`FROM hosts h`).WithArgs(pq.Array(ids)).WillReturnRows(hosts)
		mock.ExpectQuery(`FROM port_scans`).WithArgs(pq.Array(ids), since, at).
			WillReturnRows(sqlmock.NewRows(deviceTypePortCols))
		mock.ExpectQuery(`FROM port_banners`).WithArgs(pq.Array(ids), since, at, maxBannerChars, maxTitleChars).
			WillReturnRows(banners)
		mock.ExpectQuery(`FROM identity_observations`).WithArgs(pq.Array(ids), since, at).
			WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
		mock.ExpectRollback()

		got, err := NewHostRepository(db).DeviceTypeSignals(t.Context(), ids, at)
		require.NoError(t, err)
		require.Len(t, got, count)
		for _, id := range ids {
			assert.Equal(t, []string{id.String()}, got[id].HTTPTitles, "each host has its own evidence")
			assert.Equal(t, "manual", got[id].Source)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

var (
	currentCertCols   = []string{"host_id", "port", "cn", "issuer", "sans", "dns_names", "is_vip"}
	currentHeaderCols = []string{"host_id", "headers"}
)

// expectSignals expects the four queries of the classifier inputs of ids.
func expectSignalsOf(mock sqlmock.Sqlmock, ids []uuid.UUID) {
	hosts := sqlmock.NewRows(deviceTypeHostCols)
	for _, id := range ids {
		hosts.AddRow(id, "", "", "", 0, "", "", "", "printer", "manual", "", "", "", "", "", "")
	}
	mock.ExpectQuery(`FROM hosts h`).WillReturnRows(hosts)
	mock.ExpectQuery(`FROM port_scans`).WillReturnRows(sqlmock.NewRows(deviceTypePortCols))
	mock.ExpectQuery(`FROM port_banners`).WillReturnRows(sqlmock.NewRows(deviceTypeBannerCols))
	mock.ExpectQuery(`FROM identity_observations`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
}

func TestHostEvidence_OneReadForAllHosts(t *testing.T) {
	for _, count := range []int{1, 50} {
		db, mock := newMockDB(t)
		ids := make([]uuid.UUID, count)
		certs, headers := sqlmock.NewRows(currentCertCols), sqlmock.NewRows(currentHeaderCols)
		for i := range ids {
			ids[i] = uuid.New()
			certs.AddRow(ids[i], 443, ids[i].String(), "CA", "{a.example}", "{}", false)
			headers.AddRow(ids[i], []byte(`{"Server":"x"}`))
		}
		// A host that was deleted has no signals, and so no evidence.
		gone := uuid.New()
		certs.AddRow(gone, 443, "gone.example", "CA", "{}", "{}", false)
		headers.AddRow(gone, []byte(`{"Server":"x"}`))
		at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		since := at.Add(-30 * 24 * time.Hour)
		mock.ExpectBegin()
		expectSignalsOf(mock, ids)
		mock.ExpectQuery(`FROM certificates`).WithArgs(pq.Array(ids), since, at).WillReturnRows(certs)
		mock.ExpectQuery(`http_response_headers`).WithArgs(pq.Array(ids), since, at).WillReturnRows(headers)
		mock.ExpectRollback()

		got, err := NewHostRepository(db).HostEvidence(t.Context(), ids, at)
		require.NoError(t, err)
		require.Len(t, got, count)
		for _, id := range ids {
			require.Len(t, got[id].Certificates, 1)
			assert.Equal(t, id.String(), got[id].Certificates[0].SubjectCN)
			assert.Len(t, got[id].HTTPHeaders, 1)
			assert.Equal(t, devicetype.Printer, got[id].Type)
			assert.Equal(t, "manual", got[id].Source)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestCurrentEvidence_NoHostsNoQueries(t *testing.T) {
	db, mock := newMockDB(t)
	evidence, err := NewHostRepository(db).HostEvidence(t.Context(), nil, time.Now())
	require.NoError(t, err)
	assert.Empty(t, evidence)
	signals, err := NewHostRepository(db).DeviceTypeSignals(t.Context(), nil, time.Now())
	require.NoError(t, err)
	assert.Empty(t, signals)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostEvidence_Errors(t *testing.T) {
	ids := []uuid.UUID{uuid.New()}
	for name, expect := range map[string]func(sqlmock.Sqlmock){
		"begin": func(m sqlmock.Sqlmock) { m.ExpectBegin().WillReturnError(sql.ErrConnDone) },
		"signals": func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectQuery(`FROM hosts h`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
		"certificates": func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			expectSignalsOf(m, ids)
			m.ExpectQuery(`FROM certificates`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
		"headers": func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			expectSignalsOf(m, ids)
			m.ExpectQuery(`FROM certificates`).WillReturnRows(sqlmock.NewRows(currentCertCols))
			m.ExpectQuery(`http_response_headers`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock := newMockDB(t)
			expect(mock)
			evidence, err := NewHostRepository(db).HostEvidence(t.Context(), ids, time.Now())
			require.Error(t, err)
			assert.Nil(t, evidence, "a partial read is not evidence")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
