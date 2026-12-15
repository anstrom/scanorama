package db

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The payload column holds JSON; the API must embed it, not base64 it.
func TestWebhookDeliveryLog_PayloadIsEmbeddedJSON(t *testing.T) {
	out, err := json.Marshal(WebhookDeliveryLog{Payload: []byte(`{"event":"test"}`)})
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(out, &raw))
	assert.Equal(t, map[string]any{"event": "test"}, raw["payload"])
}
