package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
)

var deviceTypeHostCols = []string{
	"id", "vendor", "os_family", "os_name", "os_confidence", "device_class", "open_and_closed_tcp",
	"os_source", "device_type", "device_type_source", "device_type_confidence", "device_type_evidence",
	"hostname", "mdns_name", "custom_name", "sys_descr", "sys_object_id", "sys_name", "period",
	"address", "mdns_at", "snmp_at", "os_at", "detected_name", "detected_family",
	"adapter_seen", "adapter_mac", "adapter_vendor", "has_os_report", "newer_fingerprint", "kubernetes_role",
	"mac", "is_vip", "ip_vacated", "hardware_override", "hardware_hostname", "smb",
}

var (
	deviceTypePortCols = []string{
		"host_id", "port", "protocol", "state", "category", "service", "address", "observed_at", "closed_at",
	}
	deviceTypeBannerCols = []string{
		"host_id", "source", "address", "protocol", "port", "observed_at",
		"service", "guessed", "version", "banner", "title", "headers", "product", "product_version", "redirect",
	}
)

var portsFoundAt = time.Date(2026, 5, 1, 11, 0, 0, 0, time.UTC)

// expectSignals queues the read of the signals of one host.
func expectSignals(mock sqlmock.Sqlmock, id uuid.UUID, source string) {
	mock.ExpectBegin()
	expectSignalQueries(mock, id, source)
	mock.ExpectRollback()
}

// expectClassified queues a refresh of one host up to the UPDATE.
func expectClassified(mock sqlmock.Sqlmock, id uuid.UUID, source string) {
	expectLocked(mock, id, source)
	expectSignalQueries(mock, id, source)
}

