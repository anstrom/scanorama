package devicetype

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHardwareSignals(t *testing.T) {
	for _, vendor := range []string{"Proxmox Server Solutions GmbH", "VMware, Inc.", "XenSource", "Parallels, Inc.",
		"Hyper-V", "QEMU", "VirtualBox"} {
		t.Run(vendor, func(t *testing.T) {
			s := HardwareSignals{Vendor: vendor, OpenPorts: []string{"443/tcp"}}
			weak := ClassifyHardware(s)
			assert.Equal(t, HardwareUnknown, weak.Hardware)
			assert.Zero(t, weak.Confidence)
			require.Len(t, weak.Evidence, 1)
			s.OpenPorts = append(s.OpenPorts, "22/tcp")
			result := ClassifyHardware(s)
			assert.Equal(t, Virtual, result.Hardware)
			assert.Equal(t, 65, result.Confidence)
			assert.Equal(t, []Evidence{
				{Source: EvidenceVendor, Detail: vendor, Points: 40},
				{Source: EvidencePort, Detail: "22/tcp", Points: 25},
			}, result.Evidence)
			s.VIP = true
			assert.Equal(t, HardwareResult{Hardware: HardwareUnknown}, ClassifyHardware(s))
		})
	}
}

func TestHardwarePrefixes(t *testing.T) {
	for _, mac := range []string{"00:15:5D:00:00:01", "52:54:00:00:00:02", "08:00:27:00:00:03"} {
		s := HardwareSignals{MAC: mac, OpenPorts: []string{"5432/tcp"}}
		result := ClassifyHardware(s)
		assert.Equal(t, Virtual, result.Hardware)
		require.Len(t, result.Evidence, 2)
		assert.Equal(t, EvidenceSource("mac_prefix"), result.Evidence[0].Source)
		s.Vacated = true
		assert.Equal(t, HardwareUnknown, ClassifyHardware(s).Hardware)
	}
	for _, v := range []string{"Microsoft Corporation", "QEMUless", "notvmware", "Randomized MAC", ""} {
		s := HardwareSignals{Vendor: v, MAC: "52:54:00:xx:xx:xx", OpenPorts: []string{"22/tcp"}}
		assert.Equal(t, HardwareUnknown, ClassifyHardware(s).Hardware)
	}
}

func TestGuestAllocations(t *testing.T) {
	for _, prefix := range []string{
		"bc:24:11:00", "00:16:3e:00", "08:00:27:00", "00:0c:29:00", "00:05:69:00",
		"00:50:56:80", "00:50:56:bf",
	} {
		mac := prefix + ":53:01"
		got := ClassifyHardware(HardwareSignals{MAC: mac, SharedMAC: true})
		require.Equal(t, Virtual, got.Hardware, mac)
		require.Equal(t, Threshold, got.Confidence)
		require.Len(t, got.Evidence, 1)
		assert.Equal(t, EvidenceMACPrefix, got.Evidence[0].Source)
	}
	for _, prefix := range []string{
		"00:50:56:7f", "00:50:56:c0", "00:1c:14:00", "00:15:5d:00", "52:54:00:00", "00:1c:42:00",
	} {
		s := HardwareSignals{MAC: prefix + ":53:01", SharedMAC: true}
		assert.Equal(t, HardwareUnknown, ClassifyHardware(s).Hardware, prefix)
		s.OSFamily = "Linux"
		assert.Equal(t, Virtual, ClassifyHardware(s).Hardware, prefix)
	}
}

func TestVirtualMachineFallback(t *testing.T) {
	const mac = "BC:24:11:00:53:01"
	s := Signals{MAC: mac, Vendor: "Proxmox Server Solutions GmbH"}
	got := Classify(s)
	require.Equal(t, VirtualMachine, got.Type)
	assert.Equal(t, 40, got.Confidence)
	assert.Equal(t, []Evidence{{Source: EvidenceMACPrefix, Detail: "bc:24:11", Points: 40}}, got.Evidence)
	for _, blocked := range []Signals{
		{MAC: mac, VIP: true}, {MAC: mac, Vacated: true}, {MAC: mac, HardwareOverride: Physical},
		{MAC: mac, HardwareOverride: HardwareUnknown}, {MAC: mac, HardwareHostname: "iphone.local"},
		{MAC: mac, HardwareReverseNames: []string{"server.example", "iphone.local"}},
	} {
		assert.Equal(t, Unknown, Classify(blocked).Type, blocked)
	}
	assert.Equal(t, VirtualMachine, Classify(Signals{HardwareOverride: Virtual}).Type)
	s.OpenPorts = ports(tcp(22))
	s.OSFamily = "Linux"
	assert.Equal(t, Server, Classify(s).Type)
	s.VIP = true
	assert.Equal(t, Unknown, Classify(s).Type)
	s.VIP = false
	s.HTTPTitles = []string{"TrueNAS"}
	assert.Equal(t, NAS, Classify(s).Type)
	for _, blocked := range []HardwareSignals{
		{MAC: mac, Hypervisor: true}, {MAC: mac, OpenPorts: []string{"8006/tcp", "22/tcp"}},
		{MAC: mac, MDNSModel: "iPhone15,2"}, {MAC: mac, VIP: true}, {MAC: mac, Vacated: true},
	} {
		assert.Equal(t, HardwareUnknown, ClassifyHardware(blocked).Hardware)
	}
}

