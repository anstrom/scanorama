package evidencerules

import (
	"context"

	"github.com/anstrom/scanorama/internal/identity"
)

// addTableMatches reads one name or model at a time. It emits the same kind of
// evidence as an ordinary rule, retaining the adapter sighting as support.
func (c *Catalog) addTableMatches(ctx context.Context, result *Result, def *definition, values []observedValue) error {
	table := def.table
	adapters := table.adapters(values)
	groups := make(map[string]int)
	var matches []Match
	for i := range values {
		if i%cancelInterval == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		v := &values[i]
		if v.Signal != table.Signal || v.cut {
			continue
		}
		adapter, agrees := adapters[v.subject.Address]
		if table.Table.AdapterBrand != "" && !agrees {
			continue
		}
		value := v.Value
		if table.Signal == SignalHostname {
			value = identity.ModelCodeDNSLabel(value)
		}
		id := table.Table.Lookup(value)
		if id == "" {
			continue
		}
		e := v.Evidence
		e.Shared = v.sharedBy != "" && !def.source.outranks(v.sharedBy)
		if index, found := groups[id]; found {
			matches[index].Evidence = append(matches[index].Evidence, e)
			continue
		}
		groups[id] = len(matches)
		product := c.products[id].Product
		match := Match{
			ProductID: id, Label: product.Name, Kind: product.Kind, Source: def.source,
			RuleID: def.id, ModelTable: true,
			Subject:  identity.Subject{Scope: v.subject.Scope, HostID: v.subject.HostID},
			Evidence: []Evidence{e},
		}
		if agrees {
			match.Evidence = append(match.Evidence, adapter)
		}
		matches = append(matches, match)
	}
	for i := range matches {
		if matches[i].identified() {
			result.Matches = append(result.Matches, matches[i])
		} else {
			result.Candidates = append(result.Candidates, matches[i])
		}
	}
	return nil
}

func (t *compiledModelTable) adapters(values []observedValue) map[string]Evidence {
	if t.Table.AdapterBrand == "" {
		return nil
	}
	adapters := make(map[string]Evidence)
	for i := range values {
		v := &values[i]
		if v.Signal == SignalMACVendor && !v.privateAdapter && identity.KnownVendor(v.Value) &&
			identity.VendorMatchesBrand(v.Value, t.Table.AdapterBrand) &&
			v.ObservedAt.After(adapters[v.subject.Address].ObservedAt) {
			adapters[v.subject.Address] = v.Evidence
		}
	}
	return adapters
}