// expectLocked queues the start of a refresh, which finds and locks one host.
func expectLocked(mock sqlmock.Sqlmock, id uuid.UUID, source string) {
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM hosts\s+WHERE id = ANY\(\$1::uuid\[\]\) ORDER BY id FOR NO KEY UPDATE$`).
		WithArgs(pq.Array([]uuid.UUID{id})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "source"}).AddRow(id, source))
}

// expectRefreshed queues a refresh of one host that infers a printer.
func expectRefreshed(mock sqlmock.Sqlmock, id uuid.UUID, source string) {
	expectClassified(mock, id, source)
	mock.ExpectExec(`UPDATE hosts\s+SET device_type = v.type,\s+device_type_source = 'inferred'`).
		WithArgs(inferredArg{id: id, typ: "printer"}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

// expectSignalQueries queues the six signal queries for one host.
func expectSignalQueries(mock sqlmock.Sqlmock, id uuid.UUID, source string) {
	mock.ExpectQuery(`FROM host_snmp_data sd`).
		WithArgs(pq.Array([]uuid.UUID{id}), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(deviceTypeHostCols).AddRow(
			id, "HP Inc.", "Embedded", "HP LaserJet", 97, "printer", "true", "", "", source, nil, nil,
			"npi1a2b3c", "", "Office printer",
			"HP ETHERNET MULTI-ENVIRONMENT", ".1.3.6.1.4.1.11.2.3.9.1", "", 3,
			"192.0.2.1", nil, portsFoundAt, portsFoundAt, "HP LaserJet", "Embedded", nil, "", "", true, nil, "",
			"", false, false, "", "", false,
		))
	mock.ExpectQuery(`FROM current_ports`).
		WithArgs(pq.Array([]uuid.UUID{id}), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(deviceTypePortCols).
			AddRow(id, 9100, "tcp", "open", "", "jetdirect", "192.0.2.1", portsFoundAt, nil).
			AddRow(id, 631, "tcp", "open", "printing", "ipp", "192.0.2.1", portsFoundAt, nil).
			AddRow(id, 161, "udp", "closed", "network", "snmp", "192.0.2.1", portsFoundAt, nil).
			AddRow(id, 22, "tcp", "closed", "remote", "ssh", "192.0.2.1", portsFoundAt, nil).
			AddRow(id, 37777, "tcp", "open", "camera", "", "192.0.2.1", portsFoundAt, nil))
	mock.ExpectQuery(`FROM port_banners`).
		WithArgs(pq.Array([]uuid.UUID{id}), sqlmock.AnyArg(), sqlmock.AnyArg(),
			maxBannerChars, maxTitleChars, portBannerVersionLimit).
		WillReturnRows(sqlmock.NewRows(deviceTypeBannerCols).
			AddRow(id, SourceBannerGrab, "192.0.2.1", "tcp", 80, time.Now(), "http", false, "HP HTTP Server", "",
				"HP Color LaserJet MFP M281fdw", nil, "HP HTTP Server", "", "").
			AddRow(id, SourceNmapScript, "192.0.2.1", "tcp", 443, time.Now(), "", false, "", "",
				"HP Color LaserJet MFP M281fdw", nil, "", "", ""))
	mock.ExpectQuery("SELECT host_id,host").WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery(`JOIN reverse_name_observations`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`FROM certificates`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	expectOSInputs(mock)
}

func TestLoadDeviceTypeSignals_Success(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectSignals(mock, id, "inferred")

	sig, source, err := NewHostRepository(db).LoadDeviceTypeSignals(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, "inferred", source)
	assert.Equal(t, "HP Inc.", sig.Vendor)
	assert.Empty(t, sig.MDNSModel)
	assert.Equal(t, "Embedded", sig.OSFamily)
	assert.Equal(t, "HP LaserJet", sig.OSName)
	assert.Equal(t, 97, sig.OSAccuracy)
	assert.Equal(t, "printer", sig.OSDeviceClass)
	assert.True(t, sig.HasClosedPort, "22/tcp is closed")
	assert.Equal(t, []devicetype.Port{
		{Number: 161, Protocol: "udp", Category: "network", Service: "snmp"},
		{Number: 22, Protocol: "tcp", Category: "remote", Service: "ssh"},
	}, sig.ClosedPorts)
	assert.Equal(t, devicetype.OSPortsOpenAndClosed, sig.OSPortEvidence)
	assert.Equal(t, "HP ETHERNET MULTI-ENVIRONMENT", sig.SNMPSysDescr)
	assert.Equal(t, ".1.3.6.1.4.1.11.2.3.9.1", sig.SNMPSysObjectID)
	// Empty names are dropped.
	assert.Equal(t, []string{"npi1a2b3c", "Office printer"}, sig.Hostnames)
	assert.Equal(t, []devicetype.Port{
		{Number: 9100, Protocol: "tcp", Service: "jetdirect"},
		{Number: 631, Protocol: "tcp", Category: "printing", Service: "ipp"},
		{Number: 37777, Protocol: "tcp", Category: "camera"},
	}, sig.OpenPorts)
	// Empty banners and repeated titles are dropped.
	assert.Equal(t, []string{"http HP HTTP Server"}, sig.Banners)
	assert.Equal(t, []string{"HP Color LaserJet MFP M281fdw"}, sig.HTTPTitles)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// The listeners behind the open ports say where and when each was found.
func TestDeviceTypeSignals_Listeners(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectSignals(mock, id, "inferred")
	hosts, err := NewHostRepository(db).DeviceTypeSignals(t.Context(), []uuid.UUID{id}, time.Now())
	require.NoError(t, err)
	assert.EqualValues(t, 3, hosts[id].Period)
	listener := func(port int, category string) Listener {
		return Listener{Category: category, EvidenceEndpoint: EvidenceEndpoint{
			Source: SourcePortScan, Address: "192.0.2.1", Transport: "tcp", Port: port, ObservedAt: portsFoundAt,
		}}
	}
	assert.Equal(t, []Listener{listener(9100, ""), listener(631, "printing"), listener(37777, "camera")},
		hosts[id].Listeners, "closed ports are not listed")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestLoadDeviceTypeSignals_BannerQueryError(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM host_snmp_data sd`).
		WillReturnRows(sqlmock.NewRows(deviceTypeHostCols).
			AddRow(id, "", "", "", 0, "", "", "", "", "", nil, nil, "", "", "", "", "", "", 0,
				"192.0.2.1", nil, nil, nil, "", "", nil, "", "", false, nil, "", "", false, false, "", "", false))
	mock.ExpectQuery(`FROM current_ports`).WillReturnRows(sqlmock.NewRows(deviceTypePortCols))
	mock.ExpectQuery(`FROM port_banners`).WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()

	_, _, err := NewHostRepository(db).LoadDeviceTypeSignals(context.Background(), id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "banners")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLoadDeviceTypeSignals_NotFound(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM host_snmp_data sd`).
		WillReturnRows(sqlmock.NewRows(deviceTypeHostCols))
	mock.ExpectQuery(`FROM current_ports`).WillReturnRows(sqlmock.NewRows(deviceTypePortCols))
	mock.ExpectQuery(`FROM port_banners`).WillReturnRows(sqlmock.NewRows(deviceTypeBannerCols))
	mock.ExpectQuery("SELECT host_id,host").WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery(`JOIN reverse_name_observations`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`FROM certificates`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectRollback()

	_, _, err := NewHostRepository(db).LoadDeviceTypeSignals(context.Background(), id)
	require.Error(t, err)
	assert.True(t, errors.IsNotFound(err))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLoadDeviceTypeSignals_PortQueryError(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM host_snmp_data sd`).
		WillReturnRows(sqlmock.NewRows(deviceTypeHostCols).
			AddRow(id, "", "", "", 0, "", "", "", "", "", nil, nil, "", "", "", "", "", "", 0,
				"192.0.2.1", nil, nil, nil, "", "", nil, "", "", false, nil, "", "", false, false, "", "", false))
	mock.ExpectQuery(`FROM current_ports`).WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()

	_, _, err := NewHostRepository(db).LoadDeviceTypeSignals(context.Background(), id)
	require.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestRefreshDeviceType_WritesInferredType(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectRefreshed(mock, id, "")

	require.NoError(t, NewHostRepository(db).RefreshDeviceType(context.Background(), id))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// inferredArg matches the classifications argument of the UPDATE when it holds one
// host with this type and, if set, this evidence.
type inferredArg struct {
	id       uuid.UUID
	typ      devicetype.Type
	evidence *devicetype.Evidence
}

func (a inferredArg) Match(v driver.Value) bool {
	j, ok := v.(string)
	var got []inferredDeviceType
	if !ok || json.Unmarshal([]byte(j), &got) != nil || len(got) != 1 {
		return false
	}
	return got[0].ID == a.id && got[0].Type == a.typ &&
		(a.evidence == nil || slices.Contains(got[0].Evidence, *a.evidence))
}

// evidenceArg matches the evidence argument of a manual type.
type evidenceArg struct {
	t    *testing.T
	want devicetype.Evidence
}

func (a evidenceArg) Match(v driver.Value) bool {
	j, ok := v.(string) // JSONB.Value binds as text
	if !ok {
		return false
	}
	var got []devicetype.Evidence
	if err := json.Unmarshal([]byte(j), &got); err != nil {
		return false
	}
	return assert.Contains(a.t, got, a.want)
}

func TestRefreshDeviceType_StoresEvidence(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectClassified(mock, id, "inferred")
	// The fuzzy (97%) OS guess is capped below the threshold.
	want := &devicetype.Evidence{Source: devicetype.EvidenceOSGuess, Detail: "HP LaserJet (97%)", Points: 30}
	mock.ExpectExec(`device_type_evidence = v.evidence`).
		WithArgs(inferredArg{id: id, typ: "printer", evidence: want}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, NewHostRepository(db).RefreshDeviceType(context.Background(), id))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOSPortEvidenceFromDetails(t *testing.T) {
	assert.Equal(t, devicetype.OSPortsOpenAndClosed, osPortEvidenceFromDetails("true"))
	assert.Equal(t, devicetype.OSPortsMissing, osPortEvidenceFromDetails("false"))
	assert.Equal(t, devicetype.OSPortsNotRecorded, osPortEvidenceFromDetails(""))
}

func TestRefreshDeviceType_SkipsManual(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectLocked(mock, id, "manual")
	mock.ExpectRollback() // without an UPDATE

	require.NoError(t, NewHostRepository(db).RefreshDeviceType(context.Background(), id))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestRefreshDeviceType_Errors(t *testing.T) {
	id := uuid.New()
	for name, expect := range map[string]func(sqlmock.Sqlmock){
		"begin": func(m sqlmock.Sqlmock) { m.ExpectBegin().WillReturnError(sql.ErrConnDone) },
		"lock": func(m sqlmock.Sqlmock) {
			m.ExpectBegin()
			m.ExpectQuery(`FOR NO KEY UPDATE`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
		"signals": func(m sqlmock.Sqlmock) {
			expectLocked(m, id, "inferred")
			m.ExpectQuery(`FROM host_snmp_data sd`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
		"update": func(m sqlmock.Sqlmock) {
			expectClassified(m, id, "inferred")
			m.ExpectExec(`UPDATE hosts`).WillReturnError(sql.ErrConnDone)
			m.ExpectRollback()
		},
		"commit": func(m sqlmock.Sqlmock) {
			expectClassified(m, id, "inferred")
			m.ExpectExec(`UPDATE hosts`).WillReturnResult(sqlmock.NewResult(0, 1))
			m.ExpectCommit().WillReturnError(sql.ErrConnDone)
		},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock := newMockDB(t)
			expect(mock)
			require.Error(t, NewHostRepository(db).RefreshDeviceType(context.Background(), id))
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestReclassifyDeviceType_WritesInferredType(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectRefreshed(mock, id, "inferred")

	require.NoError(t, NewHostRepository(db).ReclassifyDeviceType(context.Background(), id))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReclassifyDeviceType_ManualIsConflict(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	expectLocked(mock, id, "manual")
	mock.ExpectRollback()

	err := NewHostRepository(db).ReclassifyDeviceType(context.Background(), id)
	require.Error(t, err)
	assert.True(t, errors.IsConflict(err))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReclassifyDeviceType_NotFound(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`FOR NO KEY UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id", "source"}))
	mock.ExpectRollback()

	err := NewHostRepository(db).ReclassifyDeviceType(context.Background(), uuid.New())
	assert.True(t, errors.IsNotFound(err))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSetManualDeviceType_NotFound(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	typ := devicetype.NAS
	mock.ExpectExec(`device_type_source = 'manual'`).
		WithArgs(pq.Array([]uuid.UUID{id}), "nas", nil).
		WillReturnResult(sqlmock.NewResult(0, 0))

	_, err := NewHostRepository(db).SetManualDeviceType(context.Background(), id, &typ, "")
	require.Error(t, err)
	assert.True(t, errors.IsNotFound(err))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSetManualDeviceType_DBError(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectExec(`device_type = NULL`).WithArgs(pq.Array([]uuid.UUID{id})).WillReturnError(sql.ErrConnDone)

	_, err := NewHostRepository(db).SetManualDeviceType(context.Background(), id, nil, "")
	require.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestListInferableHostIDs(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery(`FROM hosts.*IS NOT TRUE\s+ORDER BY id`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	ids, err := NewHostRepository(db).ListInferableHostIDs(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{}, ids)

	mock.ExpectQuery(`FROM hosts`).WillReturnError(sql.ErrConnDone)
	_, err = NewHostRepository(db).ListInferableHostIDs(t.Context())
	require.ErrorIs(t, err, sql.ErrConnDone)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Each step of a batch can fail, before and after it takes the lock.
func TestRefreshDeviceTypes_Errors(t *testing.T) {
	id := uuid.New()
	for name, expect := range map[string]func(sqlmock.Sqlmock){
		"read": func(m sqlmock.Sqlmock) { m.ExpectBegin().WillReturnError(sql.ErrConnDone) },
		"save": func(m sqlmock.Sqlmock) {
			expectSignals(m, id, "")
			m.ExpectBegin().WillReturnError(sql.ErrConnDone)
		},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock := newMockDB(t)
			expect(mock)
			_, _, err := NewHostRepository(db).RefreshDeviceTypes(t.Context(), []uuid.UUID{id}, time.Now)
			require.ErrorIs(t, err, sql.ErrConnDone)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestBuildHostFilters_DeviceType(t *testing.T) {
	where, args := buildHostFilters(&HostFilters{DeviceType: "unknown"})
	assert.Equal(t, "WHERE COALESCE(h.device_type, 'unknown') = $1", where)
	assert.Equal(t, []interface{}{"unknown"}, args)
}

// expectGetHost queues GetHost's queries, returning a host row with the
// given device type columns.
func expectGetHost(mock sqlmock.Sqlmock, id uuid.UUID, deviceType, source, confidence any) {
	expectKnowledgeBegin(mock)
	now := time.Now().UTC()
	mock.ExpectQuery(`FROM hosts h\s+LEFT JOIN latest_host_scan_timing timing`).
		WithArgs(id, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(getHostColumns).AddRow(
			id, "10.0.0.9", nil, nil, nil,
			nil, nil, nil, nil,
			nil, nil, nil,
			nil,
			nil, nil, nil, nil,
			false, false, false, false, nil,
			now, now, "up",
			nil, nil, 0,
			pq.StringArray{},
			nil, nil, // the last port scan
			nil, nil, nil, // mDNS name, model, and OS version
			nil, nil, nil,
			deviceType, source, confidence, nil, false,
			nil, // open port keys
			nil, "", nil, nil, nil, nil, false, "", "",
		))
	mock.ExpectQuery(`SELECT DISTINCT`).
		WillReturnRows(sqlmock.NewRows([]string{"port", "protocol", "state", "service_name", "scanned_at"}))
	mock.ExpectQuery(`SELECT COUNT`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT hg.id`).WillReturnRows(sqlmock.NewRows([]string{"id", "name", "color"}))
	expectNoHostScore(mock)
}

func TestSetManualDeviceType_SetsManual(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	typ := devicetype.Camera
	mock.ExpectExec(`SET device_type = \$2, device_type_source = 'manual', device_type_confidence = NULL,\s+`+
		`device_type_evidence = \$3`).
		WithArgs(pq.Array([]uuid.UUID{id}), "camera", nil).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectGetHost(mock, id, "camera", "manual", nil)

	host, err := NewHostRepository(db).SetManualDeviceType(context.Background(), id, &typ, "")
	require.NoError(t, err)
	require.NotNil(t, host.DeviceType)
	assert.Equal(t, "camera", *host.DeviceType)
	assert.Equal(t, "manual", *host.DeviceTypeSource)
	assert.Nil(t, host.DeviceTypeConfidence)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSetManualDeviceType_StoresTheReasonAsEvidence(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	typ := devicetype.TVMedia
	mock.ExpectExec(`device_type_source = 'manual'`).
		WithArgs(pq.Array([]uuid.UUID{id}), "tv_media",
			JSONB(`[{"source":"manual_reason","detail":"AirPlay and a Devialet name","points":0}]`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectGetHost(mock, id, "tv_media", "manual", nil)

	_, err := NewHostRepository(db).SetManualDeviceType(context.Background(), id, &typ, "AirPlay and a Devialet name")
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSetManualDeviceType_ClearReinfers(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectExec(`SET device_type = NULL, device_type_source = NULL`).
		WithArgs(pq.Array([]uuid.UUID{id})).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectRefreshed(mock, id, "")
	expectGetHost(mock, id, "printer", "inferred", 60)

	host, err := NewHostRepository(db).SetManualDeviceType(context.Background(), id, nil, "")
	require.NoError(t, err)
	assert.Equal(t, "printer", *host.DeviceType)
	assert.Equal(t, "inferred", *host.DeviceTypeSource)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSetManualDeviceType_ClearSucceedsWhenReinferenceFails(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectExec(`SET device_type = NULL, device_type_source = NULL`).
		WithArgs(pq.Array([]uuid.UUID{id})).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectBegin().WillReturnError(sql.ErrConnDone)
	expectGetHost(mock, id, nil, nil, nil)

	host, err := NewHostRepository(db).SetManualDeviceType(context.Background(), id, nil, "")
	require.NoError(t, err, "the clear was saved, so the caller must not see a failure")
	assert.Nil(t, host.DeviceType)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkSetDeviceType_SetsManualOnEveryHost(t *testing.T) {
	db, mock := newMockDB(t)
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	typ := devicetype.SmartHome
	mock.ExpectExec(`device_type_source = 'manual'.*WHERE id = ANY\(\$1::uuid\[\]\)`).
		WithArgs(pq.Array(ids), "smart_home", evidenceArg{t: t, want: devicetype.Evidence{
								Source: devicetype.EvidenceManualReason, Detail: "lab gear"}}).
		WillReturnResult(sqlmock.NewResult(0, 2)) // one id is gone

	n, err := NewHostRepository(db).BulkSetDeviceType(context.Background(), ids, &typ, "lab gear")
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkSetDeviceType_AutomaticClearsAndReclassifiesEach(t *testing.T) {
	db, mock := newMockDB(t)
	a, b := uuid.New(), uuid.New()
	mock.ExpectExec(`SET device_type = NULL, device_type_source = NULL`).
		WithArgs(pq.Array([]uuid.UUID{a, b})).
		WillReturnResult(sqlmock.NewResult(0, 2))
	for _, id := range []uuid.UUID{a, b} {
		expectRefreshed(mock, id, "")
	}

	n, err := NewHostRepository(db).BulkSetDeviceType(context.Background(), []uuid.UUID{a, b}, nil, "")
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkSetDeviceType_Empty(t *testing.T) {
	db, mock := newMockDB(t)
	n, err := NewHostRepository(db).BulkSetDeviceType(context.Background(), nil, nil, "")
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestBulkSetDeviceType_DBError(t *testing.T) {
	db, mock := newMockDB(t)
	typ := devicetype.NAS
	mock.ExpectExec(`UPDATE hosts`).WillReturnError(sql.ErrConnDone)

	_, err := NewHostRepository(db).BulkSetDeviceType(context.Background(), []uuid.UUID{uuid.New()}, &typ, "")
	require.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestListReclassifiableHostIDs_SkipsManualAndAppliesFilters(t *testing.T) {
	db, mock := newMockDB(t)
	a, b := uuid.New(), uuid.New()
	mock.ExpectQuery(`WHERE h.status = \$1 AND .*COALESCE\(h.device_type, 'unknown'\) = \$2`+
		`.* AND \(h\.device_type_source IN \('manual', 'confirmed'\)\) IS NOT TRUE\s+GROUP BY h.id`).
		WithArgs("up", "camera").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(a).AddRow(b))

	ids, err := NewHostRepository(db).ListReclassifiableHostIDs(context.Background(),
		&HostFilters{Status: "up", DeviceType: "camera"})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{a, b}, ids)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestListReclassifiableHostIDs_NoFilters(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery(`WHERE \(h\.device_type_source IN \('manual', 'confirmed'\)\) IS NOT TRUE`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	ids, err := NewHostRepository(db).ListReclassifiableHostIDs(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{}, ids)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestListReclassifiableHostIDs_DBError(t *testing.T) {
	db, mock := newMockDB(t)
	mock.ExpectQuery(`SELECT h.id FROM hosts h`).WillReturnError(sql.ErrConnDone)

	_, err := NewHostRepository(db).ListReclassifiableHostIDs(context.Background(), &HostFilters{})
	require.Error(t, err)
}

func TestLoadDeviceTypeSignals_ManualOSIsReliable(t *testing.T) {
	db, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM host_snmp_data sd`).
		WillReturnRows(sqlmock.NewRows(deviceTypeHostCols).AddRow(
			id, "Apple, Inc.", "iOS", "Apple tvOS", 100, "game console", "false", "manual", "", "inferred", nil, nil,
			"lounge", "", "", "", "", "", 0, "192.0.2.1", nil, nil, portsFoundAt, "Detected", "Other",
			nil, "", "", false, nil, "", "", false, false, "", "", false,
		))
	mock.ExpectQuery(`FROM current_ports`).WillReturnRows(sqlmock.NewRows(deviceTypePortCols))
	mock.ExpectQuery(`FROM port_banners`).WillReturnRows(sqlmock.NewRows(deviceTypeBannerCols))
	mock.ExpectQuery("SELECT host_id,host").WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery(`JOIN reverse_name_observations`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`FROM certificates`).WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectRollback()

	sig, _, err := NewHostRepository(db).LoadDeviceTypeSignals(context.Background(), id)
	require.NoError(t, err)
	assert.True(t, sig.OSManual)
	assert.Equal(t, "Apple tvOS", sig.OSName)
	assert.Zero(t, sig.OSAccuracy, "nmap's accuracy belongs to the guess the user replaced")
	assert.Empty(t, sig.OSDeviceClass, "nmap's device class belongs to the guess the user replaced")
	assert.Equal(t, devicetype.TVMedia, devicetype.Classify(sig).Type)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestListHostIDs_AppliesFiltersAndLimit(t *testing.T) {
	db, mock := newMockDB(t)
	a := uuid.New()
	mock.ExpectQuery(`WHERE h.status = \$1\s+GROUP BY h.id, h.last_seen\s+ORDER BY h.last_seen DESC LIMIT \$2`).
		WithArgs("up", 501).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(a))

	ids, err := NewHostRepository(db).ListHostIDs(context.Background(), &HostFilters{Status: "up"}, 501)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{a}, ids)
	assert.NoError(t, mock.ExpectationsWereMet())
}
