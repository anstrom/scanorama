// Package enrichment — unit tests for SNMP enrichment helper functions.
package enrichment

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/gosnmp/gosnmp"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestSNMPEnricher_StoresSysNameFromUDPReply(t *testing.T) {
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	require.NoError(t, listener.SetDeadline(time.Now().Add(3*time.Second)))
	answered := make(chan error, 1)
	go func() {
		var buf [2048]byte
		n, peer, err := listener.ReadFromUDP(buf[:])
		if err != nil {
			answered <- err
			return
		}
		client := &gosnmp.GoSNMP{}
		request, err := client.SnmpDecodePacket(buf[:n])
		if err != nil {
			answered <- err
			return
		}
		if request.Community != "test-community" || request.PDUType != gosnmp.GetRequest {
			answered <- fmt.Errorf("unexpected SNMP discovery request")
			return
		}
		reply := gosnmp.SnmpPacket{Version: request.Version, Community: request.Community,
			RequestID: request.RequestID, PDUType: gosnmp.GetResponse,
			Variables: []gosnmp.SnmpPDU{{Name: oidSysName, Type: gosnmp.OctetString, Value: []byte("lab-switch")}},
		}
		encoded, err := reply.MarshalMsg()
		if err == nil {
			_, err = listener.WriteToUDP(encoded, peer)
		}
		answered <- err
	}()

	rawDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawDB.Close() })
	database := &db.DB{DB: sqlx.NewDb(rawDB, "sqlmock")}
	id := uuid.New()
	expectSNMPRead(mock)
	mock.ExpectExec(`INSERT INTO host_snmp_data`).WithArgs(id, "127.0.0.1", "1:1:", nil, sqlmock.AnyArg(),
		"lab-switch", nil, nil, nil, nil, nil, "[]", nil, sqlmock.AnyArg(), nil).
		WillReturnResult(sqlmock.NewResult(0, 1))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	target := SNMPTarget{
		HostID: id, IP: "127.0.0.1", Community: "test-community",
		Port: listener.LocalAddr().(*net.UDPAddr).AddrPort().Port(),
	}
	require.NoError(t, NewSNMPEnricher(db.NewSNMPRepository(database), slog.Default()).
		EnrichHost(ctx, target))
	require.NoError(t, <-answered)
	require.NoError(t, mock.ExpectationsWereMet())
}

// snmpAgent is a device's SNMPv2c agent. It answers GET and GETNEXT, with
// noSuchInstance for an OID it does not have, and refuses GETBULK with genErr,
// as some devices do. mib must be in OID order.
type snmpAgent struct {
	mib []gosnmp.SnmpPDU
	// refuse, if set, reports the requests to answer with genErr.
	refuse func(request *gosnmp.SnmpPacket) bool
}

// start serves the agent on loopback until the test ends and returns its UDP
// port. Over the wire, gosnmp decodes every value as it does a device's.
func (a snmpAgent) start(t *testing.T) uint16 {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = conn.Close()
		<-done
	})
	go func() {
		defer close(done)
		buf := make([]byte, 65535)
		for {
			n, peer, err := conn.ReadFromUDP(buf)
			if err != nil {
				return // closed by the cleanup
			}
			request, err := (&gosnmp.GoSNMP{}).SnmpDecodePacket(buf[:n])
			if !assert.NoError(t, err) {
				continue
			}
			encoded, err := a.answer(request).MarshalMsg()
			if !assert.NoError(t, err) {
				continue
			}
			_, err = conn.WriteToUDP(encoded, peer)
			assert.NoError(t, err)
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr).AddrPort().Port()
}

func (a snmpAgent) answer(request *gosnmp.SnmpPacket) *gosnmp.SnmpPacket {
	reply := &gosnmp.SnmpPacket{Version: request.Version, Community: request.Community,
		RequestID: request.RequestID, PDUType: gosnmp.GetResponse}
	if request.PDUType == gosnmp.GetBulkRequest || (a.refuse != nil && a.refuse(request)) {
		reply.Error, reply.ErrorIndex = gosnmp.GenErr, 1
		reply.Variables = request.Variables
		return reply
	}
	for _, want := range request.Variables {
		if request.PDUType == gosnmp.GetNextRequest {
			reply.Variables = append(reply.Variables, a.next(want.Name))
			continue
		}
		i := slices.IndexFunc(a.mib, func(v gosnmp.SnmpPDU) bool { return v.Name == want.Name })
		if i < 0 {
			reply.Variables = append(reply.Variables, gosnmp.SnmpPDU{Name: want.Name, Type: gosnmp.NoSuchInstance})
			continue
		}
		reply.Variables = append(reply.Variables, a.mib[i])
	}
	return reply
}

