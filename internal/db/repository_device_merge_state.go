package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// DeviceMergePreview describes a merge of Source into Target. Result holds
// the target's settings after the merge; a merge is refused while Conflicts
// names any setting group. Addresses are the source's current addresses, and
// they move to the target with MACs and Names. EvidenceVersion is the
// SHA-256 of everything else shown here except Result and Conflicts, which
// follow from it.
type DeviceMergePreview struct {
	SharedMACs            []string `json:"shared_macs"`
	PendingMACComparisons int      `json:"pending_mac_comparisons"`
	pendingIDs            []string
	EvidenceVersion       string                 `json:"evidence_version"`
	Source                DeviceMergeDevice      `json:"source"`
	Target                DeviceMergeDevice      `json:"target"`
	Result                DeviceSettings         `json:"result"`
	Conflicts             []string               `json:"conflicts"`
	TargetAddresses       []DeviceMergeAddress   `json:"target_addresses"`
	Addresses             []DeviceMergeAddress   `json:"addresses"`
	MACs                  []string               `json:"macs"`
	Names                 []DeviceMergeKnownName `json:"names"`
}

// DeviceMergeDevice is one side of a merge as shown for review.
type DeviceMergeDevice struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	DeviceSettings
}

// DeviceSettings are the operator-maintained fields a merge combines.
type DeviceSettings struct {
	Notes *string  `json:"notes,omitempty"`
	Tags  []string `json:"tags"`
	//nolint:lll // Swagger enum list
	ManualDeviceType       *string `json:"manual_device_type,omitempty" enums:"router,switch,access_point,firewall,server,workstation,laptop,hypervisor,nas,printer,camera,phone,tablet,tv_media,appliance,climate,energy,iot,smart_home,game_console,voip,unknown"`
	ManualDeviceTypeReason *string `json:"manual_device_type_reason,omitempty"`
	//nolint:lll // Swagger enum list
	ManualOSFamily  *string `json:"manual_os_family,omitempty" enums:"Linux,Windows,macOS,iOS,Android,BSD,Embedded,Other"`
	ManualOSName    *string `json:"manual_os_name,omitempty"`
	ManualOSVersion *string `json:"manual_os_version,omitempty"`
	ManualOSReason  *string `json:"manual_os_reason,omitempty"`
}

// DeviceMergeAddress is a current address on either device.
// StoredIP is set only for a legacy prefix, which blocks the merge until
// reviewed. AssignmentID is the open assignment at review time.
type DeviceMergeAddress struct {
	IdentityRevision int64      `json:"identity_revision"`
	HostID           uuid.UUID  `json:"host_id"`
	IPAddress        string     `json:"ip_address"`
	StoredIP         string     `json:"stored_ip,omitempty"`
	MACAddress       *string    `json:"mac_address,omitempty"`
	AssignmentID     *uuid.UUID `json:"assignment_id,omitempty"`
}

// DeviceMergeKnownName is a source name record that moves to the target.
type DeviceMergeKnownName struct {
	Name   string `json:"name"`
	Source string `json:"source" enums:"mdns,dns,snmp,netbios,user"`
}

// loadDeviceMerge reads both devices and what moves. Times such as last seen
// are left out so that routine sightings do not make a review stale.
func loadDeviceMerge(ctx context.Context, tx *sqlx.Tx, source, target uuid.UUID) (*DeviceMergePreview, error) {
	p := &DeviceMergePreview{}
	var err error
	if p.Source, err = loadMergeDevice(ctx, tx, source); err != nil {
		return nil, err
	}
	if p.Target, err = loadMergeDevice(ctx, tx, target); err != nil {
		return nil, err
	}
	if p.Addresses, err = loadMergeAddresses(ctx, tx, source); err != nil {
		return nil, err
	}
	if p.TargetAddresses, err = loadMergeAddresses(ctx, tx, target); err != nil {
		return nil, err
	}
	if p.MACs, err = loadMergeMACs(ctx, tx, source); err != nil {
		return nil, err
	}
	if p.Names, err = loadMergeNames(ctx, tx, source); err != nil {
		return nil, err
	}
	if err := p.loadWarnings(ctx, tx); err != nil {
		return nil, err
	}
	p.Result, p.Conflicts = combineDeviceSettings(p.Source.DeviceSettings, p.Target.DeviceSettings)
	if p.EvidenceVersion, err = p.version(); err != nil {
		return nil, err
	}
	return p, nil
}

