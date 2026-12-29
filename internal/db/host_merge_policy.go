package db

import (
	"database/sql"
	"slices"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
)

// The rules of a host merge. planMerge decides, from the two records as they
// are locked, which one each part of the merged host comes from. It writes
// nothing, so a preview (#1743) can read a pair with mergeRecordSQL and show
// the plan. repository_host_merge.go carries the plan out.
//
// The merged host keeps the target's ID, and the target's value wherever a rule
// below does not say otherwise.
//
// Address (planMergeAddress):
//   - A source that was vacated has no address to give: another host has it.
//   - A target that was vacated takes the address of a source that was not,
//     whatever the status and the times of the two.
//   - When both hold an address the target keeps its own, unless it is not up
//     and the source is up and was seen later. A tie or a missing time does not
//     show that the source is the newer record.
//   - The status, the misses, the floating flag and the pending MAC conflicts
//     are about an address, and go with it.
//   - The address the merged host does not keep is retired for the evidence
//     seen there, if one of the records still held it.
//
// MAC:
//   - The target's MAC stays, and the source's becomes one of its former ones.
//     A target without one takes the source's. The MAC takes its mac_source
//     along; the vendor stays with a target that has one.
//   - The MAC at a floating address is that of the node behind it. If the
//     target takes an address and either record floats, it takes the source's
//     MAC and vendor too, even if the source has none.
//   - A target that stops floating forgets its former MACs, which were those of
//     other nodes.
//
// Fields that one record supplies whole (planMergeFields):
//   - Hostname, OS and device type: a value a user typed or confirmed beats one
//     that was detected, whichever record has it. Of two detected values the one
//     that says more wins (see osClaim and deviceTypeClaim). On a tie, also
//     between two users' values, the target's stays.
//   - Hardware form and legacy product answers: the target's if it has one,
//     else the source's. A live hardware decision replaces the legacy answer
//     after the decisions have moved under both locks.
//   - Custom name, vendor and mDNS values: the target's unless it is missing.
//   - A name without a visible character is missing. A host left with only such
//     names has none.
//
// The plan is not the whole merge: the statements that store the merged host also
// settle some values. See mergeHostSQL for those of the hosts row, among them
// the ports of the last scan and the latest response time,
// mergeHostChildTables for rows that collide, mergeHostHistoryAndMACs for the
// address history, updateMergedAddresses for MAC conflicts and mergeHostIdentity
// for product evidence and reviews.

// mergeSide is the record that a value of the merged host comes from. The zero
// value is neither, which stores NULL.
type mergeSide string

const (
	mergeNeither mergeSide = ""
	mergeTarget  mergeSide = "target"
	mergeSource  mergeSide = "source"
)

// mergeRecord is what the rules read of one of the two hosts. mergeRecordSQL
// says what the record holds, and the rules what follows from it.
type mergeRecord struct {
	ID        uuid.UUID      `db:"id"`
	IP        string         `db:"host"`
	IPVacated bool           `db:"ip_vacated"`
	MAC       sql.NullString `db:"mac_address"`
	Status    string         `db:"status"`
	LastSeen  sql.NullTime   `db:"last_seen"`
	IsVIP     bool           `db:"is_vip"`
	Tags      pq.StringArray `db:"tags"`

	HasHostname    bool   `db:"has_hostname"` // with a visible character
	HostnameSource string `db:"hostname_source"`
	HasCustomName  bool   `db:"has_custom_name"` // with a visible character

	OSSource     string `db:"os_source"`
	HasOSFamily  bool   `db:"has_os_family"`
	HasOSName    bool   `db:"has_os_name"`
	HasOSVersion bool   `db:"has_os_version"`
	HasOSDetails bool   `db:"has_os_details"`

	DeviceType            string `db:"device_type"`
	DeviceTypeSource      string `db:"device_type_source"`
	HasDeviceTypeEvidence bool   `db:"has_device_type_evidence"`

	HasProductAnswer  bool `db:"has_product_answer"`
	HasHardwareAnswer bool `db:"has_hardware_answer"`
	HasVendor         bool `db:"has_vendor"`
	HasMDNSName       bool `db:"has_mdns_name"`
	HasMDNSModel      bool `db:"has_mdns_model"`
	HasMDNSOSXVersion bool `db:"has_mdns_osxvers"`
}

