// Package enrichment provides post-scan host enrichment using SNMP.
package enrichment

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gosnmp/gosnmp"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	snmpPort          = 161
	snmpTimeout       = 5 * time.Second
	snmpCommunityStr  = "public"
	snmpMaxInterfaces = 64
	ifOIDsPerEntry    = 6  // columns fetched for each interface besides ifDescr
	snmpMaxOIDsPerGet = 60 // gosnmp hard limit per Get() call
	bitsPerMbps       = 1_000_000
	macAddrBytes      = 6
)

// Standard MIB-2 system OIDs.
const (
	oidSysDescr    = ".1.3.6.1.2.1.1.1.0"
	oidSysObjectID = ".1.3.6.1.2.1.1.2.0"
	oidSysUptime   = ".1.3.6.1.2.1.1.3.0"
	oidSysContact  = ".1.3.6.1.2.1.1.4.0"
	oidSysName     = ".1.3.6.1.2.1.1.5.0"
	oidSysLocation = ".1.3.6.1.2.1.1.6.0"
)

// Interface table OIDs (IF-MIB).
const (
	oidIfNumber      = ".1.3.6.1.2.1.2.1.0"
	oidIfDescr       = ".1.3.6.1.2.1.2.2.1.2"
	oidIfAdminStatus = ".1.3.6.1.2.1.2.2.1.7"
	oidIfOperStatus  = ".1.3.6.1.2.1.2.2.1.8"
	oidIfSpeed       = ".1.3.6.1.2.1.2.2.1.5"
	oidIfPhysAddr    = ".1.3.6.1.2.1.2.2.1.6"
	oidIfInOctets    = ".1.3.6.1.2.1.2.2.1.10"
	oidIfOutOctets   = ".1.3.6.1.2.1.2.2.1.16"
)

// IF-MIB ifOperStatus values (RFC 2863).
const (
	ifOperStatusUp             = 1
	ifOperStatusDown           = 2
	ifOperStatusTesting        = 3
	ifOperStatusUnknown        = 4
	ifOperStatusDormant        = 5
	ifOperStatusNotPresent     = 6
	ifOperStatusLowerLayerDown = 7
)

const (
	ifStatusUp      = "up"
	ifStatusDown    = "down"
	ifStatusUnknown = "unknown"
)

var systemOIDs = []string{
	oidSysDescr,
	oidSysObjectID,
	oidSysUptime,
	oidSysContact,
	oidSysName,
	oidSysLocation,
	oidIfNumber,
}

// sysOIDSetters maps system OIDs to functions that apply PDU values to HostSNMPData.
var sysOIDSetters = map[string]func(*db.HostSNMPData, gosnmp.SnmpPDU){
	oidSysDescr: func(d *db.HostSNMPData, v gosnmp.SnmpPDU) {
		if s, ok := v.Value.(string); ok && s != "" {
			d.SysDescr = &s
		}
	},
	oidSysObjectID: func(d *db.HostSNMPData, v gosnmp.SnmpPDU) {
		if s, ok := v.Value.(string); ok && s != "" {
			d.SysObjectID = &s
		}
	},
	oidSysName: func(d *db.HostSNMPData, v gosnmp.SnmpPDU) {
		if s, ok := v.Value.(string); ok && s != "" {
			d.SysName = &s
		}
	},
	oidSysLocation: func(d *db.HostSNMPData, v gosnmp.SnmpPDU) {
		if s, ok := v.Value.(string); ok && s != "" {
			d.SysLocation = &s
		}
	},
	oidSysContact: func(d *db.HostSNMPData, v gosnmp.SnmpPDU) {
		if s, ok := v.Value.(string); ok && s != "" {
			d.SysContact = &s
		}
	},
	oidSysUptime: func(d *db.HostSNMPData, v gosnmp.SnmpPDU) {
		n := gosnmp.ToBigInt(v.Value).Int64()
		d.SysUptime = &n
	},
	oidIfNumber: func(d *db.HostSNMPData, v gosnmp.SnmpPDU) {
		n := int(gosnmp.ToBigInt(v.Value).Int64())
		d.IfCount = &n
	},
}