func loadMergeDevice(ctx context.Context, tx *sqlx.Tx, id uuid.UUID) (DeviceMergeDevice, error) {
	d := &Device{}
	err := tx.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices d WHERE d.id = $1`, id).
		Scan(d.scanTargets()...)
	if errors.Is(err, sql.ErrNoRows) {
		return DeviceMergeDevice{}, apierrors.ErrNotFoundWithID("device", id.String())
	}
	if err != nil {
		return DeviceMergeDevice{}, sanitizeDBError("read merged device", err)
	}
	if d.MergedIntoDeviceID != nil {
		return DeviceMergeDevice{}, apierrors.ErrConflictWithReason("device",
			fmt.Sprintf("device %s was merged into another device", id))
	}
	if strings.TrimSpace(d.Name) == "" {
		return DeviceMergeDevice{}, apierrors.ErrConflictWithReason("device", "name both devices before merging")
	}
	tags := d.Tags
	if tags == nil {
		tags = make([]string, 0)
	}
	return DeviceMergeDevice{ID: d.ID, Name: d.Name, DeviceSettings: DeviceSettings{
		Notes: d.Notes, Tags: tags,
		ManualDeviceType: d.ManualDeviceType, ManualDeviceTypeReason: d.ManualDeviceTypeReason,
		ManualOSFamily: d.ManualOSFamily, ManualOSName: d.ManualOSName,
		ManualOSVersion: d.ManualOSVersion, ManualOSReason: d.ManualOSReason,
	}}, nil
}

func loadMergeAddresses(ctx context.Context, tx *sqlx.Tx, source uuid.UUID) ([]DeviceMergeAddress, error) {
	const query = `SELECT h.id, host(h.ip_address),
 COALESCE((SELECT revision FROM host_address_revisions WHERE host_id=h.id),0),
		CASE WHEN masklen(h.ip_address) = CASE family(h.ip_address) WHEN 4 THEN 32 ELSE 128 END
			THEN '' ELSE h.ip_address::text END,
		h.mac_address::text,
		(SELECT a.id FROM device_address_assignments a
			WHERE a.host_id=h.id AND a.device_id=h.device_id AND a.ended_at IS NULL)
		FROM hosts h WHERE h.device_id=$1 AND h.retired_at IS NULL
		ORDER BY h.ip_address, h.id`
	rows, err := tx.QueryContext(ctx, query, source)
	if err != nil {
		return nil, sanitizeDBError("read merged addresses", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]DeviceMergeAddress, 0)
	for rows.Next() {
		var a DeviceMergeAddress
		var mac sql.NullString
		var assignment uuid.NullUUID
		if err := rows.Scan(&a.HostID, &a.IPAddress, &a.IdentityRevision, &a.StoredIP, &mac, &assignment); err != nil {
			return nil, sanitizeDBError("read merged address", err)
		}
		if mac.Valid {
			a.MACAddress = &mac.String
		}
		if assignment.Valid {
			a.AssignmentID = &assignment.UUID
		}
		out = append(out, a)
	}
	return out, sanitizeDBError("read merged addresses", rows.Err())
}

func loadMergeMACs(ctx context.Context, tx *sqlx.Tx, source uuid.UUID) ([]string, error) {
	out := make([]string, 0)
	const query = `SELECT mac_address::text FROM device_known_macs WHERE device_id=$1 ORDER BY mac_address`
	if err := tx.SelectContext(ctx, &out, query, source); err != nil {
		return nil, sanitizeDBError("read merged MACs", err)
	}
	return out, nil
}

func loadMergeNames(ctx context.Context, tx *sqlx.Tx, source uuid.UUID) ([]DeviceMergeKnownName, error) {
	const query = `SELECT name, source FROM device_known_names WHERE device_id=$1 ORDER BY source, name`
	rows, err := tx.QueryContext(ctx, query, source)
	if err != nil {
		return nil, sanitizeDBError("read merged names", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]DeviceMergeKnownName, 0)
	for rows.Next() {
		var n DeviceMergeKnownName
		if err := rows.Scan(&n.Name, &n.Source); err != nil {
			return nil, sanitizeDBError("read merged name", err)
		}
		out = append(out, n)
	}
	return out, sanitizeDBError("read merged names", rows.Err())
}

// version hashes the reviewed state. Struct fields marshal in declaration
// order and every list is read in a fixed order, so equal states give equal
// versions. Result and Conflicts derive from the hashed settings.
func (p *DeviceMergePreview) version() (string, error) {
	basis, err := json.Marshal(struct {
		SharedMACs      []string
		PendingIDs      []string
		Source          DeviceMergeDevice      `json:"source"`
		Target          DeviceMergeDevice      `json:"target"`
		TargetAddresses []DeviceMergeAddress   `json:"target_addresses"`
		Addresses       []DeviceMergeAddress   `json:"addresses"`
		MACs            []string               `json:"macs"`
		Names           []DeviceMergeKnownName `json:"names"`
	}{p.SharedMACs, p.pendingIDs, p.Source, p.Target, p.TargetAddresses, p.Addresses, p.MACs, p.Names})
	if err != nil {
		return "", fmt.Errorf("encode device merge evidence: %w", err)
	}
	sum := sha256.Sum256(append([]byte("scanorama:device-merge:v1\x00"), basis...))
	return hex.EncodeToString(sum[:]), nil
}

// Only current comparisons become stale when their address moves.
// Bind the IDs as well as the displayed count so replacing one pending
// comparison with another invalidates the review even when totals match.
func (p *DeviceMergePreview) loadWarnings(ctx context.Context, tx *sqlx.Tx) error {
	p.SharedMACs = make([]string, 0)
	// Filter before grouping discovery history, even for a single moving MAC.
	const shared = `SELECT DISTINCT observed_mac::text FROM shared_discovery_macs
 WHERE observed_mac = ANY(ARRAY(SELECT mac::macaddr FROM (` + mergeMACsSQL + `) moving))
 ORDER BY 1`
	if err := tx.SelectContext(ctx, &p.SharedMACs, shared, p.Source.ID); err != nil {
		return sanitizeDBError("read shared merge MACs", err)
	}
	const pending = `SELECT c.id::text FROM hosts h
 JOIN host_address_candidates c ON c.host_id=h.id
 LEFT JOIN host_address_revisions r ON r.host_id=h.id
 WHERE h.device_id=$1 AND h.retired_at IS NULL AND c.incumbent_device_id=h.device_id
 AND c.incumbent_revision=COALESCE(r.revision,0)
 AND discovery_candidate_mac(c.incumbent_evidence)=h.mac_address
 AND discovery_candidate_mac(c.candidate_evidence)<>h.mac_address
 AND NOT EXISTS (SELECT 1 FROM host_address_decisions d WHERE d.host_id=h.id
     AND (d.candidate_id=c.id OR d.evidence_key=c.evidence_key))
 AND (SELECT bool_and(o.observed_ip IS NULL OR o.observed_ip=h.ip_address)
     FROM host_address_candidate_observations o WHERE o.host_id=h.id AND o.candidate_id=c.id
     AND ` + reviewableReportTime + `)
 ORDER BY c.id`
	if err := tx.SelectContext(ctx, &p.pendingIDs, pending, p.Source.ID); err != nil {
		return sanitizeDBError("read pending merge comparisons", err)
	}
	p.PendingMACComparisons = len(p.pendingIDs)
	return nil
}
