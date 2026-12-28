//go:build integration

package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

// A certificate stops identifying the host when its port closes, in the host list
// and detail, the product matches, and local rule lookups and previews alike. It
// stays listed, and counts again once it is read again.
func TestHostProductObsoleteCertificate(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.91"
	id := a.addHost(t, ip)
	path := "/hosts/" + id.String()
	store, err := products.OpenStore(t.TempDir(), "")
	require.NoError(t, err)
	rules := services.NewPrivateCatalogService(store, db.NewHostRepository(a.database))
	observe := func() {
		t.Helper()
		name := "WiiM Pro"
		a.observeCertificate(t, ip, &db.Certificate{
			HostID: id, Port: 443, SubjectCN: &name, SANs: []string{"WiiM-Pro.example.test"},
		}, "WiiM-Pro.example.test")
	}
	check := func(want string) {
		t.Helper()
		detail := a.requestProductJSON(t, http.MethodGet, path, nil)
		assert.Len(t, detail["certificates"], 1, "the certificate stays available for inspection")
		listed := a.listedHostProducts(t)[id.String()]
		for view, summary := range map[string]any{"detail": detail["products"], "list": listed} {
			var got string
			if rows := summary.([]any); len(rows) > 0 {
				got = rows[0].(map[string]any)["product_id"].(string)
			}
			assert.Equal(t, want, got, view)
		}
		matched, _ := a.requestProductJSON(t, http.MethodGet, path+"/products", nil)["product_id"].(string)
		assert.Equal(t, want, matched, "product matches")
		lookup, err := rules.Lookup(t.Context(), id)
		require.NoError(t, err)
		assert.Equal(t, want, lookup.Match.ProductID, "rule lookup")
		preview, err := rules.Preview(t.Context(), "tester", services.PrivateCatalogRequest{
			Revision: rules.List().Revision, Action: services.PrivateCatalogUpsert, TargetHost: id,
			Rule: &products.LocalRule{ID: "local-heater", YAML: `schema_version: 1
kind: product
id: local-heater
name: Room heater
manufacturer: Example
provenance: Synthetic
rules:
  - {signal: hostname, operator: prefix, pattern: room-heater, strength: strong}
`},
		})
		require.NoError(t, err)
		assert.Equal(t, want, preview.Target.Before.ProductID, "rule preview")
	}

	observe()
	check("wiim-pro")
	a.addPort(t, id, "filtered", "", "", time.Now())
	check("wiim-pro")
	a.addPort(t, id, "closed", "", "", time.Now())
	check("")
	a.addPort(t, id, "open", "", "", time.Now())
	check("")
	observe()
	check("wiim-pro")
}
