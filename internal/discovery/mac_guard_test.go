package discovery

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsEligibleMoveMAC(t *testing.T) {
	single := map[string]int{
		"bc:24:11:aa:bb:cc": 1,
		"02:11:22:33:44:55": 1,
		"01:00:5e:00:00:01": 1,
		"00:00:5e:00:01:05": 1,
		"00:00:0c:07:ac:01": 1,
		"00:07:b4:00:01:01": 1,
		"00:00:00:00:00:00": 1,
		"ff:ff:ff:ff:ff:ff": 1,
		"aa:bb:cc:dd:ee:ff": 2,
	}

	assert.True(t, isEligibleMoveMAC("BC:24:11:AA:BB:CC", single), "normal hardware MAC seen once")
	assert.False(t, isEligibleMoveMAC("", single), "empty MAC")
	assert.False(t, isEligibleMoveMAC("not-a-mac", single), "malformed MAC")
	assert.False(t, isEligibleMoveMAC("00:00:00:00:00:00", single), "all-zero MAC")
	assert.False(t, isEligibleMoveMAC("ff:ff:ff:ff:ff:ff", single), "broadcast MAC")
	assert.False(t, isEligibleMoveMAC("01:00:5e:00:00:01", single), "multicast MAC")
	assert.False(t, isEligibleMoveMAC("02:11:22:33:44:55", single), "locally administered / randomized MAC")
	assert.False(t, isEligibleMoveMAC("00:00:5e:00:01:05", single), "VRRP MAC")
	assert.False(t, isEligibleMoveMAC("00:00:0c:07:ac:01", single), "HSRP MAC")
	assert.False(t, isEligibleMoveMAC("00:07:b4:00:01:01", single), "GLBP MAC")
	assert.False(t, isEligibleMoveMAC("aa:bb:cc:dd:ee:ff", single), "shared/proxy-ARP MAC seen on 2 IPs")
}

func TestCountSweepMACs(t *testing.T) {
	results := []Result{
		{IPAddress: net.ParseIP("192.168.1.10"), MACAddress: "BC:24:11:00:00:01"},
		{IPAddress: net.ParseIP("192.168.1.10"), MACAddress: "bc:24:11:00:00:01"}, // duplicate same IP
		{IPAddress: net.ParseIP("192.168.1.20"), MACAddress: "AA:BB:CC:DD:EE:01"},
		{IPAddress: net.ParseIP("192.168.1.21"), MACAddress: "aa:bb:cc:dd:ee:01"}, // shared proxy MAC
		{IPAddress: net.ParseIP("192.168.1.30"), MACAddress: ""},
	}
	counts := countSweepMACs(results)
	assert.Equal(t, 1, counts["bc:24:11:00:00:01"])
	assert.Equal(t, 2, counts["aa:bb:cc:dd:ee:01"])
	assert.Len(t, counts, 2)
}
