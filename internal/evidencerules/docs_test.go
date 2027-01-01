package evidencerules

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The examples of the authoring guide must work together as one rule set.
func TestGuideExamples(t *testing.T) {
	guide, err := os.ReadFile("../../docs/LOCAL_RULES.md")
	require.NoError(t, err)
	blocks := func(language string) []string {
		matches := regexp.MustCompile("(?s)```"+language+"\n(.*?)```").FindAllSubmatch(guide, -1)
		found := make([]string, 0, len(matches))
		for _, match := range matches {
			found = append(found, string(match[1]))
		}
		return found
	}
	b, err := loadBundle()
	require.NoError(t, err)

	examples := blocks("yaml")
	require.Len(t, examples, 5)
	idPattern := regexp.MustCompile(`id: (local-[a-z-]+)`)
	rules := make([]LocalRule, 0, len(examples))
	for _, example := range examples {
		id := "local-example"
		if match := idPattern.FindStringSubmatch(example); match != nil {
			id = match[1]
		}
		rules = append(rules, LocalRule{ID: id, YAML: example})
	}
	assert.Empty(t, applyLayer(b, nil, rules, SourcePrivate, nil).rejected)

	documents := blocks("json")
	require.Len(t, documents, 3)
	var file administratorRules
	require.NoError(t, json.Unmarshal([]byte(documents[0]), &file))
	assert.Equal(t, StoreFormat, file.Format)
	assert.Empty(t, applyLayer(b, nil, file.Rules, SourceAdministrator, nil).rejected)

	var table, override LocalRule
	require.NoError(t, json.Unmarshal([]byte(documents[1]), &table))
	require.NotNil(t, table.ModelTable)
	assert.Empty(t, applyLayer(b, nil, append(rules, table), SourcePrivate, nil).rejected)
	require.NoError(t, json.Unmarshal([]byte(documents[2]), &override))
	require.Contains(t, b.entries, override.Override.TargetID)

	for signal := range signalPolicies {
		assert.Contains(t, string(guide), "`"+string(signal)+"`")
	}
}
