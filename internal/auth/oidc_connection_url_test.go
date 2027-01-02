package auth

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidOIDCProbeURL(t *testing.T) {
	for _, tc := range []struct {
		address string
		allowed bool
	}{
		{"https://keys.example.test/keys?version=2", true},
		{"http://localhost:3001/keys", true},
		{"http://127.0.0.1:3001/keys", true},
		{"http://[::1]:3001/keys", true},
		{"http://keys.example.test/keys", false},
		{"https://fixture-user@keys.example.test/keys", false},
		{"https://keys.example.test/keys#fragment", false},
		{"https://:443/keys", false},
		{"/keys", false},
	} {
		t.Run(tc.address, func(t *testing.T) {
			address, err := url.Parse(tc.address)
			require.NoError(t, err)
			assert.Equal(t, tc.allowed, validOIDCProbeURL(address))
		})
	}
}
