package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoad_LoggingOutput(t *testing.T) {
	for value, want := range map[string]string{
		`""`:              "stdout",
		`" "`:             "stdout",
		"STDERR":          "stderr",
		"Stdout":          "stdout",
		"/var/log//A.log": "/var/log/A.log",
		"./stderr":        "./stderr",
		"./STDOUT":        "./STDOUT",
		"STDERR/":         "./STDERR",
		"logs/../Stderr":  "./Stderr",
		"logs/stderr.log": "logs/stderr.log",
	} {
		t.Run(value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			content := "database: {database: x, username: x}\nlogging: {output: " + value + "}\n"
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

			cfg, err := Load(path)
			require.NoError(t, err)
			assert.Equal(t, want, cfg.Logging.Output)
			assert.Empty(t, ValidateLoggingConfig(&cfg.Logging).Warnings)
		})
	}
}