// next returns the variable that follows oid, which is one the agent has or
// the root of a column.
func (a snmpAgent) next(oid string) gosnmp.SnmpPDU {
	i := slices.IndexFunc(a.mib, func(v gosnmp.SnmpPDU) bool {
		return v.Name == oid || strings.HasPrefix(v.Name, oid+".")
	})
	if i >= 0 && a.mib[i].Name == oid {
		i++
	}
	if i < 0 || i == len(a.mib) {
		return gosnmp.SnmpPDU{Name: oid, Type: gosnmp.EndOfMibView}
	}
	return a.mib[i]
}

// ifTableMIB returns ifNumber and an ifTable with the given interface indexes.
// Each interface is named if<index> and is up, at 1 Gbps.
func ifTableMIB(indexes ...int) []gosnmp.SnmpPDU {
	mib := []gosnmp.SnmpPDU{{Name: oidIfNumber, Type: gosnmp.Integer, Value: len(indexes)}}
	column := func(oid string, ber gosnmp.Asn1BER, value func(i int) any) {
		for _, i := range indexes {
			mib = append(mib, gosnmp.SnmpPDU{Name: fmt.Sprintf("%s.%d", oid, i), Type: ber, Value: value(i)})
		}
	}
	column(oidIfDescr, gosnmp.OctetString, func(i int) any { return fmt.Appendf(nil, "if%d", i) })
	column(oidIfSpeed, gosnmp.Gauge32, func(int) any { return uint32(1_000_000_000) })
	column(oidIfPhysAddr, gosnmp.OctetString, func(i int) any {
		return []byte{0x02, 0x00, 0x5e, 0x10, 0x00, byte(i)}
	})
	column(oidIfAdminStatus, gosnmp.Integer, func(int) any { return ifOperStatusUp })
	column(oidIfOperStatus, gosnmp.Integer, func(int) any { return ifOperStatusUp })
	column(oidIfInOctets, gosnmp.Counter32, func(i int) any { return uint32(1000 + i) })
	column(oidIfOutOctets, gosnmp.Counter32, func(i int) any { return uint32(2000 + i) })
	return mib
}

// enrichedInterfaces runs EnrichHost against agent. It returns the interfaces
// it stores, nil when it leaves the stored ones alone, and what it logs.
func enrichedInterfaces(t *testing.T, agent snmpAgent) (ifaces []db.SNMPInterface, logged string) {
	t.Helper()
	port := agent.start(t)
	mockDB, mock := newNetworkMockDB(t)
	var stored capturedJSON
	args := make([]driver.Value, 15)
	for i := range args {
		args[i] = sqlmock.AnyArg()
	}
	args[11] = &stored // interfaces
	expectSNMPRead(mock)
	mock.ExpectExec(`INSERT INTO host_snmp_data`).WithArgs(args...).
		WillReturnResult(sqlmock.NewResult(0, 1))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	require.NoError(t, NewSNMPEnricher(db.NewSNMPRepository(mockDB), logger).
		EnrichHost(ctx, SNMPTarget{HostID: uuid.New(), IP: "127.0.0.1", Port: port}))
	require.NoError(t, mock.ExpectationsWereMet())

	if stored == nil {
		return nil, logs.String()
	}
	require.NoError(t, json.Unmarshal(stored, &ifaces))
	return ifaces, logs.String()
}

// capturedJSON is a sqlmock argument that keeps the JSON it is given.
type capturedJSON []byte

func (c *capturedJSON) Match(v driver.Value) bool {
	switch v := v.(type) {
	case nil:
		*c = nil
	case []byte:
		*c = slices.Clone(v)
	case string:
		*c = capturedJSON(v)
	default:
		return false
	}
	return true
}

