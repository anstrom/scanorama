package productcatalog

import (
	"crypto/sha256"
	"encoding/csv"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// Pin the audited paths and rule counts from
// dcb4240e along with the reviewed decisions, targets, vendors, omitted
// aliases and retained aliases of ported products.
// Hash tab-separated fields in file order, excluding free-form reasons.
func TestAuditedDisposition(t *testing.T) {
	const snapshot = "cd5abb32496ae2cc2525ea4c756208579f1109d9513394cca934ba9529cdc79c"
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

	list, err := excluded()
	require.NoError(t, err)
	excludedIDs := 0
	digest := sha256.New()
	for _, row := range rows[1:] {
		fmt.Fprintln(digest, strings.Join(row[:7], "\t"))
		if row[2] == "port" {
			fmt.Fprintln(digest, strings.Join(byID[row[4]].Aliases, "\t"))
		}
		id := strings.TrimSuffix(path.Base(row[0]), ".yaml")
		// Every audited role hint still has its weighted lookup coverage. Roon
		// is software, so its names no longer say anything about a device.
		switch id {
		case "wiim", "wiim-pro", "esp-idf", "linkplay", "network-services", "roon":
		default:
			require.Contains(t, inventory, id)
		}
		checkReason(t, id, row[7])
		checkDisposition(t, byID, id, row[2], Kind(row[3]), row[4], row[5])
		if slices.Contains(list.IDs, id) {
			excludedIDs++
		}
	}
	require.Len(t, list.IDs, excludedIDs, "only reviewed definitions are excluded")

	require.Equal(t, snapshot, fmt.Sprintf("%x", digest.Sum(nil)))
}

// Every alias that the audit omitted from its own row's entry has one
// decision: a new entry, an alias, an existing name or a reason to stay out.
func TestAuditedAliasDisposition(t *testing.T) {
	const snapshot = "93afb881da9df2becbefbe7a7886792db2d3b4bf83ff07a68e89d6eacc7d969c"
	catalog, err := Load(os.DirFS("../identity/assets/catalog"))
	require.NoError(t, err)
	byID := make(map[string]Product)
	for i := range catalog {
		byID[catalog[i].ID] = catalog[i]
	}
	var omitted [][]string
	for _, row := range readCSV(t, "testdata/disposition.csv") {
		if row[6] == "" {
			continue
		}
		for alias := range strings.SplitSeq(row[6], " / ") {
			omitted = append(omitted, []string{row[0], alias})
		}
	}

	list, err := excluded()
	require.NoError(t, err)
	names := 0
	var listed [][]string
	digest := sha256.New()
	for _, row := range readCSV(t, "testdata/alias_disposition.csv") {
		definition, alias, decision := row[0], row[1], row[2]
		listed = append(listed, []string{definition, alias})
		checkReason(t, alias, row[6])
		fmt.Fprintln(digest, strings.Join(row[:6], "\t"))
		if decision == "omit" {
			require.Empty(t, strings.Join(row[3:6], ""), alias)
			require.Contains(t, list.Names, alias)
			names++
			continue
		}
		require.Contains(t, []string{"port", "alias", "existing"}, decision, alias)
		p, ok := byID[row[4]]
		require.True(t, ok, alias)
		require.Equal(t, Kind(row[3]), p.Kind, alias)
		require.Equal(t, row[5], p.Vendor, alias)
		require.True(t, hasName(&p, alias), "%s does not name %s", p.ID, alias)
		fmt.Fprintln(digest, strings.Join(append([]string{p.Name}, p.Aliases...), "\t"))
	}

	require.Len(t, list.Names, names, "only reviewed aliases are excluded")
	require.Equal(t, omitted, listed)
	require.Equal(t, snapshot, fmt.Sprintf("%x", digest.Sum(nil)))
}

// readCSV returns the data rows of a disposition file.
func readCSV(t *testing.T, name string) [][]string {
	t.Helper()
	f, err := os.Open(name)
	require.NoError(t, err)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	return rows[1:]
}

// A reason must stand on its own. The follow-up it once pointed to is done.
func checkReason(t *testing.T, subject, reason string) {
	t.Helper()
	require.NotEmpty(t, strings.TrimSpace(reason), subject)
	require.NotContains(t, reason, "#2173", subject)
}

func hasName(p *Product, name string) bool {
	return slices.ContainsFunc(append([]string{p.Name}, p.Aliases...), func(known string) bool {
		return strings.EqualFold(known, name)
	})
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
		requireExcluded(t, id)
		require.Equal(t, "Devialet", target)
	case "role", "generic", "platform":
		require.Empty(t, kind, id)
		require.Empty(t, target, id)
		requireExcluded(t, id)
	default:
		t.Fatalf("%s: unknown disposition %q", id, decision)
	}
}

// Loading the catalog refuses the IDs and names of excluded.yaml.
func requireExcluded(t *testing.T, id string) {
	t.Helper()
	list, err := excluded()
	require.NoError(t, err)
	require.Contains(t, list.IDs, id)
}

// Each spelling is on its own, so that no other name in the entry is refused.
func TestExcludedNamesAreRefused(t *testing.T) {
	product := func(id, vendor, name string, aliases ...string) []Product {
		return []Product{{Kind: Hardware, ID: id, Name: name, Vendor: vendor, Aliases: aliases}}
	}
	require.ErrorIs(t, Validate(product("apple-airplay", "Apple", "Receiver")), ErrExcluded)
	list, err := excluded()
	require.NoError(t, err)
	names := slices.Concat(list.Technologies, list.Names)
	for _, id := range list.IDs {
		names = append(names, strings.ReplaceAll(id, "-", " "))
	}
	for _, name := range names {
		joined := strings.NewReplacer(" ", "", "-", "").Replace(name)
		half := len(joined) / 2
		for !utf8.RuneStart(joined[half]) {
			half++
		}
		for _, spelling := range []string{
			name, strings.ToUpper(name), joined,
			joined[:half] + "-" + joined[half:], joined[:half] + "  " + joined[half:],
		} {
			for _, vendor := range []string{"", "Acme ", "ACME-", "Acme"} {
				require.ErrorIs(t, Validate(product("acme-one", "Acme", vendor+spelling)), ErrExcluded, vendor+spelling)
				require.ErrorIs(t, Validate(product("acme-one", "Acme", "One", vendor+spelling)), ErrExcluded,
					"alias "+vendor+spelling)
			}
		}
	}
	require.ErrorIs(t, Validate(product("acme-receiver", "Acme", "Apple AirPlay")), ErrExcluded)
	require.ErrorIs(t, Validate(product("axis-one", "Axis", "Axis-Communications")), ErrExcluded)
	// The vendor can be the first half of the name.
	require.ErrorIs(t, Validate(product("bsh-one", "BSH", "Home Appliances")), ErrExcluded)
	require.NoError(t, Validate(product("bosch-x1", "Bosch", "Bosch X1")), "only the whole name is excluded")
	require.NoError(t, Validate(product("acme-matter-hub", "Acme", "Matter Hub")))
}
