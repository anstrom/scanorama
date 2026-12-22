package products

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContributionDiffEmbeddedAmendment(t *testing.T) {
	const path = "products/synology-dsm.yaml"
	old, err := embedded.ReadFile(path)
	require.NoError(t, err)
	patch := ContributionPatch{Files: []ContributionFile{{
		Path: contributionRoot + path, Content: string(old) + "# example\n"}}}
	diff, err := patch.UnifiedDiff()
	require.NoError(t, err)
	require.Contains(t, diff, "--- a/"+contributionRoot+path)
	require.Contains(t, diff,
		" "+strings.ReplaceAll(strings.TrimSuffix(string(old), "\n"), "\n", "\n ")+"\n+# example\n")
}