func TestEnrichHost_StoresInterfacesAtSparseIndexes(t *testing.T) {
	ifaces, logs := enrichedInterfaces(t, snmpAgent{mib: ifTableMIB(1, 5, 10001)})

	assert.Equal(t, []db.SNMPInterface{
		{Name: "if1", AdminStatus: "up", Status: "up", Speed: 1000,
			MAC: "02:00:5e:10:00:01", RxBytes: 1001, TxBytes: 2001},
		{Name: "if5", AdminStatus: "up", Status: "up", Speed: 1000,
			MAC: "02:00:5e:10:00:05", RxBytes: 1005, TxBytes: 2005},
		{Name: "if10001", AdminStatus: "up", Status: "up", Speed: 1000,
			MAC: "02:00:5e:10:00:11", RxBytes: 11001, TxBytes: 12001},
	}, ifaces)
	assert.Empty(t, logs)
}

func TestEnrichHost_LeavesOutColumnsTheDeviceLacks(t *testing.T) {
	mib := slices.DeleteFunc(ifTableMIB(1), func(v gosnmp.SnmpPDU) bool {
		return strings.HasPrefix(v.Name, oidIfOperStatus+".") || strings.HasPrefix(v.Name, oidIfPhysAddr+".")
	})

	ifaces, _ := enrichedInterfaces(t, snmpAgent{mib: mib})
	assert.Equal(t, []db.SNMPInterface{
		{Name: "if1", AdminStatus: "up", Speed: 1000, RxBytes: 1001, TxBytes: 2001},
	}, ifaces)
}

func TestEnrichHost_CapsInterfaces(t *testing.T) {
	indexes := make([]int, snmpMaxInterfaces+10)
	for i := range indexes {
		indexes[i] = 101 + i
	}

	ifaces, logs := enrichedInterfaces(t, snmpAgent{mib: ifTableMIB(indexes...)})

	require.Len(t, ifaces, snmpMaxInterfaces)
	assert.Equal(t, "if101", ifaces[0].Name)
	last := ifaces[snmpMaxInterfaces-1]
	assert.Equal(t, "if164", last.Name)
	assert.Equal(t, uint64(2164), last.TxBytes, "every batch must be fetched")
	assert.Empty(t, logs)
}

func TestEnrichHost_NoInterfaces(t *testing.T) {
	ifaces, logs := enrichedInterfaces(t, snmpAgent{mib: ifTableMIB()})
	assert.Equal(t, []db.SNMPInterface{}, ifaces, "the device has none, so stored ones must go")
	assert.Empty(t, logs)
}

func TestEnrichHost_KeepsStoredInterfacesWhenTheWalkFails(t *testing.T) {
	for name, agent := range map[string]snmpAgent{
		"no interface table": {mib: []gosnmp.SnmpPDU{{Name: oidIfNumber, Type: gosnmp.Integer, Value: 2}}},
		"GETNEXT refused": {mib: ifTableMIB(1, 5), refuse: func(request *gosnmp.SnmpPacket) bool {
			return request.PDUType == gosnmp.GetNextRequest
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ifaces, logs := enrichedInterfaces(t, agent)
			assert.Nil(t, ifaces)
			assert.Contains(t, logs, "interface walk incomplete")
			assert.Contains(t, logs, "found=0 if_number=2")
		})
	}
}

func TestEnrichHost_StoresInterfacesFoundBeforeTheWalkFails(t *testing.T) {
	agent := snmpAgent{mib: ifTableMIB(1, 5, 7), refuse: func(request *gosnmp.SnmpPacket) bool {
		return request.PDUType == gosnmp.GetNextRequest && request.Variables[0].Name == oidIfDescr+".5"
	}}

	ifaces, logs := enrichedInterfaces(t, agent)

	require.Len(t, ifaces, 2)
	assert.Equal(t, "if1", ifaces[0].Name)
	assert.Equal(t, "if5", ifaces[1].Name)
	assert.Equal(t, "02:00:5e:10:00:05", ifaces[1].MAC)
	assert.Contains(t, logs, "found=2 if_number=3")
}

func TestEnrichHost_WarnsWhenABatchIsRefused(t *testing.T) {
	agent := snmpAgent{mib: ifTableMIB(1), refuse: func(request *gosnmp.SnmpPacket) bool {
		return request.PDUType == gosnmp.GetRequest && request.Variables[0].Name == oidIfAdminStatus+".1"
	}}

	ifaces, logs := enrichedInterfaces(t, agent)

	assert.Equal(t, []db.SNMPInterface{{Name: "if1"}}, ifaces)
	assert.Contains(t, logs, "interface batch refused")
	assert.Contains(t, logs, "status=GenErr")
}

