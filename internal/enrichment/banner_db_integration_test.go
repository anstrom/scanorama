//go:build integration

package enrichment

import (
	"context"
	"log/slog"
	"net"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/test/helpers"
)

type delayedDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c *delayedDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }

func TestExtendedProbeDeadlineWithDelayedCancellation(t *testing.T) {
	repo, target := bannerDatabaseFixture(t)
	read, err := repo.BeginRead(t.Context())
	require.NoError(t, err)
	target.read = read
	ctx := &delayedDeadlineContext{Context: t.Context(), deadline: time.Now().Add(time.Minute)}
	addr := startTCPServer(t, "")
	g := NewBannerGrabber(repo, newTestLogger(), "")
	g.mapAddr = func(string) string {
		// The socket's deadline becomes due while the parent still reports no cancellation.
		ctx.deadline = time.Now().Add(-time.Nanosecond)
		return addr
	}
	const port = 12000
	g.probeUnknown(ctx, target, port, &pendingBannerGrab{
		attempted: serviceHTTPS, triedHTTP: true, triedSSH: true,
	})
	require.NoError(t, ctx.Err())
	status, err := repo.ExtendedProbeStatus(t.Context(), target.HostID, target.IP, port)
	require.NoError(t, err)
	assert.False(t, status.Done, "the deadline cut the probe short")
}

func bannerDatabaseFixture(t *testing.T) (*db.BannerRepository, BannerTarget) {
	t.Helper()
	database, target := bannerHostFixture(t)
	return db.NewBannerRepository(database), target
}

// bannerHostFixture returns a new host, with an address of its own, and removes
// it afterwards.
func bannerHostFixture(t *testing.T) (*db.DB, BannerTarget) {
	t.Helper()
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := context.Background()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	id := uuid.New()
	ip := "2001:db8:" + id.String()[:4] + ":" + id.String()[4:8] + "::22"
	_, err = database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address) VALUES ($1, $2)`, id, ip)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, id)
		assert.NoError(t, err)
	})
	return database, BannerTarget{HostID: id, IP: ip}
}

// onLoopback is a mapAddr that connects to the same port on loopback.
func onLoopback(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return net.JoinHostPort("127.0.0.1", port)
}

// requireHeld fails the test unless a conditional write of a probed answer found
// the host at its address: requireHeld(t)(repo.UpsertPortBanner(...)).
func requireHeld(t *testing.T) func(held bool, err error) {
	t.Helper()
	return func(held bool, err error) {
		t.Helper()
		require.NoError(t, err)
		require.True(t, held, "the host must hold the address")
	}
}

func TestBannerRepository_StoresSSHAndHTTPFieldsWithBinaryBytes(t *testing.T) {
	repo, target := bannerDatabaseFixture(t)
	ctx := context.Background()
	raw, version, fingerprint := "SSH Device\x00-\xe9", "Device\x00-\xe9", "SHA256:test-fingerprint"
	requireHeld(t)(repo.UpsertSSHPortData(ctx, target.IP, &db.PortBanner{
		HostID: target.HostID, Port: 22, Protocol: db.ProtocolTCP, RawBanner: &raw, Version: &version,
		SSHKeyFingerprint: &fingerprint,
	}))
	redirect, title, status := "http://192.0.2.1/?q=\xe9", "Example", int16(302)
	requireHeld(t)(repo.UpsertPortBanner(ctx, target.IP, &db.PortBanner{
		HostID: target.HostID, Port: 80, Protocol: db.ProtocolTCP, HTTPRedirect: &redirect,
		HTTPTitle: &title, HTTPStatusCode: &status,
	}))
	rows, err := repo.ListPortBanners(ctx, target.HostID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "SSH Device-�", *rows[0].RawBanner)
	assert.Equal(t, fingerprint, *rows[0].SSHKeyFingerprint)
	assert.Equal(t, "http://192.0.2.1/?q=�", *rows[1].HTTPRedirect)
	assert.Equal(t, title, *rows[1].HTTPTitle)
	assert.Equal(t, status, *rows[1].HTTPStatusCode)
}

func TestBannerGrabber_StoresBinaryBanners(t *testing.T) {
	repo, target := bannerDatabaseFixture(t)
	grabber := NewBannerGrabber(repo, slog.Default(), "")
	for _, tc := range []struct {
		service, banner, readable string
		port                      int
	}{
		{service: "MySQL", banner: "J\x00\x00\x00\x0a8.0.36\x00", readable: "8.0.36", port: 3306},
		{service: "Telnet", banner: "\xff\xfd\x18\xff\xfd\x20\r\nlogin: ", readable: "login:", port: 23},
	} {
		t.Run(tc.service, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = ln.Close() })
			go func() {
				conn, err := ln.Accept()
				if err == nil {
					_, _ = conn.Write([]byte(tc.banner))
					_ = conn.Close()
				}
			}()
			ctx := context.Background()
			grabber.grabPlain(ctx, target, tc.port, ln.Addr().String(), tlsData{})
			rows, err := repo.ListPortBanners(ctx, target.HostID)
			require.NoError(t, err)
			for _, row := range rows {
				if row.Port != tc.port {
					continue
				}
				require.NotNil(t, row.RawBanner)
				assert.True(t, utf8.ValidString(*row.RawBanner))
				assert.NotContains(t, *row.RawBanner, "\x00")
				assert.Contains(t, *row.RawBanner, tc.readable)
				require.NotNil(t, row.Service)
				assert.Equal(t, tc.service, *row.Service)
				return
			}
			t.Fatalf("no stored banner for port %d", tc.port)
		})
	}
}
