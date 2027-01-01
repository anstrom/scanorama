package evidencerules

import (
	"maps"
	"slices"

	"github.com/anstrom/scanorama/internal/identity"
)

type localCodeRecognition struct {
	table    *compiledModelTable
	codes    []string
	fallback bool
}

func (c *Catalog) indexLocalCodes(table *compiledModelTable) {
	if c.localCodes == nil {
		c.localCodes = make(map[string][]localCodeRecognition)
	}
	all := slices.Sorted(maps.Keys(table.Table.Codes))
	codesByModel := make(map[string][]string, len(table.models))
	for _, code := range all {
		id := table.Table.Codes[code]
		codesByModel[id] = append(codesByModel[id], code)
	}
	family := table.Table.Fallback
	c.localCodes[family] = append(c.localCodes[family], localCodeRecognition{table: table, codes: all, fallback: true})
	for _, model := range table.models {
		c.localCodes[model.ID] = append(c.localCodes[model.ID], localCodeRecognition{
			table: table, codes: codesByModel[model.ID],
		})
	}
}

// LocalModelCodes lists the codes that name this local model.
func (c *Catalog) LocalModelCodes(id string) []string {
	var codes []string
	for _, match := range c.localCodes[id] {
		if !match.fallback {
			codes = append(codes, match.codes...)
		}
	}
	return codes
}

// LocalCodePaths describes active local tables that suggest the product.
func (c *Catalog) LocalCodePaths(id string) []identity.RecognitionPath {
	matches := c.localCodes[id]
	paths := make([]identity.RecognitionPath, 0, len(matches))
	for _, match := range matches {
		input := modelNetworkName
		if match.table.Signal == SignalMDNSModel {
			input = modelMDNSDevice
		}
		op := "exact"
		if match.fallback {
			op = "unmapped"
		}
		condition := identity.RecognitionCondition{Field: "model_code", Operator: op, Values: slices.Clone(match.codes)}
		path := identity.ModelCodePath(&match.table.Table, input, "", condition, true)
		path.Source = "local_rule"
		paths = append(paths, path)
	}
	return paths
}