// ── buildIfOIDs ───────────────────────────────────────────────────────────────

func TestBuildIfOIDs(t *testing.T) {
	assert.Equal(t, []string{
		oidIfAdminStatus + ".1", oidIfOperStatus + ".1", oidIfSpeed + ".1",
		oidIfPhysAddr + ".1", oidIfInOctets + ".1", oidIfOutOctets + ".1",
		oidIfAdminStatus + ".10001", oidIfOperStatus + ".10001", oidIfSpeed + ".10001",
		oidIfPhysAddr + ".10001", oidIfInOctets + ".10001", oidIfOutOctets + ".10001",
	}, buildIfOIDs([]int{1, 10001}))
}

func TestBuildIfOIDs_Empty(t *testing.T) {
	assert.Empty(t, buildIfOIDs(nil))
}

// ── indexFromOID ──────────────────────────────────────────────────────────────

func TestIndexFromOID(t *testing.T) {
	tests := []struct {
		name     string
		oid      string
		expected int
	}{
		{"simple index 1", ".1.3.6.1.2.1.2.2.1.2.1", 1},
		{"simple index 5", ".1.3.6.1.2.1.2.2.1.2.5", 5},
		{"index 64", ".1.3.6.1.2.1.2.2.1.8.64", 64},
		{"empty OID", "", 0},
		{"trailing non-numeric", ".1.3.6.1.2.1.2.2.1.2.abc", 0},
		{"root dot only", ".", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, indexFromOID(tc.oid))
		})
	}
}

// ── formatMAC ─────────────────────────────────────────────────────────────────

func TestFormatMAC(t *testing.T) {
	t.Run("valid 6 bytes", func(t *testing.T) {
		raw := "\x00\x1a\x2b\x3c\x4d\x5e"
		assert.Equal(t, "00:1a:2b:3c:4d:5e", formatMAC([]byte(raw)))
		assert.Equal(t, "00:1a:2b:3c:4d:5e", formatMAC(raw))
	})

	t.Run("wrong length returns empty", func(t *testing.T) {
		assert.Equal(t, "", formatMAC([]byte("\x00\x1a")))
	})

	t.Run("empty value returns empty", func(t *testing.T) {
		assert.Equal(t, "", formatMAC([]byte{}))
		assert.Equal(t, "", formatMAC(nil))
	})
}

// ── ptrStr ────────────────────────────────────────────────────────────────────

func TestPtrStr(t *testing.T) {
	t.Run("nil pointer returns empty string", func(t *testing.T) {
		assert.Equal(t, "", ptrStr(nil))
	})

	t.Run("non-nil pointer returns value", func(t *testing.T) {
		s := "hello"
		assert.Equal(t, "hello", ptrStr(&s))
	})
}

// ── parseSystemOIDs ───────────────────────────────────────────────────────────

func TestParseSystemOIDs_AllFields(t *testing.T) {
	vars := []gosnmp.SnmpPDU{
		{Name: oidSysDescr, Value: "Linux router"},
		{Name: oidSysObjectID, Value: ".1.3.6.1.4.1.14988.1"},
		{Name: oidSysName, Value: "my-router"},
		{Name: oidSysLocation, Value: "Server Room"},
		{Name: oidSysContact, Value: "admin@example.com"},
		{Name: oidSysUptime, Value: uint32(123456)},
		{Name: oidIfNumber, Value: uint32(4)},
	}

	d := parseSystemOIDs(vars)
	require.NotNil(t, d)

	require.NotNil(t, d.SysDescr)
	assert.Equal(t, "Linux router", *d.SysDescr)

	require.NotNil(t, d.SysName)
	assert.Equal(t, "my-router", *d.SysName)

	require.NotNil(t, d.SysObjectID)
	assert.Equal(t, ".1.3.6.1.4.1.14988.1", *d.SysObjectID)

	require.NotNil(t, d.SysLocation)
	assert.Equal(t, "Server Room", *d.SysLocation)

	require.NotNil(t, d.SysContact)
	assert.Equal(t, "admin@example.com", *d.SysContact)

	require.NotNil(t, d.SysUptime)
	assert.Equal(t, int64(123456), *d.SysUptime)

	require.NotNil(t, d.IfCount)
	assert.Equal(t, 4, *d.IfCount)
}

