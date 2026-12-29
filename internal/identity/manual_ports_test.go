package identity

import (
	"encoding/csv"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// manualPorts lists the entries that the audited dispositions added or gave
// an alias. None of those names may act as a recognizer.
func manualPorts(t *testing.T) map[string]bool {
	t.Helper()
	ports := make(map[string]bool)
	for _, name := range []string{"disposition.csv", "alias_disposition.csv"} {
		for _, row := range dispositionRows(t, name) {
			// A definition aliased to a recognized entry, such as
			// RouterOS, keeps its rules. An omitted name never has any.
			if row[2] == "port" || name == "alias_disposition.csv" && row[2] == "alias" {
				ports[row[4]] = true
			}
		}
	}
	require.Len(t, ports, 113)
	return ports
}

func dispositionRows(t *testing.T, name string) [][]string {
	t.Helper()
	f, err := os.Open("../productcatalog/testdata/" + name)
	require.NoError(t, err)
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, f.Close())
	require.NoError(t, err)
	return rows[1:]
}

// An omitted alias alone must not become a hostname suggestion.
func TestEntriesForOmittedAliasesNeedIndependentEvidence(t *testing.T) {
	// A reviewed service model is independent of a bare hostname.
	r, err := DefaultDeviceRecognition()
	require.NoError(t, err)
	for _, row := range dispositionRows(t, "alias_disposition.csv") {
		if row[4] == "enphase-iq-gateway" {
			require.Empty(t, r.NameProducts("energy", row[1], ""))
			require.Empty(t, r.CertificateProducts("energy", "", []string{row[1]}, "Example Networks"))
			require.Empty(t, r.NameProducts("server", row[1], "Enphase"))
			continue
		}
		if slices.ContainsFunc(r.names, func(h nameHint) bool { return h.Product == row[4] }) {
			id, _ := r.ObservedName(row[1], "", "", nil)
			require.Empty(t, id)
			continue
		}
		if row[2] == "port" {
			for role := range r.brands {
				require.NotContains(t, r.NameProducts(role, row[1], ""), row[4])
				require.NotContains(t, r.CertificateProducts(role, "", []string{row[1]}, ""), row[4])
			}
		}
	}
}

func checkManualPort(t *testing.T, c *Catalog, p *productcatalog.Product) {
	t.Helper()
	for _, name := range append([]string{p.Name}, p.Aliases...) {
		o := Observation{Source: "inventory", Evidence: []Evidence{{Signal: string(p.Kind), Name: name}}}
		require.Empty(t, c.Recognize(o), name)
		o.Subject.Port, o.State = 443, "open"
		o.Evidence[0].Signal = "service"
		// The Enphase alias is also the name of an unrelated HTTP proxy.
		if p.ID == "enphase-iq-gateway" && name == "Envoy" {
			claims := c.Recognize(o)
			require.Len(t, claims, 1)
			require.Equal(t, "envoy-proxy", claims[0].Product)
			require.Equal(t, "software", claims[0].Kind)
			continue
		}
		require.Empty(t, c.Recognize(o), name)
	}
	d := OperatorDecision{Action: ActionSelect, Kind: p.Kind, Scope: HostScope(), Target: Target{ProductID: p.ID}}
	switch p.Kind {
	case productcatalog.Software:
		d.Scope = EndpointScope(Endpoint{Address: "192.0.2.1", Transport: "tcp", Port: 443})
	case productcatalog.OS:
		d.Release.Family = "Linux"
	}
	var checked CheckedDecision
	var err error
	if d.IsOSPin() {
		checked, err = c.CheckManualOSDecision(d)
	} else {
		checked, err = CheckDecision(d, c.ProductInfo)
	}
	require.NoError(t, err, p.ID)
	require.Equal(t, p.ID, checked.Decision().Target.ProductID)
	s := lifecycle.Bundled()
	result := lifecycle.Evaluate(s, lifecycle.Input{Product: p.ID}, s.FetchedAt, 0)
	require.Equal(t, "unmapped-product", result.Reason, p.ID)
}
