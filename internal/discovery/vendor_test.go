package discovery

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/oui"
)

func TestResolveVendor(t *testing.T) {
	// The embedded snapshot, not the global table, so the machine's
	// /usr/share/ieee-data cannot change the outcome.
	tbl, err := oui.LoadEmbedded()
	require.NoError(t, err)

	const (
		proxmox    = "BC:24:11:00:00:01" // 24-bit assignment
		ma36       = "8C:1F:64:AF:A1:23" // 36-bit assignment
		unassigned = "F8:FF:FF:00:00:01" // not in any registry, not randomized
		randomized = "86:78:48:01:02:03" // locally administered
		multicast  = "03:00:00:00:00:01" // locally administered bit but multicast
	)

	tests := []struct{ name, mac, nmap, want string }{
		{"ours when nmap has none", proxmox, "", "Proxmox Server Solutions GmbH"},
		{"nmap keeps stored names stable", proxmox, "Nmap Name", "Nmap Name"},
		{"36-bit block beats nmap's 24-bit owner", ma36, "Nmap Name", "DATA ELECTRONIC DEVICES, INC"},
		{"nmap only", unassigned, "Nmap Only Inc", "Nmap Only Inc"},
		{"randomized when nobody names it", randomized, "", oui.RandomizedLabel},
		{"nmap beats the randomized label", randomized, "Nmap Only Inc", "Nmap Only Inc"},
		{"multicast is not randomized", multicast, "", ""},
		{"unknown stays empty", unassigned, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, resolveVendor(tbl, tt.mac, tt.nmap))
		})
	}
}