func TestParseSystemOIDs_EmptyString(t *testing.T) {
	// An empty string value should leave the field nil.
	vars := []gosnmp.SnmpPDU{
		{Name: oidSysName, Value: ""},
	}
	d := parseSystemOIDs(vars)
	assert.Nil(t, d.SysName, "empty string should not set the field")
}

func TestParseSystemOIDs_UnknownOID(t *testing.T) {
	vars := []gosnmp.SnmpPDU{
		{Name: ".9.9.9.9.9", Value: "ignored"},
	}
	// Should not panic and should return an empty struct.
	d := parseSystemOIDs(vars)
	require.NotNil(t, d)
	assert.Nil(t, d.SysName)
	assert.Nil(t, d.SysDescr)
}

// ── applyIfPDU ────────────────────────────────────────────────────────────────

func TestApplyIfPDU_Descr(t *testing.T) {
	entry := &ifData{}
	pdu := gosnmp.SnmpPDU{Name: oidIfDescr + ".1", Type: gosnmp.OctetString, Value: []byte("eth0")}
	applyIfPDU(entry, pdu)
	assert.Equal(t, "eth0", entry.name)
}

// A NUL, which Windows appends to ifDescr, or invalid UTF-8 must not reach the
// jsonb column.
func TestApplyIfPDU_DescrCleaned(t *testing.T) {
	entry := &ifData{}
	pdu := gosnmp.SnmpPDU{Name: oidIfDescr + ".1", Type: gosnmp.OctetString, Value: []byte("caf\xe9 0\x00")}
	applyIfPDU(entry, pdu)
	assert.Equal(t, "caf\uFFFD 0", entry.name)
}

func TestApplyIfPDU_OperStatus_Up(t *testing.T) {
	entry := &ifData{}
	pdu := gosnmp.SnmpPDU{Name: oidIfOperStatus + ".1", Type: gosnmp.Integer, Value: 1}
	applyIfPDU(entry, pdu)
	assert.Equal(t, "up", entry.status)
}

func TestApplyIfPDU_OperStatus_Down(t *testing.T) {
	entry := &ifData{}
	pdu := gosnmp.SnmpPDU{Name: oidIfOperStatus + ".1", Type: gosnmp.Integer, Value: 2}
	applyIfPDU(entry, pdu)
	assert.Equal(t, "down", entry.status)
}

func TestApplyIfPDU_Speed(t *testing.T) {
	entry := &ifData{}
	// 1 Gbps = 1_000_000_000 bps → 1000 Mbps
	pdu := gosnmp.SnmpPDU{Name: oidIfSpeed + ".1", Type: gosnmp.Gauge32, Value: uint(1_000_000_000)}
	applyIfPDU(entry, pdu)
	assert.Equal(t, uint(1000), entry.speed)
}

func TestApplyIfPDU_PhysAddr(t *testing.T) {
	entry := &ifData{}
	raw := []byte{0x00, 0x1a, 0x2b, 0x3c, 0x4d, 0x5e}
	pdu := gosnmp.SnmpPDU{Name: oidIfPhysAddr + ".1", Type: gosnmp.OctetString, Value: raw}
	applyIfPDU(entry, pdu)
	assert.Equal(t, "00:1a:2b:3c:4d:5e", entry.mac)
}

func TestApplyIfPDU_AdminStatus_Up(t *testing.T) {
	entry := &ifData{}
	pdu := gosnmp.SnmpPDU{Name: oidIfAdminStatus + ".1", Type: gosnmp.Integer, Value: 1}
	applyIfPDU(entry, pdu)
	assert.Equal(t, "up", entry.adminStatus)
}

func TestApplyIfPDU_AdminStatus_Down(t *testing.T) {
	entry := &ifData{}
	pdu := gosnmp.SnmpPDU{Name: oidIfAdminStatus + ".1", Type: gosnmp.Integer, Value: 2}
	applyIfPDU(entry, pdu)
	assert.Equal(t, "down", entry.adminStatus)
}

