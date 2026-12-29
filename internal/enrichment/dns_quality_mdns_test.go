package enrichment

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStripMDNSSuffix(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"mdns name", "scanorama.local", "scanorama"},
		{"trailing dot", "scanorama.local.", "scanorama"},
		{"upper case domain", "Printer.LOCAL", "Printer"},
		{"active directory name kept", "host.corp.local", "host.corp.local"},
		{"dns name kept", "scanorama.s6.example.com", "scanorama.s6.example.com"},
		{"single label kept", "scanorama", "scanorama"},
		{"bare domain kept", "local", "local"},
		{"empty label kept", ".local", ".local"},
		{"local inside a label kept", "host.localdomain", "host.localdomain"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, StripMDNSSuffix(tt.in))
		})
	}
}
