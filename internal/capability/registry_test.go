package capability

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReviewedCapabilities(t *testing.T) {
	ids := IDs()
	require.Contains(t, ids, "http.title")
	ids[0] = "unreviewed"
	assert.NotContains(t, IDs(), "unreviewed")

	title, ok := Lookup("http.title")
	require.True(t, ok)
	assert.Equal(t, Output{ParserRef: "enrichment.extractHTTPTitle", Signal: "http_title"}, title)
	_, ok = Lookup("unreviewed")
	assert.False(t, ok)
}
