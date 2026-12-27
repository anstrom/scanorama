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

func TestPhysicalHardware(t *testing.T) {
	for _, s := range []HardwareSignals{
		{MDNSModel: "iPhone15,2"}, {MDNSModel: "iMac21,1@ECOLOR=45"},
		{Hostname: "Galaxy-Z-Flip3-5G.local"}, {MDNSName: "iphone.local."},
	} {
		assert.Equal(t, Physical, ClassifyHardware(s).Hardware)
		s.Vendor = "VMware"
		s.OpenPorts = []string{"22/tcp"}
		conflict := ClassifyHardware(s)
		assert.Equal(t, HardwareUnknown, conflict.Hardware)
		assert.Zero(t, conflict.Confidence)
		assert.Len(t, conflict.Evidence, 2)
	}
	for _, name := range []string{"", "my.iphone.example", "iphone-backup", "Galaxy", "server"} {
		assert.Equal(t, HardwareUnknown, ClassifyHardware(HardwareSignals{Hostname: name}).Hardware)
	}
}
