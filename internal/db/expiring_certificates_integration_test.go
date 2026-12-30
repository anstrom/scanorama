//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestListExpiringCertificatesWithHosts_UnmaskedIP checks that the host's
// address comes back without the /32 or /128 netmask that casting an inet
// column to text would include (#1365).
func TestListExpiringCertificatesWithHosts_UnmaskedIP(t *testing.T) {
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()

	cases := []struct{ ip, want string }{
		{"192.0.2.1", "192.0.2.1"},
		{"2001:db8::1", "2001:db8::1"},
	}
	ids := make([]uuid.UUID, 0, len(cases))
	t.Cleanup(func() {
		for _, id := range ids {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM certificates WHERE host_id = $1`, id)
			_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
		}
	})

	repo := NewBannerRepository(database)
	notAfter := time.Now().UTC().Add(5 * 24 * time.Hour)
	for _, c := range cases {
		id := uuid.New()
		ids = append(ids, id)
		_, err := database.ExecContext(ctx,
			`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')`, id, c.ip)
		require.NoError(t, err)
		requireHeld(t)(repo.UpsertCertificate(ctx, c.ip, &Certificate{
			HostID: id, Port: 443, NotAfter: &notAfter,
		}))
	}

	got, err := repo.ListExpiringCertificatesWithHosts(ctx, 30)
	require.NoError(t, err)

	byHost := map[string]string{}
	for _, e := range got {
		byHost[e.HostID] = e.HostIP
	}
	for i, c := range cases {
		assert.Equal(t, c.want, byHost[ids[i].String()], "host %s", c.ip)
	}
}

// TestListExpiringCertificatesWithHosts_Expired checks that a certificate,
// expired (#1752) or expiring (#1905), stays listed until a later observation
// shows that nothing serves it: its port is closed or its host is gone.
func TestListExpiringCertificatesWithHosts_Expired(t *testing.T) {
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()
	repo := NewBannerRepository(database)

	// One job per scan in the longest history: a job holds one row per port.
	jobs := []uuid.UUID{uuid.New(), uuid.New()}
	for _, jobID := range jobs {
		_, err := database.ExecContext(ctx, `
			INSERT INTO scan_jobs (id, status, started_at, completed_at)
			VALUES ($1, 'completed', NOW(), NOW())`, jobID)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM scan_jobs WHERE id = $1`, jobID)
		})
	}

	// Neither duration is a whole number of days, so rounding down shows.
	const (
		expired  = -12 * time.Hour
		expiring = 36 * time.Hour
		tooFar   = 60 * 24 * time.Hour
	)
	type portScan struct {
		state      string
		noProtocol bool
		undated    bool
	}
	open := portScan{state: "open"}
	closed := portScan{state: "closed"}
	cases := []struct {
		name       string
		ip         string
		hostStatus string // empty uses the column default ('unknown')
		expiresIn  time.Duration
		scans      []portScan // oldest first
		listed     bool
	}{
		{"expired, port open", "192.0.2.11", "up", expired, []portScan{open}, true},
		{"expired, never port scanned", "192.0.2.12", "up", expired, nil, true},
		{"expired, port filtered", "192.0.2.13", "down", expired, []portScan{{state: "filtered"}}, true},
		{"expired, port since closed", "192.0.2.14", "up", expired, []portScan{open, closed}, false},
		{"expired, host gone", "192.0.2.15", "gone", expired, []portScan{open}, false},
		{"expiring, port since closed", "192.0.2.16", "up", expiring, []portScan{open, closed}, false},
		{"expiring, port open", "192.0.2.22", "up", expiring, []portScan{open}, true},
		{"expiring, host gone", "192.0.2.23", "gone", expiring, []portScan{open}, false},
		{"expiring, never port scanned", "192.0.2.24", "up", expiring, nil, true},
		{"beyond the window", "192.0.2.17", "up", tooFar, []portScan{open}, false},
		{"expired, port reopened", "192.0.2.18", "up", expired, []portScan{closed, open}, true},
		{"expired, closed without a protocol", "192.0.2.19", "up", expired,
			[]portScan{open, {state: "closed", noProtocol: true}}, false},
		{"expired, undated closed row", "192.0.2.20", "up", expired,
			[]portScan{open, {state: "closed", undated: true}}, true},
		{"expired, host status unset", "192.0.2.21", "", expired, []portScan{open}, true},
	}

	ids := make(map[string]string, len(cases))
	for _, c := range cases {
		id := uuid.New()
		ids[c.name] = id.String()
		var err error
		if c.hostStatus == "" {
			_, err = database.ExecContext(ctx,
				`INSERT INTO hosts (id, ip_address) VALUES ($1, $2)`, id, c.ip)
		} else {
			_, err = database.ExecContext(ctx,
				`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, $3)`, id, c.ip, c.hostStatus)
		}
		require.NoError(t, err, c.name)
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
		})
		notAfter := time.Now().UTC().Add(c.expiresIn)
		requireHeld(t)(repo.UpsertCertificate(ctx, c.ip, &Certificate{HostID: id, Port: 443, NotAfter: &notAfter}))
		for i, s := range c.scans {
			protocol := "tcp"
			if s.noProtocol {
				protocol = ""
			}
			var scannedAt *time.Time
			if !s.undated {
				at := time.Now().UTC().Add(time.Duration(i-len(c.scans)) * time.Hour)
				scannedAt = &at
			}
			_, err = database.ExecContext(ctx, `
				INSERT INTO port_scans (job_id, host_id, port, protocol, state, scanned_at)
				VALUES ($1, $2, 443, NULLIF($3, ''), $4, $5)`, jobs[i], id, protocol, s.state, scannedAt)
			require.NoError(t, err, c.name)
		}
	}

	got, err := repo.ListExpiringCertificatesWithHosts(ctx, 30)
	require.NoError(t, err)
	byHost := map[string]ExpiringCertificate{}
	for _, e := range got {
		byHost[e.HostID] = e
	}
	for _, c := range cases {
		cert, listed := byHost[ids[c.name]]
		assert.Equal(t, c.listed, listed, c.name)
		if listed {
			assert.WithinDuration(t, time.Now(), cert.ScannedAt, time.Minute, c.name)
			// Days are rounded down: 12 hours past expiry is -1, not 0.
			wantDays := map[time.Duration]int{expired: -1, expiring: 1}[c.expiresIn]
			assert.Equal(t, wantDays, cert.DaysLeft, c.name)
		}
	}
}
