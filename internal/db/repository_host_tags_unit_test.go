// Package db — unit tests for HostRepository tag methods using sqlmock.
// These run without a live database and complement the integration tests in
// tags_groups_repository_test.go.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// ── GetAllTags ─────────────────────────────────────────────────────────────

func TestHostRepository_GetAllTags_Empty(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery("SELECT DISTINCT").
		WillReturnRows(sqlmock.NewRows([]string{"tag"}))

	tags, err := NewHostRepository(db).GetAllTags(context.Background())

	require.NoError(t, err)
	assert.Empty(t, tags)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_GetAllTags_ReturnsSortedList(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery("SELECT DISTINCT").
		WillReturnRows(sqlmock.NewRows([]string{"tag"}).
			AddRow("db").
			AddRow("prod").
			AddRow("web"))

	tags, err := NewHostRepository(db).GetAllTags(context.Background())

	require.NoError(t, err)
	require.Len(t, tags, 3)
	assert.Equal(t, "db", tags[0])
	assert.Equal(t, "prod", tags[1])
	assert.Equal(t, "web", tags[2])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_GetAllTags_DBError(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery("SELECT DISTINCT").
		WillReturnError(fmt.Errorf("connection reset"))

	tags, err := NewHostRepository(db).GetAllTags(context.Background())

	require.Error(t, err)
	assert.Nil(t, tags)
	require.NoError(t, mock.ExpectationsWereMet())
}

// expectHostTagCheck expects a tag write to lock the hosts and read the tags
// they have.
func expectHostTagCheck(mock sqlmock.Sqlmock, stored ...string) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id, tags FROM hosts .* ORDER BY id FOR NO KEY UPDATE").
		WillReturnRows(sqlmock.NewRows([]string{"id", "tags"}).AddRow(uuid.New(), pq.StringArray(stored)))
}

// A write over a limit is rolled back before any UPDATE.
func TestHostRepository_AddHostTags_OverLimit(t *testing.T) {
	db, mock := newMockDB(t)
	expectHostTagCheck(mock, numberedTags(MaxHostTagCount)...)
	mock.ExpectRollback()

	err := NewHostRepository(db).AddHostTags(context.Background(), uuid.New(), []string{"new-tag"})

	require.ErrorContains(t, err, "too many tags: the host would have 101, maximum is 100")
	assert.True(t, errors.IsCode(err, errors.CodeValidation))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_AddHostTags_LockError(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id, tags FROM hosts").WillReturnError(fmt.Errorf("connection lost"))
	mock.ExpectRollback()

	err := NewHostRepository(db).AddHostTags(context.Background(), uuid.New(), []string{"new-tag"})

	require.Error(t, err)
	assert.False(t, errors.IsCode(err, errors.CodeValidation))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_CreateHost_TagLimits(t *testing.T) {
	for name, tags := range map[string][]string{
		"count":  numberedTags(MaxHostTagCount + 1),
		"length": {strings.Repeat("é", MaxHostTagLength+1)},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock := newMockDB(t)

			_, err := NewHostRepository(db).CreateHost(context.Background(),
				CreateHostInput{IPAddress: "192.0.2.1", Tags: tags})

			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// ── UpdateHostTags ─────────────────────────────────────────────────────────

func TestHostRepository_UpdateHostTags_Success(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()

	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts SET tags").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := NewHostRepository(db).UpdateHostTags(context.Background(), id, []string{"prod", "web"})

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_UpdateHostTags_ClearsAllTags(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()

	// Replacing with empty slice should still execute — it clears all tags.
	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts SET tags").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := NewHostRepository(db).UpdateHostTags(context.Background(), id, []string{})

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_UpdateHostTags_NotFound(t *testing.T) {
	db, mock := newMockDB(t)

	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts SET tags").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	err := NewHostRepository(db).UpdateHostTags(context.Background(), uuid.New(), []string{"prod"})

	require.Error(t, err)
	assert.True(t, errors.IsNotFound(err), "expected not-found error, got: %v", err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_UpdateHostTags_DBError(t *testing.T) {
	db, mock := newMockDB(t)

	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts SET tags").
		WillReturnError(fmt.Errorf("connection lost"))
	mock.ExpectRollback()

	err := NewHostRepository(db).UpdateHostTags(context.Background(), uuid.New(), []string{"prod"})

	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── AddHostTags ────────────────────────────────────────────────────────────

func TestHostRepository_AddHostTags_Success(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()

	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := NewHostRepository(db).AddHostTags(context.Background(), id, []string{"new-tag"})

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_AddHostTags_NotFound(t *testing.T) {
	db, mock := newMockDB(t)

	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	err := NewHostRepository(db).AddHostTags(context.Background(), uuid.New(), []string{"tag"})

	require.Error(t, err)
	assert.True(t, errors.IsNotFound(err), "expected not-found error, got: %v", err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_AddHostTags_DBError(t *testing.T) {
	db, mock := newMockDB(t)

	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts").
		WillReturnError(fmt.Errorf("timeout"))
	mock.ExpectRollback()

	err := NewHostRepository(db).AddHostTags(context.Background(), uuid.New(), []string{"tag"})

	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── RemoveHostTags ─────────────────────────────────────────────────────────

func TestHostRepository_RemoveHostTags_Success(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()

	mock.ExpectExec("UPDATE hosts").
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := NewHostRepository(db).RemoveHostTags(context.Background(), id, []string{"old-tag"})

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_RemoveHostTags_NotFound(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectExec("UPDATE hosts").
		WillReturnResult(sqlmock.NewResult(0, 0))

	err := NewHostRepository(db).RemoveHostTags(context.Background(), uuid.New(), []string{"tag"})

	require.Error(t, err)
	assert.True(t, errors.IsNotFound(err), "expected not-found error, got: %v", err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_RemoveHostTags_DBError(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectExec("UPDATE hosts").
		WillReturnError(fmt.Errorf("connection reset"))

	err := NewHostRepository(db).RemoveHostTags(context.Background(), uuid.New(), []string{"tag"})

	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── BulkUpdateTags ─────────────────────────────────────────────────────────

func TestHostRepository_BulkUpdateTags_EmptyIDs_NoOp(t *testing.T) {
	db, mock := newMockDB(t)

	// No DB calls expected when ids slice is empty.
	n, err := NewHostRepository(db).BulkUpdateTags(context.Background(), nil, []string{"tag"}, "add")

	require.NoError(t, err)
	assert.Zero(t, n)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_BulkUpdateTags_InvalidAction(t *testing.T) {
	db, mock := newMockDB(t)

	n, err := NewHostRepository(db).BulkUpdateTags(
		context.Background(),
		[]uuid.UUID{uuid.New()},
		[]string{"tag"},
		"nuke",
	)

	require.Error(t, err)
	assert.Zero(t, n)
	assert.Contains(t, err.Error(), "unknown bulk tag action")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_BulkUpdateTags_AddAction(t *testing.T) {
	db, mock := newMockDB(t)

	// One of the two IDs matches no host.
	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	n, err := NewHostRepository(db).BulkUpdateTags(
		context.Background(),
		[]uuid.UUID{uuid.New(), uuid.New()},
		[]string{"new-tag"},
		"add",
	)

	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_BulkUpdateTags_RemoveAction(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectExec("UPDATE hosts").
		WillReturnResult(sqlmock.NewResult(3, 3))

	n, err := NewHostRepository(db).BulkUpdateTags(
		context.Background(),
		[]uuid.UUID{uuid.New(), uuid.New(), uuid.New()},
		[]string{"old-tag"},
		"remove",
	)

	require.NoError(t, err)
	assert.Equal(t, int64(3), n)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_BulkUpdateTags_SetAction(t *testing.T) {
	db, mock := newMockDB(t)

	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts").
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	n, err := NewHostRepository(db).BulkUpdateTags(
		context.Background(),
		[]uuid.UUID{uuid.New()},
		[]string{"only-this"},
		"set",
	)

	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_BulkUpdateTags_DBError(t *testing.T) {
	db, mock := newMockDB(t)

	expectHostTagCheck(mock)
	mock.ExpectExec("UPDATE hosts").
		WillReturnError(fmt.Errorf("timeout"))
	mock.ExpectRollback()

	n, err := NewHostRepository(db).BulkUpdateTags(
		context.Background(),
		[]uuid.UUID{uuid.New()},
		[]string{"tag"},
		"set",
	)

	require.Error(t, err)
	assert.Zero(t, n)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── GetHostGroups ──────────────────────────────────────────────────────────

func TestHostRepository_GetHostGroups_Empty(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery("SELECT hg.id").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "color"}))

	groups, err := NewHostRepository(db).GetHostGroups(context.Background(), uuid.New())

	require.NoError(t, err)
	// Must return a non-nil slice so callers can range without nil checks.
	assert.NotNil(t, groups)
	assert.Empty(t, groups)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_GetHostGroups_WithGroups(t *testing.T) {
	db, mock := newMockDB(t)
	g1, g2 := uuid.New(), uuid.New()

	mock.ExpectQuery("SELECT hg.id").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "color"}).
			AddRow(g1, "infra", "#10b981").
			AddRow(g2, "prod", ""))

	groups, err := NewHostRepository(db).GetHostGroups(context.Background(), uuid.New())

	require.NoError(t, err)
	require.Len(t, groups, 2)
	assert.Equal(t, g1, groups[0].ID)
	assert.Equal(t, "infra", groups[0].Name)
	assert.Equal(t, "#10b981", groups[0].Color)
	assert.Equal(t, g2, groups[1].ID)
	assert.Equal(t, "prod", groups[1].Name)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_GetHostGroups_DBError(t *testing.T) {
	db, mock := newMockDB(t)

	mock.ExpectQuery("SELECT hg.id").
		WillReturnError(fmt.Errorf("connection lost"))

	groups, err := NewHostRepository(db).GetHostGroups(context.Background(), uuid.New())

	require.Error(t, err)
	assert.Nil(t, groups)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── GetHost tags integration (unit) ───────────────────────────────────────
// Verifies that GetHost correctly populates host.Tags from the tags column.

func TestHostRepository_GetHost_PopulatesTags(t *testing.T) {
	db, mock := newMockDB(t)
	expectKnowledgeBegin(mock)
	id := uuid.New()
	now := time.Now().UTC()

	// Main host SELECT — includes the tags and mDNS columns.
	mock.ExpectQuery("SELECT").
		WillReturnRows(sqlmock.NewRows(getHostColumns).
			AddRow(
				id, "10.0.0.5",
				nil, nil, nil, // hostname, mac, vendor
				nil, nil, nil, // os_family, os_name, os_version
				nil, nil, nil, // os_confidence, os_detected_at, os_method
				nil,                // os_details
				nil,                // discovery_method
				nil, nil, nil, nil, // response_time fields
				false, false, false, false, nil, // ignore_scanning, exclude_scheduled_scans, ip_vacated
				now, now, "up", // first_seen, last_seen, status
				nil, nil, 0, // status_changed_at, previous_status, timeout_count
				pq.StringArray{"prod", "web"}, // tags

				nil, nil, // last_port_scan_at, last_port_scan_ports
				nil, nil, nil, // mdns_name, mdns_model, mdns_osxvers
				nil, nil, nil, // custom_name, hostname_source, notes
				nil, nil, nil, nil, false, // device type, source, confidence, override, shared MAC
				nil,     // open_port_keys
				nil, "", // device_type_evidence, vip_hint
				nil, nil, nil, nil, false, "", "", // os_source, mac_source, scan timing
			))

	// fetchHostPorts — no ports.
	mock.ExpectQuery("SELECT DISTINCT").
		WillReturnRows(sqlmock.NewRows([]string{"port", "protocol", "state", "service_name", "scanned_at"}))

	// fetchHostScanCount.
	mock.ExpectQuery("SELECT COUNT").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	// GetHostGroups — no groups.
	mock.ExpectQuery("SELECT hg.id").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "color"}))

	expectNoHostScore(mock)
	host, err := NewHostRepository(db).GetHost(context.Background(), id)

	require.NoError(t, err)
	require.NotNil(t, host)
	require.Len(t, host.Tags, 2)
	assert.Equal(t, "prod", host.Tags[0])
	assert.Equal(t, "web", host.Tags[1])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHostRepository_GetHost_EmptyTags(t *testing.T) {
	db, mock := newMockDB(t)
	expectKnowledgeBegin(mock)
	id := uuid.New()
	now := time.Now().UTC()

	mock.ExpectQuery("SELECT").
		WillReturnRows(sqlmock.NewRows(getHostColumns).
			AddRow(
				id, "10.0.0.6",
				nil, nil, nil,
				nil, nil, nil,
				nil, nil, nil,
				nil, nil,
				nil, nil, nil, nil,
				false, false, false, false, nil,
				now, now, "up",
				nil, nil, 0,
				pq.StringArray{},

				nil, nil, // last_port_scan_at, last_port_scan_ports
				nil, nil, nil, // mdns_name, mdns_model, mdns_osxvers
				nil, nil, nil, // custom_name, hostname_source, notes
				nil, nil, nil, nil, false, // device type, source, confidence, override, shared MAC
				nil,     // open_port_keys
				nil, "", // device_type_evidence, vip_hint
				nil, nil, nil, nil, false, "", "", // os_source, mac_source, scan timing
			))

	mock.ExpectQuery("SELECT DISTINCT").
		WillReturnRows(sqlmock.NewRows([]string{"port", "protocol", "state", "service_name", "scanned_at"}))

	mock.ExpectQuery("SELECT COUNT").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	mock.ExpectQuery("SELECT hg.id").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "color"}))

	expectNoHostScore(mock)
	host, err := NewHostRepository(db).GetHost(context.Background(), id)

	require.NoError(t, err)
	// An empty pq.StringArray scans to an empty (non-nil) slice.
	assert.NotNil(t, host.Tags)
	assert.Empty(t, host.Tags)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ── ListHosts tags (unit) ──────────────────────────────────────────────────
// Verifies that scanHostRows correctly populates host.Tags.

func TestHostRepository_ScanHostRows_PopulatesTags(t *testing.T) {
	db, mock := newMockDB(t)
	expectKnowledgeBegin(mock)
	expectKnowledgeMembers(mock)
	id := uuid.New()
	now := time.Now().UTC()

	// The listHosts query selects aggregate columns between the standard host
	// columns and the trailing identity columns shared with GetHost.
	// mdns_name, mdns_model, mdns_osxvers, custom_name, hostname_source, notes,
	// device_type, device_type_source, device_type_confidence, hardware_override, shared_mac
	// The list query does not select device_type_evidence, vip_hint or mac_source (GetHost only).
	const trailingCols = 11
	hostCols := getHostColumns[:len(getHostColumns)-10]
	hostBaseCols := hostCols[:len(hostCols)-trailingCols]
	listCols := append(append([]string{}, hostBaseCols...),
		"open_ports", "total_ports_scanned", "scan_count",
	)
	listCols = append(listCols, hostCols[len(hostCols)-trailingCols:]...)
	listCols = append(listCols, "open_port_keys", "os_source", "scan_duration_ms",
		"scan_port_count", "slow", "vip_origin", "kubernetes_role", "pending_mac_conflicts")

	// getHostCount runs first in ListHosts.
	mock.ExpectQuery("SELECT COUNT").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	mock.ExpectQuery("SELECT").
		WillReturnRows(sqlmock.NewRows(listCols).
			AddRow(
				id, "10.0.0.7",
				nil, nil, nil,
				nil, nil, nil,
				nil, nil, nil,
				nil, nil,
				nil, nil, nil, nil,
				false, false, false, false, nil,
				now, now, "up",
				nil, nil, 0,
				pq.StringArray{"staging"},

				nil, nil, // last_port_scan_at, last_port_scan_ports
				sql.NullInt64{Int64: 2, Valid: true}, // open_ports
				int64(3),                             // total_ports_scanned
				sql.NullInt64{Int64: 1, Valid: true}, // scan_count
				nil, nil, nil,                        // mdns_name, mdns_model, mdns_osxvers
				nil, nil, nil, // custom_name, hostname_source, notes
				nil, nil, nil, nil, false, // device type, source, confidence, override, shared MAC
				pq.StringArray{"22/tcp", "53/udp"}, "manual", 41000, 100, true, "", "", 0,
			))
	mock.ExpectQuery("SELECT snapshot FROM identity_schedules").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("SELECT h.id, CASE WHEN h.ip_vacated").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	// The page's DNS zone names load in one query after the rows.
	mock.ExpectQuery("FROM dns_zone_records").
		WillReturnRows(sqlmock.NewRows([]string{"id", "fqdn", "record_type", "zone_name", "last_seen"}))
	// So do their SNMP names.
	collected := now.Add(-time.Hour)
	mock.ExpectQuery("FROM host_snmp_data").
		WillReturnRows(sqlmock.NewRows([]string{"host_id", "sys_name", "collected_at"}).
			AddRow(id, "core-sw", collected))
	// And their DNS-verified certificate names.
	mock.ExpectQuery("FROM certificates c").
		WillReturnRows(sqlmock.NewRows([]string{"host_id", "name"}).AddRow(id, "web.example.com"))
	// And the names in their PTR records.
	mock.ExpectQuery("FROM host_dns_records").
		WillReturnRows(sqlmock.NewRows([]string{"host_id", "value"}).AddRow(id, "a.example.com"))
	mock.ExpectQuery("SELECT host_id,host").WillReturnRows(sqlmock.NewRows([]string{"host_id"}))

	expectEmptyScoreInputs(mock)
	mock.ExpectRollback()
	filters := &HostFilters{}
	hosts, total, err := NewHostRepository(db).ListHosts(context.Background(), filters, 0, 10)

	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, hosts, 1)
	require.Len(t, hosts[0].Tags, 1)
	assert.Equal(t, "staging", hosts[0].Tags[0])
	assert.Equal(t, 2, hosts[0].OpenPorts)
	assert.Equal(t, 3, hosts[0].ObservedPorts)
	assert.Equal(t, 41000, *hosts[0].ScanDurationMs)
	assert.Equal(t, &HostSNMPName{SysName: "core-sw", CollectedAt: collected}, hosts[0].SNMPName)
	assert.Equal(t, []string{"web.example.com"}, hosts[0].CertDNSNames)
	assert.Equal(t, []string{"a.example.com"}, hosts[0].PTRNames)
	require.NoError(t, mock.ExpectationsWereMet())
}
