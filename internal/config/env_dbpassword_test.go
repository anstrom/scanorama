package config

import (
	"bytes"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const dbWithoutPassword = "database: {host: localhost, database: d, username: u}\n"

func writeDBPasswordFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "db-password")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestLoad_DBPasswordFile(t *testing.T) {
	tests := []struct {
		name    string
		content string
		config  string
		want    string
	}{
		{"as is", "s3cret", dbWithoutPassword, "s3cret"},
		{"trailing newline", "s3cret\n", dbWithoutPassword, "s3cret"},
		{"trailing whitespace", "s3cret \t\r\n\n", dbWithoutPassword, "s3cret"},
		{"leading and inner whitespace kept", " s3 cret\n", dbWithoutPassword, " s3 cret"},
		{"empty password in the config file", "s3cret\n",
			`database: {host: localhost, database: d, username: u, password: ""}`, "s3cret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SCANORAMA_DB_PASSWORD", "")
			t.Setenv(dbPasswordFileEnv, writeDBPasswordFile(t, tt.content))

			cfg, err := Load(writeEnvTestConfig(t, "config.yaml", tt.config))
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.Database.Password)
		})
	}
}

func TestLoad_SecurityDBPasswordFileErrorsOmitVariableValue(t *testing.T) {
	missing := filepath.Join(t.TempDir(), configMarker)
	// A directory cannot be read, also not by root.
	unreadable := t.TempDir()
	empty := writeDBPasswordFile(t, " \n")
	// A config file with a password does not excuse a broken variable.
	withPassword := "database: {host: localhost, database: d, username: u, password: file-secret}\n"

	tests := []struct {
		name    string
		path    string
		wantErr []string
		wantIs  error
	}{
		{"missing", missing, []string{dbPasswordFileEnv, "read file"}, fs.ErrNotExist},
		{"unreadable", unreadable, []string{dbPasswordFileEnv, "read file"}, nil},
		{"empty", empty, []string{dbPasswordFileEnv, "is empty"}, nil},
	}
	for _, tt := range tests {
		for _, body := range []string{dbWithoutPassword, withPassword} {
			t.Run(tt.name, func(t *testing.T) {
				t.Setenv("SCANORAMA_DB_PASSWORD", "")
				t.Setenv(dbPasswordFileEnv, tt.path)

				_, err := Load(writeEnvTestConfig(t, "config.yaml", body))
				require.Error(t, err)
				for _, want := range tt.wantErr {
					assert.ErrorContains(t, err, want)
				}
				if tt.wantIs != nil {
					assert.ErrorIs(t, err, tt.wantIs)
				}
				assert.NotContains(t, err.Error(), "file-secret")
				assert.NotContains(t, err.Error(), tt.path)
				assert.NotContains(t, err.Error(), "ZXQ")
			})
		}
	}
}

func TestLoad_DBPasswordAndPasswordFileConflict(t *testing.T) {
	t.Setenv("SCANORAMA_DB_PASSWORD", "env-secret")
	t.Setenv(dbPasswordFileEnv, writeDBPasswordFile(t, "mounted-secret"))

	_, err := Load(writeEnvTestConfig(t, "config.yaml", dbWithoutPassword))
	require.ErrorContains(t, err, "SCANORAMA_DB_PASSWORD and SCANORAMA_DB_PASSWORD_FILE are both set")
	assert.NotContains(t, err.Error(), "env-secret")
	assert.NotContains(t, err.Error(), "mounted-secret")
}

func TestLoad_ConfigFileWinsOverDBPasswordFile(t *testing.T) {
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	t.Setenv("SCANORAMA_DB_PASSWORD", "")
	t.Setenv(dbPasswordFileEnv, writeDBPasswordFile(t, "mounted-secret"))

	cfg, err := Load(writeEnvTestConfig(t, "config.yaml",
		"database: {host: localhost, database: d, username: u, password: file-secret}\n"))
	require.NoError(t, err)
	assert.Equal(t, "file-secret", cfg.Database.Password)
	assert.Contains(t, logged.String(), "variable=SCANORAMA_DB_PASSWORD_FILE")
	assert.NotContains(t, logged.String(), "secret")
}
