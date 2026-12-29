package db

import (
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The values are read back with lib/pq's own parser.
func TestConfigDSNKeepsValues(t *testing.T) {
	passwords := map[string]string{
		"plain":         "secret",
		"spaces":        " s3 cret ",
		"backslash":     `pa\ss`,
		"quote":         `it's`,
		"key and value": "correct horse=battery",
		"two lines":     "first\nsecond",
		"empty":         "",
	}
	for name, password := range passwords {
		t.Run(name, func(t *testing.T) {
			cfg := Config{
				Host: "db.example.com", Port: 5433, Database: "scan orama",
				Username: `o'brien`, Password: password, SSLMode: "disable",
			}

			parsed, err := pq.NewConfig(cfg.dsn())

			require.NoError(t, err)
			assert.Equal(t, password, parsed.Password)
			assert.Equal(t, cfg.Host, parsed.Host)
			assert.Equal(t, cfg.Database, parsed.Database)
			assert.Equal(t, cfg.Username, parsed.User)
			assert.Equal(t, pq.SSLMode("disable"), parsed.SSLMode)
			assert.Equal(t, "public", parsed.Runtime["search_path"])
			assert.NotContains(t, parsed.Runtime, "horse")
		})
	}
}