// SNMPTarget groups the host details needed for SNMP enrichment.
type SNMPTarget struct {
	HostID    uuid.UUID
	IP        string
	Community string // overrides default "public" when non-empty
	Port      uint16 // zero uses UDP 161
}

// SNMPEnricher probes network devices via SNMP and persists results.
type SNMPEnricher struct {
	repo   *db.SNMPRepository
	logger *slog.Logger

	// mapIP changes the address each session is opened to. Tests set it to give
	// an agent on loopback another address; otherwise it is nil.
	mapIP func(ip string) string
}

// NewSNMPEnricher creates a new SNMPEnricher.
func NewSNMPEnricher(repo *db.SNMPRepository, logger *slog.Logger) *SNMPEnricher {
	return &SNMPEnricher{repo: repo, logger: logger}
}

// EnrichHost probes a single host via SNMPv2c and stores the results.
// Returns nil if the host does not respond (non-fatal), and when the answer is
// dropped because the host lost the address since it was looked up.
func (e *SNMPEnricher) EnrichHost(ctx context.Context, target SNMPTarget) error {
	port := target.Port
	if port == 0 {
		port = snmpPort
	}
	community := snmpCommunityStr
	if target.Community != "" {
		community = target.Community
	}

	address := target.IP
	if e.mapIP != nil {
		address = e.mapIP(address)
	}

	g := &gosnmp.GoSNMP{
		Context:            ctx,
		Target:             address,
		Port:               port,
		Community:          community,
		Version:            gosnmp.Version2c,
		Timeout:            snmpTimeout,
		Retries:            1,
		ExponentialTimeout: false,
		MaxOids:            gosnmp.MaxOids,
	}

	// Before connecting, so that a change of the address since is noticed.
	read, err := e.repo.BeginRead(ctx)
	if err != nil {
		return fmt.Errorf("snmp enrichment: %w", err)
	}
	if err := g.Connect(); err != nil {
		// Unreachable host is not an error we want to propagate.
		e.logger.Debug("snmp: connect failed", "ip", target.IP, "err", err)
		return nil
	}
	defer func() {
		if err := g.Conn.Close(); err != nil {
			e.logger.Debug("snmp: close error", "ip", target.IP, "err", err)
		}
	}()

	runCheck(ctx, CheckSNMP, 0, checkAsked, "")
	result, err := g.Get(systemOIDs)
	if err != nil {
		var timeout net.Error
		if stderrors.Is(err, context.DeadlineExceeded) || stderrors.As(err, &timeout) && timeout.Timeout() ||
			strings.HasPrefix(err.Error(), "request timeout (after ") {
			runCheck(ctx, CheckSNMP, 0, checkNoReply, "")
		}
		e.logger.Debug("snmp: get failed", "ip", target.IP, "err", err)
		return nil
	}

	data := parseSystemOIDs(result.Variables)
	runNameCheck(ctx, CheckSNMP, ptrStr(data.SysName))

	// Best effort: when the interfaces cannot be read, Interfaces stays nil and
	// the stored ones are kept.
	if ifaces := e.walkInterfaces(g, data); ifaces != nil {
		data.Interfaces = marshalInterfaces(ifaces)
	}

	data.HostID, data.Read = target.HostID, read

	saved, err := e.repo.UpsertSNMPData(ctx, target.IP, data)
	if err != nil {
		return fmt.Errorf("snmp enrichment: upsert failed for %s: %w", target.IP, err)
	}
	if !saved {
		e.logger.Info("snmp: answer dropped, the address changed hands or has a pending MAC conflict",
			"host_id", target.HostID, "ip", target.IP)
		return nil
	}

	e.logger.Info("snmp: enriched host", "ip", target.IP, "sys_name", ptrStr(data.SysName))
	return nil
}

// errIfLimitReached stops the ifDescr walk at snmpMaxInterfaces.
var errIfLimitReached = stderrors.New("interface limit reached")

