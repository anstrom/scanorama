package handlers

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/db"
)

// coverageIntPtr returns a pointer to an int.
func coverageIntPtr(i int) *int { return &i }

// coverageStrPtr returns a pointer to a string.

// makeTestHost returns a minimal *db.Host suitable for unit tests.
func makeTestHost() *db.Host {
	return &db.Host{
		ID:        uuid.New(),
		IPAddress: db.IPAddr{IP: net.ParseIP("10.0.0.1")},
		Status:    "up",
		FirstSeen: time.Now(),
		LastSeen:  time.Now(),
	}
}

// ── populateOSFields ──────────────────────────────────────────────────────────

func TestPopulateResponseTimeFields(t *testing.T) {
	t.Run("all time fields populated", func(t *testing.T) {
		host := makeTestHost()
		host.ResponseTimeMS = coverageIntPtr(42)
		host.TimeoutCount = 3

		r := &HostResponse{}
		populateResponseTimeFields(r, host)

		assert.NotNil(t, r.ResponseTimeMS)
		assert.Equal(t, 42, *r.ResponseTimeMS)
		assert.Equal(t, 3, r.TimeoutCount)
	})

	t.Run("timeout count populated", func(t *testing.T) {
		host := makeTestHost()
		// ResponseTimeMS left nil; only TimeoutCount set.
		host.TimeoutCount = 5

		r := &HostResponse{}
		populateResponseTimeFields(r, host)

		assert.Nil(t, r.ResponseTimeMS)
		assert.Equal(t, 5, r.TimeoutCount)
	})

	t.Run("nil pointers: nothing set", func(t *testing.T) {
		host := makeTestHost()
		// ResponseTimeMS == nil, TimeoutCount == 0 (zero value).

		r := &HostResponse{}
		populateResponseTimeFields(r, host)

		assert.Nil(t, r.ResponseTimeMS)
		assert.Equal(t, 0, r.TimeoutCount)
	})
}