func TestApplyIfPDU_RxBytes(t *testing.T) {
	entry := &ifData{}
	pdu := gosnmp.SnmpPDU{Name: oidIfInOctets + ".1", Type: gosnmp.Counter32, Value: uint(1_000_000)}
	applyIfPDU(entry, pdu)
	assert.Equal(t, uint64(1_000_000), entry.rxBytes)
}

func TestApplyIfPDU_TxBytes(t *testing.T) {
	entry := &ifData{}
	pdu := gosnmp.SnmpPDU{Name: oidIfOutOctets + ".1", Type: gosnmp.Counter32, Value: uint(2_000_000)}
	applyIfPDU(entry, pdu)
	assert.Equal(t, uint64(2_000_000), entry.txBytes)
}

func TestApplyIfPDU_Unknown(t *testing.T) {
	entry := &ifData{}
	pdu := gosnmp.SnmpPDU{Name: ".9.9.9.9.1", Value: "whatever"}
	applyIfPDU(entry, pdu)
	// No field should be set.
	assert.Empty(t, entry.name)
	assert.Empty(t, entry.adminStatus)
	assert.Empty(t, entry.status)
	assert.Zero(t, entry.speed)
	assert.Empty(t, entry.mac)
	assert.Zero(t, entry.rxBytes)
	assert.Zero(t, entry.txBytes)
}

// ── parseIfPDUs ───────────────────────────────────────────────────────────────

func TestParseIfPDUs(t *testing.T) {
	vars := []gosnmp.SnmpPDU{
		{Name: oidIfDescr + ".1", Type: gosnmp.OctetString, Value: []byte("eth0")},
		{Name: oidIfOperStatus + ".1", Type: gosnmp.Integer, Value: 1},
		{Name: oidIfSpeed + ".1", Type: gosnmp.Gauge32, Value: uint(1_000_000_000)},
		{Name: oidIfPhysAddr + ".1", Type: gosnmp.OctetString, Value: []byte("\xaa\xbb\xcc\xdd\xee\xff")},
		{Name: oidIfDescr + ".2", Type: gosnmp.OctetString, Value: []byte("lo")},
		{Name: oidIfOperStatus + ".2", Type: gosnmp.Integer, Value: 1},
	}

	byIndex := parseIfPDUs(vars)
	require.Len(t, byIndex, 2)

	iface1 := byIndex[1]
	require.NotNil(t, iface1)
	assert.Equal(t, "eth0", iface1.name)
	assert.Equal(t, "up", iface1.status)
	assert.Equal(t, uint(1000), iface1.speed)
	assert.Equal(t, "aa:bb:cc:dd:ee:ff", iface1.mac)

	iface2 := byIndex[2]
	require.NotNil(t, iface2)
	assert.Equal(t, "lo", iface2.name)
	assert.Equal(t, "up", iface2.status)
}

func TestParseIfPDUs_ZeroIndexSkipped(t *testing.T) {
	// A PDU whose OID ends in a non-numeric segment should be skipped (index==0).
	vars := []gosnmp.SnmpPDU{
		{Name: ".1.3.6.1.2.1.2.2.1.2.abc", Value: "orphan"}, // non-numeric → index 0
		{Name: oidIfDescr + ".1", Type: gosnmp.OctetString, Value: []byte("eth0")},
	}
	byIndex := parseIfPDUs(vars)
	assert.Len(t, byIndex, 1)
	assert.NotNil(t, byIndex[1])
}

func TestParseIfPDUs_SkipsMissingInstances(t *testing.T) {
	vars := []gosnmp.SnmpPDU{
		{Name: oidIfDescr + ".1", Type: gosnmp.OctetString, Value: []byte("lo")},
		{Name: oidIfOperStatus + ".1", Type: gosnmp.NoSuchInstance},
		{Name: oidIfDescr + ".2", Type: gosnmp.NoSuchInstance},
		{Name: oidIfOperStatus + ".2", Type: gosnmp.NoSuchObject},
	}
	assert.Equal(t, map[int]*ifData{1: {name: "lo"}}, parseIfPDUs(vars))
}

// ── buildIfSlice ──────────────────────────────────────────────────────────────

