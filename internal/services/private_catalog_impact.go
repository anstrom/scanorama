package services

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/devicetype"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/products"
)

func privateRuleChanges(before, after []products.LocalRule) []PrivateCatalogRuleChange {
	changes := make(map[string]PrivateCatalogRuleChange)
	for _, rule := range before {
		changes[rule.ID] = PrivateCatalogRuleChange{ID: rule.ID, Before: &rule}
	}
	for _, rule := range after {
		change := changes[rule.ID]
		change.ID, change.After = rule.ID, &rule
		changes[rule.ID] = change
	}
	result := make([]PrivateCatalogRuleChange, 0)
	for _, id := range slices.Sorted(maps.Keys(changes)) {
		change := changes[id]
		if !samePrivateRule(change.Before, change.After) {
			result = append(result, change)
		}
	}
	return result
}

func samePrivateRule(a, b *products.LocalRule) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.ID != b.ID || a.YAML != b.YAML || a.Disabled != b.Disabled {
		return false
	}
	if a.Override == nil || b.Override == nil {
		return a.Override == b.Override
	}
	return *a.Override == *b.Override
}

func (s *PrivateCatalogService) previewImpact(
	ctx context.Context, target uuid.UUID, before, after *products.Catalog,
) (PrivateCatalogImpact, *PrivateCatalogTarget, error) {
	ids, err := s.hosts.ListHostIDs(ctx, nil, 0)
	if err != nil {
		return PrivateCatalogImpact{}, nil, privateInventoryError(ctx, "list stored hosts")
	}
	var impact PrivateCatalogImpact
	var targetImpact *PrivateCatalogTarget
	for _, id := range ids {
		sig, source, err := s.hosts.LoadDeviceTypeSignals(ctx, id)
		if scanerrors.IsNotFound(err) {
			continue // The host was deleted after the ID list was read.
		}
		if err != nil {
			return PrivateCatalogImpact{}, nil, privateInventoryError(ctx, "load stored host signals")
		}
		signals, err := EnrichProductSignals(ctx, id, &sig, s.banners)
		if err != nil {
			return PrivateCatalogImpact{}, nil, privateInventoryError(ctx, "load stored product evidence")
		}
		oldMatch, newMatch := privateProductDecision(before, signals), privateProductDecision(after, signals)
		manual := source == string(devicetype.SourceManual)
		impact.record(!samePrivateMatch(oldMatch, newMatch), id != target, manual)
		if id == target {
			targetImpact = &PrivateCatalogTarget{HostID: id, Before: oldMatch, After: newMatch, Manual: manual}
		}
	}
	if target != uuid.Nil && targetImpact == nil {
		return PrivateCatalogImpact{}, nil, scanerrors.ErrNotFoundWithID("host", target.String())
	}
	return impact, targetImpact, nil
}

func (i *PrivateCatalogImpact) record(changed, unrelated, manual bool) {
	i.Evaluated++
	if !changed {
		return
	}
	i.Affected++
	if unrelated {
		i.UnrelatedAffected++
	}
	if manual {
		i.ManualAffected++
	}
}

func privateInventoryError(ctx context.Context, operation string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Repository errors may contain unrelated host identifiers.
	return fmt.Errorf("%s for private catalog preview failed; retry the preview", operation)
}

// Lookup evaluates one host against the effective catalog using stored data.
func (s *PrivateCatalogService) Lookup(ctx context.Context, hostID uuid.UUID) (PrivateCatalogLookup, error) {
	if hostID == uuid.Nil {
		return PrivateCatalogLookup{}, errors.New("a host ID is required for product lookup")
	}
	snapshot := s.store.Snapshot()
	signal, source, err := s.hosts.LoadDeviceTypeSignals(ctx, hostID)
	if err != nil {
		if scanerrors.IsNotFound(err) {
			return PrivateCatalogLookup{}, scanerrors.ErrNotFoundWithID("host", hostID.String())
		}
		return PrivateCatalogLookup{}, privateLookupError(ctx)
	}
	signals, err := EnrichProductSignals(ctx, hostID, &signal, s.banners)
	if err != nil {
		return PrivateCatalogLookup{}, privateLookupError(ctx)
	}
	summary := snapshot.Catalog.MatchSummary(signals)
	platforms := make([]string, 0, len(summary.Platforms))
	for _, match := range summary.Platforms {
		platforms = append(platforms, match.ID)
	}
	return PrivateCatalogLookup{
		Revision: snapshot.Revision,
		Match: PrivateProductMatch{
			ProductID: summary.ProductID,
			Source:    snapshot.Catalog.Source(summary.ProductID),
			Ambiguous: summary.Ambiguous,
			Platforms: platforms,
		},
		PlatformCandidates: summary.PlatformCandidates,
		Manual:             source == string(devicetype.SourceManual),
	}, nil
}

func privateLookupError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("load stored product evidence for host failed")
}

func privateProductDecision(catalog *products.Catalog, signals products.Signals) PrivateProductMatch {
	result := catalog.Evaluate(signals)
	platforms := make([]string, 0, len(result.PlatformMatches))
	for _, match := range result.PlatformMatches {
		platforms = append(platforms, match.ID)
	}
	return PrivateProductMatch{
		ProductID: result.ProductID, Source: catalog.Source(result.ProductID),
		Ambiguous: result.Ambiguous, Platforms: platforms,
	}
}

func samePrivateMatch(a, b PrivateProductMatch) bool {
	return a.ProductID == b.ProductID && a.Source == b.Source &&
		a.Ambiguous == b.Ambiguous && slices.Equal(a.Platforms, b.Platforms)
}

func storedProductSignals(signal *devicetype.Signals) products.Signals {
	signals := products.Signals{
		"mac_vendor": {signal.Vendor}, "os_text": {signal.OSName},
		"os_family": {signal.OSFamily}, "os_class": {signal.OSDeviceClass},
		"snmp_text": {signal.SNMPSysDescr}, "snmp_oid": {signal.SNMPSysObjectID},
		"hostname": signal.Hostnames, "service_banner": signal.Banners,
		"http_title": signal.HTTPTitles, "mdns_service": signal.MDNSServices,
	}
	for _, port := range signal.OpenPorts {
		signals["port"] = append(signals["port"], strconv.Itoa(port.Number)+"/"+port.Protocol)
		signals["port_category"] = append(signals["port_category"], port.Category)
	}
	return signals
}
