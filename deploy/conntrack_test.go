package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const conntrackConfig = "sysctl.d/40-scanorama.conf"

func TestConntrackFloor(t *testing.T) {
	config, err := os.ReadFile(conntrackConfig)
	require.NoError(t, err)
	root := t.TempDir()
	policy := filepath.Join(root, "usr", "lib", "scanorama", conntrackConfig)
	limit := filepath.Join(root, "proc", "sys", "net", "netfilter", "nf_conntrack_max")
	optOut := filepath.Join(root, "etc", "scanorama", "disable-conntrack-tuning")
	for _, path := range []string{policy, limit, optOut} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	}
	require.NoError(t, os.WriteFile(policy, config, 0o600))
	apply := func() {
		t.Helper()
		out, err := exec.Command("sh", "apply-conntrack.sh", root).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	apply()
	require.NoFileExists(t, limit, "module absent")
	for _, tc := range []struct{ initial, want string }{
		{"65536", "1572864"}, {"1572864", "1572864"}, {"2097152", "2097152"}, {"bad", "bad"}, {"", ""}, {"0", "0"},
	} {
		require.NoError(t, os.WriteFile(limit, []byte(tc.initial+"\n"), 0o600))
		apply()
		apply()
		got, err := os.ReadFile(limit)
		require.NoError(t, err)
		require.Equal(t, tc.want+"\n", string(got))
	}
	// The kernel ends the file after one read. A shell that reads byte by
	// byte never sees the newline there, just as in a file without one.
	require.NoError(t, os.WriteFile(limit, []byte("65536"), 0o600))
	apply()
	got, err := os.ReadFile(limit)
	require.NoError(t, err)
	require.Equal(t, "1572864\n", string(got))

	require.NoError(t, os.WriteFile(optOut, nil, 0o600))
	require.NoError(t, os.WriteFile(limit, []byte("65536\n"), 0o600))
	apply()
	got, err = os.ReadFile(limit)
	require.NoError(t, err)
	require.Equal(t, "65536\n", string(got))
}

func TestConntrackInstallPaths(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(data)
	}
	release := read("../.goreleaser.yml")
	installer := read("install.sh")
	for file, dest := range map[string]string{
		conntrackConfig:                "/usr/lib/scanorama/" + conntrackConfig,
		"apply-conntrack.sh":           "/usr/lib/scanorama/apply-conntrack.sh",
		"40-scanorama-conntrack.rules": "/usr/lib/udev/rules.d/40-scanorama-conntrack.rules",
		"scanorama-conntrack.service":  "/usr/lib/systemd/system/scanorama-conntrack.service",
	} {
		require.Contains(t, release, "- deploy/"+file+"\n")
		require.Contains(t, release, "src: deploy/"+file+"\n        dst: "+dest)
		require.Contains(t, installer, file+"\" "+dest)
	}
	for _, script := range []string{installer, read("packaging/postinstall.sh")} {
		require.Contains(t, script, "sh /usr/lib/scanorama/apply-conntrack.sh")
		require.Contains(t, script, "udevadm control --reload-rules")
	}
	require.Contains(t, read("packaging/postremove.sh"), "udevadm control --reload-rules")
	require.Contains(t, read("scanorama.service"), "scanorama-conntrack.service")
	require.Contains(t, read("scanorama-conntrack.service"), "ExecStart=/bin/sh /usr/lib/scanorama/apply-conntrack.sh")
	require.Contains(t, read("40-scanorama-conntrack.rules"),
		`KERNEL=="nf_conntrack", RUN+="/bin/sh /usr/lib/scanorama/apply-conntrack.sh"`)
}