func TestBuildIfSlice_Ordered(t *testing.T) {
	byIndex := map[int]*ifData{
		1: {
			name: "eth0", adminStatus: "up", status: "up",
			speed: 1000, mac: "aa:bb:cc:dd:ee:ff", rxBytes: 500, txBytes: 250,
		},
		10001: {name: "eth2", adminStatus: "up", status: "down", speed: 100},
	}

	ifaces := buildIfSlice(byIndex)
	require.Len(t, ifaces, 2)
	assert.Equal(t, "eth0", ifaces[0].Name)
	assert.Equal(t, "up", ifaces[0].AdminStatus)
	assert.Equal(t, "up", ifaces[0].Status)
	assert.Equal(t, uint64(500), ifaces[0].RxBytes)
	assert.Equal(t, uint64(250), ifaces[0].TxBytes)
	assert.Equal(t, "eth2", ifaces[1].Name)
	assert.Equal(t, "down", ifaces[1].Status)
}

func TestBuildIfSlice_Empty(t *testing.T) {
	ifaces := buildIfSlice(map[int]*ifData{})
	assert.Empty(t, ifaces)
}

// ── marshalInterfaces ─────────────────────────────────────────────────────────

func TestMarshalInterfaces_Empty(t *testing.T) {
	result := marshalInterfaces(nil)
	assert.Equal(t, db.JSONB("[]"), result)
}

func TestMarshalInterfaces_WithData(t *testing.T) {
	ifaces := []db.SNMPInterface{
		{Name: "eth0", Status: "up", Speed: 1000, MAC: "00:1a:2b:3c:4d:5e"},
	}

	result := marshalInterfaces(ifaces)
	require.NotEmpty(t, result)

	// Parse the returned JSON and verify structure.
	var parsed []map[string]interface{}
	err := json.Unmarshal([]byte(result), &parsed)
	require.NoError(t, err, "result must be valid JSON")
	require.Len(t, parsed, 1)

	entry := parsed[0]
	assert.Equal(t, "eth0", entry["name"])
	assert.Equal(t, "up", entry["status"])
	assert.Equal(t, float64(1000), entry["speed_mbps"])
	assert.Equal(t, "00:1a:2b:3c:4d:5e", entry["mac"])
}

func TestMarshalInterfaces_MultipleEntries(t *testing.T) {
	ifaces := []db.SNMPInterface{
		{Name: "eth0", Status: "up", Speed: 1000},
		{Name: "lo", Status: "up", Speed: 0},
	}

	result := marshalInterfaces(ifaces)

	var parsed []map[string]interface{}
	err := json.Unmarshal([]byte(result), &parsed)
	require.NoError(t, err)
	assert.Len(t, parsed, 2)
	assert.Equal(t, "eth0", parsed[0]["name"])
	assert.Equal(t, "lo", parsed[1]["name"])
}

// ── ifStatusString ────────────────────────────────────────────────────────────

func TestIfStatusString(t *testing.T) {
	cases := []struct {
		code     int64
		expected string
	}{
		{ifOperStatusUp, "up"},
		{ifOperStatusDown, "down"},
		{ifOperStatusTesting, "testing"},
		{ifOperStatusUnknown, "unknown"},
		{ifOperStatusDormant, "dormant"},
		{ifOperStatusNotPresent, "notPresent"},
		{ifOperStatusLowerLayerDown, "lowerLayerDown"},
		{99, "unknown"}, // default case
	}
	for _, tc := range cases {
		t.Run(tc.expected, func(t *testing.T) {
			assert.Equal(t, tc.expected, ifStatusString(tc.code))
		})
	}
}

func TestSNMPRunReportsSilentUDPListener(t *testing.T) {
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	raw, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	expectSNMPRead(mock)
	repo := db.NewSNMPRepository(&db.DB{DB: sqlx.NewDb(raw, "sqlmock")})
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	var outcomes []string
	ctx = WithRunChecks(ctx, func(kind string, _ int, outcome, _ string) {
		if kind == CheckSNMP {
			outcomes = append(outcomes, outcome)
		}
	})
	// Leave the loopback listener open without answering the request.
	require.NoError(t, NewSNMPEnricher(repo, slog.Default()).EnrichHost(ctx, SNMPTarget{
		HostID: uuid.New(), IP: "127.0.0.1", Port: listener.LocalAddr().(*net.UDPAddr).AddrPort().Port(),
	}))
	require.Equal(t, []string{checkAsked, checkNoReply}, outcomes)
	require.NoError(t, mock.ExpectationsWereMet())
}