// walkInterfaces reads the IF-MIB interface table. It walks ifDescr to find
// the interface indexes, which need not run from 1 to ifNumber, then fetches
// the other columns for the first snmpMaxInterfaces of them. It returns nil
// when the device has interfaces but none could be read.
func (e *SNMPEnricher) walkInterfaces(g *gosnmp.GoSNMP, data *db.HostSNMPData) []db.SNMPInterface {
	if data.IfCount == nil || *data.IfCount == 0 {
		return []db.SNMPInterface{}
	}

	vars := e.walkIfDescr(g, *data.IfCount)
	if len(vars) == 0 {
		return nil
	}
	indexes := make([]int, len(vars))
	for i, v := range vars {
		indexes[i] = indexFromOID(v.Name)
	}

	// gosnmp refuses more than snmpMaxOIDsPerGet OIDs in one Get.
	for batch := range slices.Chunk(buildIfOIDs(indexes), snmpMaxOIDsPerGet) {
		result, err := g.Get(batch)
		if err != nil {
			e.logger.Warn("snmp: interface batch failed", "ip", g.Target, "err", err)
			continue
		}
		if result.Error != gosnmp.NoError {
			e.logger.Warn("snmp: interface batch refused", "ip", g.Target, "status", result.Error.String())
			continue
		}
		vars = append(vars, result.Variables...)
	}

	return buildIfSlice(parseIfPDUs(vars))
}

// walkIfDescr returns the ifDescr of the first snmpMaxInterfaces interfaces.
// It uses GETNEXT, because some agents refuse GETBULK or send no reply as
// large as it asks for. A walk that ends early returns what it found. gosnmp
// reports no error when an SNMP error status ends the walk, so the count is
// compared with ifNumber.
func (e *SNMPEnricher) walkIfDescr(g *gosnmp.GoSNMP, ifNumber int) []gosnmp.SnmpPDU {
	vars := make([]gosnmp.SnmpPDU, 0, snmpMaxInterfaces)
	err := g.Walk(oidIfDescr, func(v gosnmp.SnmpPDU) error {
		if indexFromOID(v.Name) != 0 {
			vars = append(vars, v)
		}
		if len(vars) == snmpMaxInterfaces {
			return errIfLimitReached
		}
		return nil
	})
	if stderrors.Is(err, errIfLimitReached) {
		return vars
	}
	if err != nil || len(vars) < min(ifNumber, snmpMaxInterfaces) {
		e.logger.Warn("snmp: interface walk incomplete",
			"ip", g.Target, "found", len(vars), "if_number", ifNumber, "err", err)
	}
	return vars
}

// buildIfOIDs returns the OIDs of adminStatus, operStatus, speed, physAddr,
// inOctets and outOctets for each interface index.
func buildIfOIDs(indexes []int) []string {
	oids := make([]string, 0, len(indexes)*ifOIDsPerEntry)
	for _, i := range indexes {
		oids = append(oids,
			fmt.Sprintf("%s.%d", oidIfAdminStatus, i),
			fmt.Sprintf("%s.%d", oidIfOperStatus, i),
			fmt.Sprintf("%s.%d", oidIfSpeed, i),
			fmt.Sprintf("%s.%d", oidIfPhysAddr, i),
			fmt.Sprintf("%s.%d", oidIfInOctets, i),
			fmt.Sprintf("%s.%d", oidIfOutOctets, i),
		)
	}
	return oids
}

type ifData struct {
	name        string
	adminStatus string
	status      string
	speed       uint
	mac         string
	rxBytes     uint64
	txBytes     uint64
}

// parseIfPDUs groups SNMP variables by interface index. It skips variables
// without a value, such as noSuchInstance answers.
func parseIfPDUs(vars []gosnmp.SnmpPDU) map[int]*ifData {
	byIndex := make(map[int]*ifData)
	for _, v := range vars {
		if v.Value == nil {
			continue
		}
		idx := indexFromOID(v.Name)
		if idx == 0 {
			continue
		}
		if byIndex[idx] == nil {
			byIndex[idx] = &ifData{}
		}
		applyIfPDU(byIndex[idx], v)
	}
	return byIndex
}

func ifStatusString(code int64) string {
	switch code {
	case ifOperStatusUp:
		return ifStatusUp
	case ifOperStatusDown:
		return ifStatusDown
	case ifOperStatusTesting:
		return "testing"
	case ifOperStatusUnknown:
		return ifStatusUnknown
	case ifOperStatusDormant:
		return "dormant"
	case ifOperStatusNotPresent:
		return "notPresent"
	case ifOperStatusLowerLayerDown:
		return "lowerLayerDown"
	default:
		return ifStatusUnknown
	}
}

