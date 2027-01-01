package capability

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMDNSTXTVersion(t *testing.T) {
	for _, tc := range []struct {
		service, fields, want string
	}{
		{"_airplay._tcp", "srcvers=789.1 OSVERS=18.2.1", "18.2.1"},
		{"_airplay._tcp", "osvers=18.2 osvers=19.0", ""},
		{"_airplay._tcp", "osvers=18.2\n", ""},
		{"_airplay._tcp", "osvers=18.2" + strings.Repeat("1", 1024), ""},
		{"_airplay._tcp", "osvers=22A123", ""},
		{"_device-info._tcp", "osxvers=24", "24"},
		{"_device-info._tcp", "osvers=15.1", ""},
		{"_raop._tcp", "osvers=18.2", ""},
		{"_shelly._tcp", "gen=4 ver=1.5.99", "1.5.99"},
		{"_shelly._tcp", "ver=2.0.1-beta", ""},
		{"_ipp._tcp", "version=2025.3.2", ""},
		{"_esphomelib._tcp", "project_version=1.0 version=2025.3.2", "2025.3.2"},
		{"_home-assistant._tcp", "version=2025.11.0", "2025.11.0"},
		{"_homey._tcp", "version=14.2.3", "14.2.3"},
		{"_heos-audio._tcp", "version=4.123.456", ""},
		{"_heos-audio._tcp", "vers=4.123.456", "4.123.456"},
		{"_devialet-http._tcp", "firmwareVersion=4.31.5.12345", "4.31.5.12345"},
		{"_devialet-http._tcp", "firmwareVersion=4.31.5.123456", ""},
		{"_devialet-http._tcp", "firmwareVersion=4.31.5.12345 FIRMWAREVERSION=4.31.5.12345", ""},
	} {
		require.Equal(t, tc.want, MDNSTXTVersion(tc.service, strings.Split(tc.fields, " ")), tc.service)
	}
}
