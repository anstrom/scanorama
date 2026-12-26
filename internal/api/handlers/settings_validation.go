package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

// Bounds of nmap's -T timing templates.
const (
	minNmapTiming = 0
	maxNmapTiming = 5
)

// settingRule returns an error describing what a setting's JSON value must be,
// or nil if the value is acceptable.
type settingRule func(value []byte) error

// settingRules holds the constraint of each setting. A key without one accepts
// any JSON value.
var settingRules = map[string]settingRule{
	"scan.default_timing":                 intBetween(minNmapTiming, maxNmapTiming),
	"scan.max_concurrent":                 intAtLeast(1),
	"discovery.ping_timeout_ms":           intAtLeast(1),
	"discovery.methods":                   listOf(isDiscoveryMethod, db.DiscoveryMethods),
	services.SettingAutoEnrichNewHosts:    boolean,
	services.SettingAutoScanNewHosts:      boolean,
	services.SettingAutoScanMaxHosts:      intAtLeast(0),
	"retention.auto_purge_days":           intAtLeast(0),
	"retention.max_scan_history":          intAtLeast(0),
	"notifications.scan_complete":         boolean,
	"notifications.host_down":             boolean,
	"notifications.new_host":              boolean,
	"identity.rank_order":                 listOf(isIdentitySource, services.DefaultIdentityRankOrder),
	"smartscan.os_detection.ports":        portList,
	"smartscan.identity_enrichment.ports": portList,
	"smartscan.refresh.ports":             portList,
	"smartscan.top_ports_limit":           intAtLeast(0),
	services.SettingAutoFullTCP:           boolean,
	services.SettingFullTCPMaxMsPerPort:   intAtLeast(0),
	services.SettingFullTCPMinSamplePorts: intAtLeast(0),
	services.SettingFullTCPCooldownDays:   intBetween(0, services.MaxFullTCPCooldownDays),
}

// validateSetting checks valueJSON against the rule for key.
func validateSetting(key, valueJSON string) error {
	rule, ok := settingRules[key]
	if !ok {
		return nil
	}
	if err := rule([]byte(valueJSON)); err != nil {
		return fmt.Errorf("%s %w", key, err)
	}
	return nil
}

// decodeAs decodes value as a T, reporting false for null or any other type.
func decodeAs[T any](value []byte) (T, bool) {
	var v *T
	if err := json.Unmarshal(value, &v); err != nil || v == nil {
		var zero T
		return zero, false
	}
	return *v, true
}

func intBetween(lowest, highest int) settingRule {
	return func(value []byte) error {
		if n, ok := decodeAs[int](value); !ok || n < lowest || n > highest {
			return fmt.Errorf("must be a whole number from %d to %d", lowest, highest)
		}
		return nil
	}
}

func intAtLeast(lowest int) settingRule {
	return func(value []byte) error {
		if n, ok := decodeAs[int](value); !ok || n < lowest {
			return fmt.Errorf("must be a whole number of at least %d", lowest)
		}
		return nil
	}
}

func boolean(value []byte) error {
	if _, ok := decodeAs[bool](value); !ok {
		return fmt.Errorf("must be true or false")
	}
	return nil
}

// listOf accepts a non-empty string array whose every item is valid.
func listOf(valid func(string) bool, allowed []string) settingRule {
	return func(value []byte) error {
		items, ok := decodeAs[[]string](value)
		if !ok || len(items) == 0 || slices.ContainsFunc(items, func(s string) bool { return !valid(s) }) {
			return fmt.Errorf("must be a non-empty list of: %s", strings.Join(allowed, ", "))
		}
		return nil
	}
}

func isDiscoveryMethod(method string) bool {
	_, ok := db.NormalizeDiscoveryMethod(method)
	return ok
}

func isIdentitySource(source string) bool {
	return slices.Contains(services.DefaultIdentityRankOrder, source)
}

// portList accepts a JSON string holding at least one valid port or range.
func portList(value []byte) error {
	const msg = `must be a non-empty port list such as "22,80,1000-2000"`
	spec, ok := decodeAs[string](value)
	if !ok || spec == "" {
		return errors.New(msg)
	}
	if err := services.ParsePortSpec(spec); err != nil {
		return fmt.Errorf("%s: %w", msg, err)
	}
	return nil
}
