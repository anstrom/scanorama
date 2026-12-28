package productcatalog

import (
	"crypto/sha256"
	"encoding/csv"
	"fmt"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Keep this fixture after #2166. Pin the audited paths and rule counts from
// dcb4240e along with the reviewed decisions, targets, vendors, omitted
// aliases and retained aliases of ported products.
// Hash tab-separated fields in file order, excluding free-form reasons.
func TestAuditedDisposition(t *testing.T) {
	const snapshot = "b1886913412a37b7410efa984ab604d64e43be75a6072c83ca860c75ed4f5c15"
	f, err := os.Open("testdata/disposition.csv")
	require.NoError(t, err)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	require.Equal(t, []string{
		"definition", "rules", "disposition", "kind", "target", "vendor", "omitted_aliases", "reason",
	}, rows[0])
	require.Len(t, rows[1:], 215)
	catalog, err := Load(os.DirFS("../identity/assets/catalog"))
	require.NoError(t, err)
	byID := make(map[string]Product)
	for i := range catalog {
		byID[catalog[i].ID] = catalog[i]
	}
	require.ElementsMatch(t, []string{"LaserJet", "OfficeJet", "DeskJet", "PageWide"}, byID["hp-printers"].Aliases)
	data, err := os.ReadFile("../productrules/inventory.yaml")
	require.NoError(t, err)
	var inventory map[string]any
	require.NoError(t, yaml.Unmarshal(data, &inventory))

	digest := sha256.New()
	for _, row := range rows[1:] {
		fmt.Fprintln(digest, strings.Join(row[:7], "\t"))
		if row[2] == "port" {
			fmt.Fprintln(digest, strings.Join(byID[row[4]].Aliases, "\t"))
		}
		id := strings.TrimSuffix(path.Base(row[0]), ".yaml")
		// Every audited role hint still has its weighted lookup coverage.
		switch id {
		case "wiim", "wiim-pro", "esp-idf", "linkplay", "network-services":
		default:
			require.Contains(t, inventory, id)
		}
		require.NotEmpty(t, strings.TrimSpace(row[7]), id)
		checkDisposition(t, byID, id, row[2], Kind(row[3]), row[4], row[5])
	}

	require.Equal(t, snapshot, fmt.Sprintf("%x", digest.Sum(nil)))
}

func checkDisposition(t *testing.T, byID map[string]Product, id, decision string, kind Kind, target, vendor string) {
	t.Helper()
	switch decision {
	case "port", "existing", "alias":
		p, ok := byID[target]
		require.True(t, ok, id)
		require.Equal(t, kind, p.Kind, id)
		require.Equal(t, vendor, p.Vendor, id)
		if decision == "alias" {
			require.NotContains(t, byID, id)
			require.Contains(t, p.Aliases, "MikroTik RouterOS")
		} else {
			require.Equal(t, id, target)
		}
	case "unlisted":
		require.Empty(t, kind)
		require.NotContains(t, byID, id)
		require.Equal(t, "Devialet", target)
	case "role", "generic", "platform":
		require.Empty(t, kind, id)
		require.Empty(t, target, id)
		require.NotContains(t, byID, id)
	default:
		t.Fatalf("%s: unknown disposition %q", id, decision)
	}
}
