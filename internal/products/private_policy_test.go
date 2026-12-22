package products

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrivateHostnameQualification(t *testing.T) {
	store := openTestStore(t, t.TempDir(), "")
	rule := privateProduct("local-hostname", "site-unique")
	rule.YAML = strings.Replace(rule.YAML, "http_title", "hostname", 1)
	public, err := Load(map[string][]byte{"products/local-hostname.yaml": []byte(rule.YAML)})
	require.NoError(t, err)
	signals := Signals{"hostname": {"site-unique"}}
	assert.Empty(t, public.Evaluate(signals).ProductID)

	saveTestRules(t, store, rule)
	active := store.Snapshot().Catalog
	assert.Equal(t, "local-hostname", active.Evaluate(signals).ProductID)
	assert.NotEqual(t, public.RulesHash(), active.RulesHash())
	rule.Disabled = true
	saveTestRules(t, store, rule)
	assert.Empty(t, store.Snapshot().Catalog.Evaluate(signals).ProductID)
	assert.Equal(t, rule, store.Snapshot().Private[0])

	preview, err := store.PreviewRollback(store.Snapshot().Revision)
	require.NoError(t, err)
	assert.Equal(t, "local-hostname", preview.Catalog().Evaluate(signals).ProductID)
	assert.Empty(t, store.Snapshot().Catalog.Evaluate(signals).ProductID)
	require.NoError(t, store.Save(preview))
	assert.Equal(t, "local-hostname", store.Snapshot().Catalog.Evaluate(signals).ProductID)
}