func TestPhysicalHardware(t *testing.T) {
	assert.Equal(t, HardwareUnknown, ClassifyHardware(HardwareSignals{MDNSModel: "iMac21,1@ECOLOR=bad"}).Hardware)
	for _, s := range []HardwareSignals{
		{MDNSModel: "iPhone15,2"}, {MDNSModel: "iMac21,1@ECOLOR=45,22,1"},
		{MDNSName: "iPhone 15 Pro.local."}, {Hostname: "Galaxy Z Flip3 5G.LOCAL"},
		{Hostname: "Galaxy-Z-Flip3-5G.local"}, {MDNSName: "iphone.local."},
		{ReverseNames: []string{"server.example", "iphone.local"}},
	} {
		assert.Equal(t, Physical, ClassifyHardware(s).Hardware)
		s.Vendor = "VMware"
		s.OpenPorts = []string{"22/tcp"}
		conflict := ClassifyHardware(s)
		assert.Equal(t, HardwareUnknown, conflict.Hardware)
		assert.Zero(t, conflict.Confidence)
		assert.Len(t, conflict.Evidence, 2)
	}
	for _, name := range []string{
		"", "my.iphone.example", "iPhone 15 Pro.local.backup", "iphone-backup", "Galaxy", "server",
	} {
		assert.Equal(t, HardwareUnknown, ClassifyHardware(HardwareSignals{Hostname: name}).Hardware)
	}
}

func TestHardwareHypervisorConflict(t *testing.T) {
	for _, tc := range []struct{ vendor, port string }{
		{"VMware, Inc.", "902/tcp"},
		{"Proxmox Server Solutions GmbH", "8006/tcp"},
	} {
		s := HardwareSignals{Vendor: tc.vendor, OpenPorts: []string{"22/tcp", "443/tcp", tc.port}}
		got := ClassifyHardware(s)
		assert.Equal(t, HardwareUnknown, got.Hardware)
		assert.Zero(t, got.Confidence)
		require.Len(t, got.Evidence, 2)
		assert.Equal(t, EvidencePort, got.Evidence[1].Source)
		assert.Equal(t, tc.port, got.Evidence[1].Detail)

		s.OpenPorts = []string{"22/tcp", "902/udp"}
		assert.Equal(t, Virtual, ClassifyHardware(s).Hardware)
	}
}

func TestHardwareFloatingRouter(t *testing.T) {
	for _, mac := range []string{"00:00:5e:00:01:01", "00:00:0c:07:ac:01"} {
		s := HardwareSignals{MAC: mac, MDNSName: "iphone.local."}
		assert.Equal(t, HardwareResult{Hardware: HardwareUnknown}, ClassifyHardware(s))
	}
}

func TestVirtualNICWithLinux(t *testing.T) {
	s := HardwareSignals{Vendor: "Proxmox Server Solutions GmbH", OSFamily: "Linux"}
	got := ClassifyHardware(s)
	require.Equal(t, Virtual, got.Hardware)
	require.Len(t, got.Evidence, 2)
	assert.Equal(t, EvidenceOSGuess, got.Evidence[1].Source)
	s.OSManual = true
	assert.Equal(t, EvidenceOSManual, ClassifyHardware(s).Evidence[1].Source)
	for _, change := range []func(*HardwareSignals){
		func(h *HardwareSignals) { h.VIP = true },
		func(h *HardwareSignals) { h.Vacated = true },
		func(h *HardwareSignals) { h.Vendor = "Intel" },
		func(h *HardwareSignals) { h.OSFamily = "Embedded" },
		func(h *HardwareSignals) { h.OpenPorts = []string{"8006/tcp"} },
		func(h *HardwareSignals) { h.MDNSModel = "iPhone15,2" },
	} {
		test := s
		change(&test)
		assert.Equal(t, HardwareUnknown, ClassifyHardware(test).Hardware)
	}
}
