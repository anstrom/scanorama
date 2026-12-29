package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/services"
)

// settingRule returns an error describing what a setting's JSON value must be,
// or nil if the value is acceptable.
type settingRule func(value []byte) error

// settingRules holds the constraint of each setting. A key without one accepts
// any JSON value.
var settingRules = map[string]settingRule{
	services.SettingAutoEnrichNewHosts:    boolean,
	services.SettingAutoScanNewHosts:      boolean,
	services.SettingAutoScanMaxHosts:      nonNegativeInt,
	services.SettingAutoPurgeDays:         nonNegativeInt,
	services.SettingMaxScanHistory:        nonNegativeInt,
	services.SettingIdentityRankOrder:     identityRankOrder,
	"smartscan.os_detection.ports":        portList,
	"smartscan.identity_enrichment.ports": portList,
	"smartscan.refresh.ports":             portList,
	"smartscan.top_ports_limit":           nonNegativeInt,
	services.SettingAutoFullTCP:           boolean,
	services.SettingFullTCPMaxMsPerPort:   nonNegativeInt,
	services.SettingFullTCPMinSamplePorts: intBetween(0, services.MaxFullTCPMinSamplePorts),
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

func nonNegativeInt(value []byte) error {
	if n, ok := decodeAs[int](value); !ok || n < 0 {
		return errors.New("must be a whole number of at least 0")
	}
	return nil
}

func boolean(value []byte) error {
	if _, ok := decodeAs[bool](value); !ok {
		return fmt.Errorf("must be true or false")
	}
	return nil
}

// identityRankOrder accepts a non-empty list of name sources, each at most once.
func identityRankOrder(value []byte) error {
	allowed := services.DefaultIdentityRankOrder
	unknown := func(source string) bool { return !slices.Contains(allowed, source) }
	items, ok := decodeAs[[]string](value)
	if !ok || len(items) == 0 || slices.ContainsFunc(items, unknown) {
		return fmt.Errorf("must be a non-empty list of: %s", strings.Join(allowed, ", "))
	}
	for i, source := range items {
		if slices.Contains(items[:i], source) {
			return fmt.Errorf("must list %s only once", source)
		}
	}
	return nil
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
