package enrichment

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuiltinFingerprintParity(t *testing.T) {
	// JSON snapshot digest from 759acdeb includes every pattern, capture and priority.
	data, err := json.Marshal(builtinFingerprints)
	require.NoError(t, err)
	const baseline = "7cf595981abc3308a333ed6c5bf7b8f7d8e91d3aed82bdcc4d422f74624ec6e9"
	assert.Equal(t, baseline, fmt.Sprintf("%x", sha256.Sum256(data)))
	fp := NewFingerprinter("")
	for _, tc := range []struct {
		port                     int
		banner, service, version string
	}{
		{6379, "redis_version:7.0.5", "Redis", ""},
		{6380, "redis_version:7.0.5", "Redis", "7.0.5"},
		{22, "SSH-2.0-OpenSSH_8.9p1\r\nServer: nginx/1.23", "OpenSSH", "8.9p1"},
		{80, "Server: Apache/2.4\r\nServer: nginx/1.23", "nginx", "1.23"},
	} {
		service, version, _ := fp.Match(tc.port, tc.banner)
		assert.Equal(t, tc.service, service, tc.banner)
		assert.Equal(t, tc.version, version, tc.banner)
	}
}