// mergeRecordSQL reads the mergeRecords of the hosts $1 and $2.
var mergeRecordSQL = `
		SELECT id, host(ip_address), ip_vacated, mac_address::text, status, last_seen, is_vip, tags,
			COALESCE(hostname ~ ` + pq.QuoteLiteral(visibleNamePattern) + `, FALSE) AS has_hostname,
			COALESCE(hostname_source, '') AS hostname_source,
			COALESCE(custom_name ~ ` + pq.QuoteLiteral(visibleNamePattern) + `, FALSE) AS has_custom_name,
			COALESCE(os_source, '') AS os_source,
			COALESCE(os_family <> '', FALSE) AS has_os_family,
			COALESCE(os_name <> '', FALSE) AS has_os_name,
			COALESCE(os_version <> '', FALSE) AS has_os_version,
			COALESCE(os_details NOT IN ('{}', '[]', 'null'), FALSE) AS has_os_details,
			COALESCE(device_type, '') AS device_type,
			COALESCE(device_type_source, '') AS device_type_source,
			COALESCE(device_type_evidence NOT IN ('[]', '{}', 'null'), FALSE) AS has_device_type_evidence,
			product_confirmation_status IS NOT NULL AS has_product_answer,
			hardware_override IS NOT NULL AS has_hardware_answer,
			COALESCE(vendor <> '', FALSE) AS has_vendor,
			COALESCE(mdns_name <> '', FALSE) AS has_mdns_name,
			COALESCE(mdns_model <> '', FALSE) AS has_mdns_model,
			COALESCE(mdns_osxvers <> '', FALSE) AS has_mdns_osxvers
		FROM hosts
		WHERE id IN ($1, $2)`

func (r *mergeRecord) hasMAC() bool { return r.MAC.Valid && r.MAC.String != "" }

// mergePlan is everything a merge decides.
type mergePlan struct {
	address mergeAddressPlan
	fields  mergeFieldPlan
	tags    []string
}

// planMerge applies the rules above. It refuses a merge that would leave the
// host with tags outside the limits.
func planMerge(target, source *mergeRecord) (mergePlan, error) {
	// The exact list that will be stored.
	tags := NormalizeHostTags(slices.Concat(target.Tags, source.Tags))
	if err := checkHostTagLimits(nil, tags, false); err != nil {
		return mergePlan{}, err
	}
	slices.Sort(tags)
	return mergePlan{
		address: planMergeAddress(target, source),
		fields:  planMergeFields(target, source),
		tags:    tags,
	}, nil
}

type mergeAddressPlan struct {
	// from is the record whose address the merged host has, together with the
	// status, the misses, the floating flag and the MAC conflicts there.
	from mergeSide
	// mac and vendor are the records that supply those.
	mac, vendor mergeSide
	// retireSource says that nothing holds the source's address after the merge
	// though the source did before. The target's address is retired by the
	// trigger on hosts when the target leaves it (097).
	retireSource bool
	// forgetTargetMACs says that the target stops floating.
	forgetTargetMACs bool
}

func (p mergeAddressPlan) adoptsSource() bool { return p.from == mergeSource }

func planMergeAddress(target, source *mergeRecord) mergeAddressPlan {
	plan := mergeAddressPlan{
		from:   mergeTarget,
		mac:    targetElseSource(target.hasMAC()),
		vendor: targetElseSource(target.HasVendor),
	}
	if !adoptsAddress(target, source) {
		plan.retireSource = !source.IPVacated
		return plan
	}
	plan.from = mergeSource
	if target.IsVIP || source.IsVIP {
		plan.mac, plan.vendor = mergeSource, mergeSource
	}
	plan.forgetTargetMACs = target.IsVIP && !source.IsVIP
	return plan
}

