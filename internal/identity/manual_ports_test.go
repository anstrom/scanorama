package identity

import (
	"encoding/csv"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/lifecycle"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func manualPorts(t *testing.T) map[string]bool {
	t.Helper()
	f, err := os.Open("../productcatalog/testdata/disposition.csv")
	require.NoError(t, err)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	ports := make(map[string]bool)
	for _, row := range rows[1:] {
		if row[2] == "port" {
			ports[row[4]] = true
		}
	}
	require.Len(t, ports, 65)
	return ports
}

func checkManualPort(t *testing.T, c *Catalog, p *productcatalog.Product) {
	t.Helper()
	for _, name := range append([]string{p.Name}, p.Aliases...) {
		o := Observation{Source: "inventory", Evidence: []Evidence{{Signal: string(p.Kind), Name: name}}}
		require.Empty(t, c.Recognize(o), name)
		o.Subject.Port, o.State = 443, "open"
		o.Evidence[0].Signal = "service"
		require.Empty(t, c.Recognize(o), name)
	}
	got := c.Recognize(Observation{Source: "operator", Evidence: []Evidence{{Signal: "manual", Name: p.ID}}})
	require.Len(t, got, 1, p.ID)
	require.Equal(t, p.ID, got[0].Product)
	require.Equal(t, "candidate", got[0].Automatic)
	s := lifecycle.Bundled()
	result := lifecycle.Evaluate(s, lifecycle.Input{Product: p.ID}, s.FetchedAt, 0)
	require.Equal(t, "unmapped-product", result.Reason, p.ID)
}
