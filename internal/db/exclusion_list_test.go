package db

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseExclusionList(t *testing.T) {
	list := ParseExclusionList([]string{"10.0.1.250", "10.0.2.0/24", "10.0.3.7/24", "not-an-ip", "2001:db8::1"})

	assert.Equal(t, []string{"10.0.1.250/32", "10.0.2.0/24", "10.0.3.0/24", "2001:db8::1/128"}, list.Strings())
}

func TestExclusionList_Contains(t *testing.T) {
	list := ParseExclusionList([]string{"10.0.1.250/32", "10.0.2.0/28"})

	tests := []struct {
		ip   string
		want bool
	}{
		{"10.0.1.250", true},
		{"10.0.1.251", false},
		{"10.0.2.0", true},
		{"10.0.2.15", true},
		{"10.0.2.16", false},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, list.Contains(net.ParseIP(tt.ip)), tt.ip)
	}
	assert.False(t, ExclusionList(nil).Contains(net.ParseIP("10.0.1.250")))
}

func TestExclusionList_CoversTarget(t *testing.T) {
	list := ParseExclusionList([]string{"10.0.1.250/32", "10.0.2.0/24"})

	tests := []struct {
		target string
		want   bool
	}{
		{"10.0.1.250", true},
		{"10.0.1.250/32", true},
		{"10.0.1.0/24", false}, // only one address of the /24 is excluded
		{"10.0.2.0/25", true},  // inside the excluded /24
		{"10.0.2.0/24", true},
		{"10.0.0.0/16", false}, // wider than the exclusion
		{"10.0.2.9", true},
		{"scanner.example", false},
		{"2001:db8::1", false},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, list.CoversTarget(tt.target), tt.target)
	}
}

func TestSplitTargets(t *testing.T) {
	cidrs, hasHostname := splitTargets([]string{"10.0.0.5", "192.168.1.37/24", "2001:db8::/64"})
	assert.Equal(t, []string{"10.0.0.5/32", "192.168.1.0/24", "2001:db8::/64"}, cidrs)
	assert.False(t, hasHostname)

	cidrs, hasHostname = splitTargets([]string{"10.0.0.5", "host.example", " "})
	assert.Equal(t, []string{"10.0.0.5/32"}, cidrs)
	assert.True(t, hasHostname)
}

func TestParseTargetNet_IPv4MappedIPv6(t *testing.T) {
	list := ParseExclusionList([]string{"10.0.1.0/24"})

	assert.True(t, list.CoversTarget("::ffff:10.0.1.5"))
	assert.True(t, list.CoversTarget("::ffff:10.0.1.0/120"), "a mapped /120 is the IPv4 /24")
	assert.Equal(t, "10.0.1.0/24", parseTargetNet("::ffff:10.0.1.0/120").String())
}
