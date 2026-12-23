package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Exercise only the shared helper in a temporary directory. Neither installer
// nor any test command should print the generated key.
func provisionKey(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("sh", "-x", "ensure-secret-key.sh", path).CombinedOutput()
	require.NoError(t, err)
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	require.False(t, regexp.MustCompile(`[[:xdigit:]]{64}`).Match(out), "key appeared in output")
	return string(contents)
}

func TestInstallSecretKey(t *testing.T) {
	valid := regexp.MustCompile(`^\n?SCANORAMA_SECRET_KEY=[a-f0-9]{64}\n$`)
	for _, initial := range []string{"", "# SCANORAMA_SECRET_KEY=comment\nOTHER=value"} {
		path := filepath.Join(t.TempDir(), "env")
		if initial != "" {
			require.NoError(t, os.WriteFile(path, []byte(initial), 0o600))
		}
		first := provisionKey(t, path)
		require.True(t, strings.HasPrefix(first, initial))
		require.True(t, valid.MatchString(first[len(initial):]))
		require.True(t, first == provisionKey(t, path), "upgrade changed the env file")
	}
}

func TestPreserveSecretKey(t *testing.T) {
	for _, line := range []string{
		"SCANORAMA_SECRET_KEY=",
		"  SCANORAMA_SECRET_KEY=previous",
		"SCANORAMA_SECRET_KEY  = previous",
		"export SCANORAMA_SECRET_KEY=previous",
		"  export\tSCANORAMA_SECRET_KEY \t=previous",
	} {
		path := filepath.Join(t.TempDir(), "env")
		initial := "OTHER=value\n" + line
		require.NoError(t, os.WriteFile(path, []byte(initial), 0o600))
		require.True(t, initial == provisionKey(t, path), "changed existing assignment")
	}
}

func TestManagedKeyIsReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env")
	require.NoError(t, os.WriteFile(path, []byte("SCANORAMA_SECRET_KEY=managed\n"), 0o400))
	require.NoError(t, exec.Command("sh", "ensure-secret-key.sh", path).Run())
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o400), info.Mode().Perm())
}

func TestSystemdSecretKey(t *testing.T) {
	// Avoid inspecting a real installation's drop-ins on the test host.
	dir := t.TempDir()
	const mock = `#!/bin/sh
case "$*" in
  "show -p Environment --value scanorama-test.service") printf '%s\n' "$TEST_ENVIRONMENT" ;;
  "show -p EnvironmentFiles --value scanorama-test.service") printf '%s\n' "$TEST_FILES" ;;
  *) exit 1 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "systemctl"), []byte(mock), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	key := strings.Repeat("b", 64)
	other := filepath.Join(dir, "managed env")
	require.NoError(t, os.WriteFile(other, []byte(" export SCANORAMA_SECRET_KEY = "+key), 0o400))

	for _, tc := range []struct {
		name, environment, files string
		generate                 bool
	}{
		{"unit drop-in", "ONE=1 SCANORAMA_SECRET_KEY=" + key + " TWO=2", "", false},
		{"other file", "ONE=1", dir + "/missing (ignore_errors=yes)\n" + other + " (ignore_errors=no)", false},
		{"file glob", "", dir + "/managed* (ignore_errors=yes)", false},
		{"unrelated variables", "OTHER_SCANORAMA_SECRET_KEY=" + key, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEST_ENVIRONMENT", tc.environment)
			t.Setenv("TEST_FILES", tc.files)
			path := filepath.Join(t.TempDir(), "env")
			cmd := exec.Command("sh", "-x", "ensure-secret-key.sh", path, "scanorama-test.service")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err)
			require.False(t, regexp.MustCompile(`[[:xdigit:]]{64}`).Match(out), "key appeared in output")
			if tc.generate {
				require.FileExists(t, path)
			} else {
				require.NoFileExists(t, path)
			}
		})
	}
}
