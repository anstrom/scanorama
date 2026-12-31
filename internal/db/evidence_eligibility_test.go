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
			hosts.AddRow(ids[i], "", "", "", 0, "", "", "", "printer", "manual", nil, nil, "", "", "", "", "", "", 7,
				"192.0.2.1", nil, nil, nil, "", "", nil, "", "", false, nil, "", "", false, false, "", "", false)
			banners.AddRow(ids[i], SourceBannerGrab, "192.0.2.1", "tcp", 80, time.Now(), "http", false, "", "",
				ids[i].String(), nil, "", "", "")
		}
		at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		since := at.Add(-30 * 24 * time.Hour)
		mock.ExpectBegin()
		mock.ExpectQuery(`FROM host_snmp_data sd`).WithArgs(pq.Array(ids), since, at).
			WillReturnRows(hosts)
		mock.ExpectQuery(`FROM current_ports`).WithArgs(pq.Array(ids), since, at).
			WillReturnRows(sqlmock.NewRows(deviceTypePortCols))
		mock.ExpectQuery(`FROM port_banners`).
			WithArgs(pq.Array(ids), since, at, maxBannerChars, maxTitleChars, portBannerVersionLimit).
			WillReturnRows(banners)
		mock.ExpectQuery(`FROM identity_observations`).WithArgs(pq.Array(ids), since, at).
			WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
		mock.ExpectQuery(`JOIN reverse_name_observations`).WithArgs(pq.Array(ids), since, at).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "at"}))
		mock.ExpectQuery(`FROM certificates`).WithArgs(pq.Array(ids), since, at).
			WillReturnRows(sqlmock.NewRows(currentCertCols))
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

var currentCertCols = []string{
	"host_id", "address", "port", "observed_at", "cn", "issuer", "sans", "dns_names", "is_vip",
	"fingerprint", "not_after", "ip_sans",
}

// expectSignalsOf expects the classifier queries up to reverse DNS.
func expectSignalsOf(mock sqlmock.Sqlmock, ids []uuid.UUID) {
	hosts := sqlmock.NewRows(deviceTypeHostCols)
	for _, id := range ids {
		hosts.AddRow(id, "", "", "", 0, "", "", "", "printer", "manual", nil, nil, "", "", "", "", "", "", 7,
			"192.0.2.1", nil, nil, nil, "", "", nil, "", "", false, nil, "", "", false, false, "", "", false)
	}
	mock.ExpectQuery(`FROM host_snmp_data sd`).WillReturnRows(hosts)
	mock.ExpectQuery(`FROM current_ports`).WillReturnRows(sqlmock.NewRows(deviceTypePortCols))
	mock.ExpectQuery(`FROM port_banners`).WillReturnRows(sqlmock.NewRows(deviceTypeBannerCols))
	mock.ExpectQuery(`FROM identity_observations`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
}

func TestHostEvidence_OneReadForAllHosts(t *testing.T) {
	for _, count := range []int{1, 50} {
		db, mock := newMockDB(t)
		ids := make([]uuid.UUID, count)
		certs := sqlmock.NewRows(currentCertCols)
		for i := range ids {
			ids[i] = uuid.New()
			certs.AddRow(ids[i], "192.0.2.1", 443, time.Now(), ids[i].String(), "CA", "{a.example}", "{}", false,
				"sample", nil, "{192.0.2.1}")
		}
		// A host that was deleted has no signals, and so no evidence.
		gone := uuid.New()
		certs.AddRow(gone, "192.0.2.2", 443, time.Now(), "gone.example", "CA", "{}", "{}", false,
			"", nil, nil)
		at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		since := at.Add(-30 * 24 * time.Hour)
		mock.ExpectBegin()
		expectSignalsOf(mock, ids)
		mock.ExpectQuery(`JOIN reverse_name_observations`).WithArgs(pq.Array(ids), since, at).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "at"}))
		mock.ExpectQuery(`FROM certificates`).WithArgs(pq.Array(ids), since, at).WillReturnRows(certs)
		mock.ExpectRollback()

		got, err := NewHostRepository(db).HostEvidence(t.Context(), ids, at)
		require.NoError(t, err)
		require.Len(t, got, count)
		for _, id := range ids {
			require.Len(t, got[id].Certificates, 1)
			assert.Equal(t, id.String(), got[id].Certificates[0].SubjectCN)
			assert.Equal(t, "sample", got[id].Certificates[0].Fingerprint)
			assert.Equal(t, []string{"192.0.2.1"}, got[id].Certificates[0].IPSANs)
			assert.Equal(t, []string{"CA"}, got[id].CertIssuers)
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
			m.ExpectQuery(`FROM host_snmp_data sd`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
		"reverse DNS": func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			expectSignalsOf(m, ids)
			m.ExpectQuery(`JOIN reverse_name_observations`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
		"certificates": func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			expectSignalsOf(m, ids)
			m.ExpectQuery(`JOIN reverse_name_observations`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			m.ExpectQuery(`FROM certificates`).WillReturnError(sql.ErrConnDone)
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

// The classifier takes one banner and one title of a port with two reads. They may
// be from different reads, since its rules score each on its own.
func TestHostSignals_BannerAndTitleOfTwoReads(t *testing.T) {
	now := time.Now()
	read := func(source, transport string, port int, age time.Duration, banner, title string) PortRead {
		return PortRead{
			EvidenceEndpoint: EvidenceEndpoint{
				Source: source, Transport: transport, Port: port, ObservedAt: now.Add(-age),
			},
			Banner: banner, HTTPTitle: title,
		}
	}
	named := read(SourceBannerGrab, "tcp", 22, 0, "SSH-2.0-x", "")
	named.Service, named.Version = "ssh", "x"
	sig := &HostSignals{Reads: []PortRead{
		named,
		read(SourceBannerGrab, "tcp", 80, time.Hour, "grab", "older"),
		read(SourceNmapScript, "tcp", 80, time.Minute, "script", "newer"),
		read(SourceNmapScript, "udp", 80, 0, "udp", ""),
		read(SourceBannerGrab, "tcp", 443, time.Minute, "", "newer"),
		read(SourceNmapScript, "tcp", 443, time.Hour, "script only", "old"),
	}}
	sig.addReads()
	assert.Equal(t, []string{"ssh x SSH-2.0-x", "grab", "udp", "script only"}, sig.Banners)
	assert.Equal(t, []string{"newer"}, sig.HTTPTitles, "the latest of each port, once")
}
