package identity

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/structured"
)

func TestSystemDescription(t *testing.T) {
	c := testCatalog(t)
	for _, tc := range []struct{ description, id, family, version string }{
		{"RouterOS RB750", routerOSProduct, "", ""},
		{"MikroTik RouterOS 7.15.2", routerOSProduct, "", "7.15.2"},
		{"Cisco IOS Software, Lab (LAB), Version 15.2(7)E9, RELEASE SOFTWARE", "cisco-ios", "", "15.2(7)E9"},
		{"DSM 7.2", "synology-dsm", "", "7.2"},
		{"Ubuntu 24.04 LTS", "ubuntu", "Linux", "24.04"},
		{"Debian GNU/Linux 12.3", "debian", "Linux", "12.3"},
		{"Debian GNU/Linux 12", "debian", "Linux", "12"},
		{"OpenWrt", "openwrt", "", ""},
		{"Linux example 6.9.1 #1 SMP Debian", "", "", ""},
		{"SSH-2.0-OpenSSH_9.9p1 Ubuntu-1ubuntu2", "", "", ""},
		{"nginx/1.24.0 (Ubuntu)", "", "", ""},
		{"DSM 7.2\nserial", "", "", ""},
		{"Example 1.2", "", "", ""},
		{"tvOS 23K123", "", "", ""},
	} {
		target, release := c.SystemDescription(tc.description)
		assert.Equal(t, Target{ProductID: tc.id}, target, tc.description)
		assert.Equal(t, Release{Family: tc.family, Version: tc.version}, release, tc.description)
	}
}

func TestShellyFirmware(t *testing.T) {
	c := testCatalog(t)
	for _, tc := range []struct{ service, version, want string }{
		{"_shelly._tcp", "1.5.99", "shelly-firmware"},
		{"_shelly._tcp", "", ""},
		{"_shelly._tcp", "1.5.99-rc1", ""},
		{"_googlecast._tcp", "1.5.99", ""},
	} {
		target, release := c.ReplyOS(structured.Reply{Source: mdnsServiceSource, Fields: map[string]string{
			"type": tc.service, "ver": tc.version,
		}})
		assert.Equal(t, tc.want, target.ProductID)
		if tc.want == "" {
			assert.Empty(t, release)
		} else {
			assert.Equal(t, tc.version, release.Version)
		}
	}
}

func TestReplyOS(t *testing.T) {
	c := testCatalog(t)
	const discovery = "ubiquiti.discovery"
	for _, tc := range []struct{ platform, firmware, product, version string }{
		{"BZ", "BZ.example.v6.5.12.12345", "unifi-ap-firmware", "6.5.12"},
		{"UDR7", "UniFi OS 4.1.18", "unifi-os", "4.1.18"},
		{"UFP-UAP-B", "UFP-UAP-B.MT7622_SOC.v1.2.3.4.example", "", ""},
		{"UDR7", "BZ.example.v6.5.12.12345", "", ""},
		{"UDR7", "4.1.18", "", ""},
	} {
		target, release := c.ReplyOS(structured.Reply{Source: discovery,
			Fields: map[string]string{"platform": tc.platform, "component_firmware": tc.firmware}})
		assert.Equal(t, Target{ProductID: tc.product}, target, tc.firmware)
		assert.Equal(t, Release{Version: tc.version}, release, tc.firmware)
	}
	reply := structured.Reply{Source: "hp.printer", Fields: map[string]string{
		"model": "HP Color LaserJet Pro MFP 4301", "firmware": "1.2.3",
	}}
	target, release := c.ReplyOS(reply)
	assert.Equal(t, "hp-laserjet-pro-4300-firmware", target.ProductID)
	assert.Equal(t, "1.2.3", release.Version)
	for _, version := range []string{"", "1.2, 3.4", "20251201", "123456789.1", "1.2 secret"} {
		reply.Fields["firmware"] = version
		target, release = c.ReplyOS(reply)
		assert.Empty(t, target)
		assert.Empty(t, release)
	}
}
