package devicetype

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlatformHints(t *testing.T) {
	for _, port := range []string{"9100/tcp", "6443/tcp", "10250/tcp", "50000/tcp"} {
		require.Empty(t, PlatformHints(HardwareSignals{OSFamily: "Linux", OpenPorts: []string{port}}, nil))
	}
	s := HardwareSignals{OpenPorts: []string{"6443/tcp", "10250/tcp"}, SharedMAC: true}
	hints := PlatformHints(s, nil)
	require.Len(t, hints, 1)
	require.Equal(t, "Kubernetes", hints[0].Name)
	require.Equal(t, "Control plane", hints[0].Role)
	require.True(t, hints[0].SharedAddress)
	s.OpenPorts = []string{"10250/tcp", "10256/tcp"}
	require.Equal(t, "Node", PlatformHints(s, nil)[0].Role)
	s.OpenPorts = []string{"10250/tcp", "50000/tcp"}
	require.Empty(t, PlatformHints(s, nil))
	s.OSFamily = "Linux"
	require.Len(t, PlatformHints(s, nil), 2)
	s.Vacated = true
	require.Empty(t, PlatformHints(s, nil))
}

func TestCertificateOS(t *testing.T) {
	names := []string{"node.example", "TALOS.", "talos.default"}
	require.Equal(t, "talos-linux", CertificateOS(tcp(50000), names))
	for _, p := range []Port{tcp(50001), udp(50000), tcp(443)} {
		require.Empty(t, CertificateOS(p, names))
	}
	for _, sans := range [][]string{nil, {"talos"}, {"talos.default"}, {"talos", "talos.default.example"}} {
		require.Empty(t, CertificateOS(tcp(50000), sans))
	}
}

func TestPlatformCertificates(t *testing.T) {
	s := HardwareSignals{OpenPorts: []string{"50000/tcp"}, VIP: true}
	cert := PlatformCertificate{Port: "50000/tcp", SANs: []string{"TALOS.", "talos.default"}}
	hints := PlatformHints(s, []PlatformCertificate{cert})
	require.Len(t, hints, 1)
	require.Equal(t, "Talos Linux", hints[0].Name)
	require.True(t, hints[0].SharedAddress)
	require.Contains(t, hints[0].Evidence, "TLS SAN talos.default")
	cert.Port = "443/tcp"
	require.Empty(t, PlatformHints(s, []PlatformCertificate{cert}))
	require.Empty(t, PlatformHints(s, []PlatformCertificate{
		{Port: "50000/tcp", SANs: []string{"talos"}}, {Port: "50000/tcp", SANs: []string{"talos.default"}},
	}))
	s.OpenPorts = []string{"6443/tcp"}
	api := PlatformCertificate{Port: "6443/tcp", Subject: "kube-apiserver", SANs: []string{"kubernetes.default.svc"}}
	require.Equal(t, "Kubernetes", PlatformHints(s, []PlatformCertificate{api})[0].Name)
	api.Subject = ""
	api.SANs = append(api.SANs, "kubernetes.default")
	require.Equal(t, "Kubernetes", PlatformHints(s, []PlatformCertificate{api})[0].Name)
	api.SANs = api.SANs[:1]
	api.Subject = "unrelated"
	require.Empty(t, PlatformHints(s, []PlatformCertificate{api}))
}
