package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestHostHardware(t *testing.T) {
	h := &HostHandler{}
	vendor, kind, source := "VMware", "firewall", "confirmed"
	host := &db.Host{Vendor: &vendor, DeviceType: &kind, DeviceTypeSource: &source, OpenPortKeys: []string{"22/tcp"}}
	list := h.hostToResponse(host)
	assert.Equal(t, "virtual", list.Hardware)
	assert.Equal(t, "inferred", list.HardwareSource)
	assert.Equal(t, "firewall", list.DeviceType)
	host.OpenPortKeys = nil
	host.Ports = []db.PortInfo{{Port: 22, Protocol: "tcp", State: "open"}}
	detail := h.hostToResponse(host)
	assert.Equal(t, list.Hardware, detail.Hardware)
	assert.Equal(t, list.HardwareEvidence, detail.HardwareEvidence)
	host.Ports[0].State = "closed"
	assert.Equal(t, "unknown", h.hostToResponse(host).Hardware)
	for _, value := range []string{"physical", "virtual", "unknown", "automatic"} {
		req := &HostUpdateRequest{Hardware: &value}
		require.NoError(t, validateHostUpdateRequest(req))
		input := h.requestToUpdateHost(req)
		require.False(t, hostUpdateIsEmpty(&input))
		require.NotNil(t, input.HardwareOverride)
		if value == "automatic" {
			assert.Empty(t, *input.HardwareOverride)
			continue
		}
		host.HardwareOverride = input.HardwareOverride
		got := h.hostToResponse(host)
		assert.Equal(t, value, got.Hardware)
		assert.Equal(t, "manual", got.HardwareSource)
		assert.Nil(t, got.HardwareConfidence)
		assert.Empty(t, got.HardwareEvidence)
		assert.Equal(t, source, got.DeviceTypeSource)
	}
	for _, bad := range []string{"", "server", "container"} {
		require.Error(t, validateHostUpdateRequest(&HostUpdateRequest{Hardware: &bad}))
	}
}
