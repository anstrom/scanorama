package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateConfigPermissions(t *testing.T) {
	tests := []struct {
		name    string
		mode    os.FileMode
		wantErr string
	}{
		{name: "owner only", mode: 0o600},
		{name: "owner read-only", mode: 0o400},
		// The packaged layout: root:scanorama 0640, read by the service's group.
		{name: "group-readable (packaged /etc/scanorama/config.yaml)", mode: 0o640},
		{name: "world-readable", mode: 0o644, wantErr: "world-readable or writable"},
		{name: "world-readable only", mode: 0o604, wantErr: "world-readable or writable"},
		{name: "world-writable", mode: 0o602, wantErr: "world-readable or writable"},
		{name: "world and group writable", mode: 0o666, wantErr: "world-readable or writable"},
		{name: "group-writable", mode: 0o660, wantErr: "group-writable"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))
			require.NoError(t, os.Chmod(path, tt.mode))
			info, err := os.Stat(path)
			require.NoError(t, err)

			err = validateConfigPermissions(info)

			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

const minimalConfig = "database:\n  database: scanorama\n  username: scanorama\n"

// The regression this guards: the packaged layout installs the config as 0640,
// and Load must accept it end to end.
func TestLoad_AcceptsGroupReadableConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(minimalConfig), 0o600))
	require.NoError(t, os.Chmod(path, 0o640))

	_, err := Load(path)

	assert.NoError(t, err)
}

func TestLoad_RejectsWorldReadableConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(minimalConfig), 0o600))
	require.NoError(t, os.Chmod(path, 0o644))

	_, err := Load(path)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "insecure config file permissions")
}