// applyIfPDU applies a single PDU value to the matching ifData field.
func applyIfPDU(entry *ifData, v gosnmp.SnmpPDU) {
	switch {
	case strings.HasPrefix(v.Name, oidIfDescr+"."):
		entry.name = snmpText(v.Value)
	case strings.HasPrefix(v.Name, oidIfAdminStatus+"."):
		entry.adminStatus = ifStatusString(gosnmp.ToBigInt(v.Value).Int64())
	case strings.HasPrefix(v.Name, oidIfOperStatus+"."):
		entry.status = ifStatusString(gosnmp.ToBigInt(v.Value).Int64())
	case strings.HasPrefix(v.Name, oidIfSpeed+"."):
		bps := gosnmp.ToBigInt(v.Value).Uint64()
		entry.speed = uint(bps / bitsPerMbps)
	case strings.HasPrefix(v.Name, oidIfPhysAddr+"."):
		entry.mac = formatMAC(v.Value)
	case strings.HasPrefix(v.Name, oidIfInOctets+"."):
		entry.rxBytes = gosnmp.ToBigInt(v.Value).Uint64()
	case strings.HasPrefix(v.Name, oidIfOutOctets+"."):
		entry.txBytes = gosnmp.ToBigInt(v.Value).Uint64()
	}
}

// buildIfSlice converts the byIndex map to a slice ordered by index.
func buildIfSlice(byIndex map[int]*ifData) []db.SNMPInterface {
	ifaces := make([]db.SNMPInterface, 0, len(byIndex))
	for _, i := range slices.Sorted(maps.Keys(byIndex)) {
		d := byIndex[i]
		ifaces = append(ifaces, db.SNMPInterface{
			Name:        d.name,
			AdminStatus: d.adminStatus,
			Status:      d.status,
			Speed:       d.speed,
			MAC:         d.mac,
			RxBytes:     d.rxBytes,
			TxBytes:     d.txBytes,
		})
	}
	return ifaces
}

// snmpText returns an OctetString value as text PostgreSQL accepts, without
// NUL and with invalid UTF-8 replaced. gosnmp decodes an OctetString as
// []byte.
func snmpText(value any) string {
	var s string
	switch v := value.(type) {
	case []byte:
		s = string(v)
	case string:
		s = v
	}
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
}

// parseSystemOIDs converts SNMP GET variables into HostSNMPData fields.
func parseSystemOIDs(vars []gosnmp.SnmpPDU) *db.HostSNMPData {
	d := &db.HostSNMPData{}
	for _, v := range vars {
		if setter, ok := sysOIDSetters[v.Name]; ok {
			if raw, ok := v.Value.([]byte); ok {
				v.Value = snmpText(raw)
			}
			setter(d, v)
		}
	}
	return d
}

// marshalInterfaces serializes interfaces to db.JSONB.
func marshalInterfaces(ifaces []db.SNMPInterface) db.JSONB {
	if len(ifaces) == 0 {
		return db.JSONB("[]")
	}
	b, err := json.Marshal(ifaces)
	if err != nil {
		return db.JSONB("[]")
	}
	return db.JSONB(b)
}

// indexFromOID extracts the trailing integer index from an OID string.
func indexFromOID(oid string) int {
	parts := strings.Split(oid, ".")
	if len(parts) == 0 {
		return 0
	}
	last := parts[len(parts)-1]
	var idx int
	if _, err := fmt.Sscanf(last, "%d", &idx); err != nil {
		return 0
	}
	return idx
}

// formatMAC converts an ifPhysAddress value to xx:xx:xx:xx:xx:xx format, or
// "" when it is not 6 bytes long.
func formatMAC(value any) string {
	var raw []byte
	switch v := value.(type) {
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	}
	if len(raw) != macAddrBytes {
		return ""
	}
	return net.HardwareAddr(raw).String()
}

// ptrStr safely dereferences a *string.
func ptrStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