// adoptsAddress says whether the target takes the source's address.
func adoptsAddress(target, source *mergeRecord) bool {
	if source.IPVacated {
		return false
	}
	if target.IPVacated {
		return true
	}
	return target.Status != HostStatusUp && source.Status == HostStatusUp &&
		target.LastSeen.Valid && source.LastSeen.Valid && source.LastSeen.Time.After(target.LastSeen.Time)
}

// mergeFieldPlan names the record that supplies each field, or group of fields
// that only make sense together.
type mergeFieldPlan struct {
	hostname, customName, os, deviceType, hardware, product mergeSide
	mdnsName, mdnsModel, mdnsOSXVersion                     mergeSide
}

func planMergeFields(target, source *mergeRecord) mergeFieldPlan {
	return mergeFieldPlan{
		hostname:       strongerName(target.hostnameClaim(), source.hostnameClaim()),
		customName:     strongerName(target.customNameClaim(), source.customNameClaim()),
		os:             strongerClaim(target.osClaim(), source.osClaim()),
		deviceType:     strongerClaim(target.deviceTypeClaim(), source.deviceTypeClaim()),
		hardware:       targetElseSource(target.HasHardwareAnswer),
		product:        targetElseSource(target.HasProductAnswer),
		mdnsName:       targetElseSource(target.HasMDNSName),
		mdnsModel:      targetElseSource(target.HasMDNSModel),
		mdnsOSXVersion: targetElseSource(target.HasMDNSOSXVersion),
	}
}

// targetElseSource keeps the target's value if it has one, and otherwise takes what
// the source has, if anything.
func targetElseSource(targetHasOne bool) mergeSide {
	if targetHasOne {
		return mergeTarget
	}
	return mergeSource
}

// mergeClaim is how much a record's value for a field weighs.
type mergeClaim struct {
	byUser bool // a user typed or confirmed it
	detail int  // how much it says, 0 for nothing
}

// strongerClaim takes the source's value when only the source's was set by a
// user, or when neither was and the source's says more.
func strongerClaim(target, source mergeClaim) mergeSide {
	if !target.byUser && (source.byUser || source.detail > target.detail) {
		return mergeSource
	}
	return mergeTarget
}

func strongerName(target, source mergeClaim) mergeSide {
	if target.detail == 0 && source.detail == 0 {
		return mergeNeither
	}
	return strongerClaim(target, source)
}

// detailLevel returns how much a value says: the place from the end of the first level
// that it reaches, 0 for none.
func detailLevel(levels ...bool) int {
	if i := slices.Index(levels, true); i >= 0 {
		return len(levels) - i
	}
	return 0
}

// A source without a name says nothing.
func (r *mergeRecord) hostnameClaim() mergeClaim {
	return mergeClaim{
		byUser: r.HasHostname && r.HostnameSource == HostnameSourceManual,
		detail: detailLevel(r.HasHostname),
	}
}

func (r *mergeRecord) customNameClaim() mergeClaim {
	return mergeClaim{detail: detailLevel(r.HasCustomName)}
}

func (r *mergeRecord) osClaim() mergeClaim {
	return mergeClaim{
		byUser: r.OSSource == osSourceManual || r.OSSource == osSourceConfirmed,
		// nmap can match a name without a class, which gives no family.
		detail: detailLevel(r.HasOSFamily, r.HasOSName, r.HasOSVersion, r.HasOSDetails),
	}
}

func (r *mergeRecord) deviceTypeClaim() mergeClaim {
	unknown := r.DeviceType == string(devicetype.Unknown)
	return mergeClaim{
		byUser: r.DeviceTypeSource == DeviceTypeSourceManual || r.DeviceTypeSource == DeviceTypeSourceConfirmed,
		detail: detailLevel(r.DeviceType != "" && !unknown, unknown && r.HasDeviceTypeEvidence, unknown),
	}
}
