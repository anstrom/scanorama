//go:build integration

package db

import (
	"context"
	stderrors "errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tlsDataHost inserts a host, with an address of its own, and removes it
// afterwards.
func tlsDataHost(t *testing.T, database *DB) (id uuid.UUID, ip string) {
	t.Helper()
	id = uuid.New()
	ip = "2001:db8:" + id.String()[:4] + ":" + id.String()[4:8] + "::61"
	_, err := database.ExecContext(context.Background(),
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')`, id, ip)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
	})
	return id, ip
}

// storeTLSData stores a certificate and an https banner for a port.
func storeTLSData(t *testing.T, repo *BannerRepository, hostID uuid.UUID, ip string, port int) {
	t.Helper()
	ctx := context.Background()
	cn, https, title, redirect, status := "web.example.com", "https", "TLS page", "https://192.0.2.1/", int16(200)
	requireHeld(t)(repo.UpsertCertificate(ctx, ip, &Certificate{HostID: hostID, Port: port, SubjectCN: &cn}))
	requireHeld(t)(repo.UpsertHTTPPortData(ctx, ip, &PortBanner{
		HostID: hostID, Port: port, Protocol: ProtocolTCP, Service: &https, HTTPTitle: &title,
		HTTPRedirect: &redirect, HTTPStatusCode: &status, HTTPResponseHeaders: JSONB(`{"Server":"old"}`),
	}))
}

func plainBanner(hostID uuid.UUID, port int, service string) *PortBanner {
	return &PortBanner{HostID: hostID, Port: port, Protocol: ProtocolTCP, Service: &service}
}

// portRows returns a host's certificates and banners by port.
func portRows(t *testing.T, repo *BannerRepository, hostID uuid.UUID) (
	byPort map[int]*Certificate, bannerByPort map[int]*PortBanner,
) {
	t.Helper()
	certs, err := repo.ListCertificates(context.Background(), hostID)
	require.NoError(t, err)
	byPort = make(map[int]*Certificate, len(certs))
	for _, c := range certs {
		byPort[c.Port] = c
	}
	banners, err := repo.ListPortBanners(context.Background(), hostID)
	require.NoError(t, err)
	bannerByPort = make(map[int]*PortBanner, len(banners))
	for _, b := range banners {
		bannerByPort[b.Port] = b
	}
	return byPort, bannerByPort
}

// TestReplaceTLSData_OnlyGivenHostAndPort checks that a replacement takes one
// port's certificate and what is left of its https page, that it can be
// repeated, and that a DNS lookup finishing afterwards does not bring the
// certificate back.
func TestReplaceTLSData_OnlyGivenHostAndPort(t *testing.T) {
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()
	repo := NewBannerRepository(database)

	hostID, ip := tlsDataHost(t, database)
	otherID, otherIP := tlsDataHost(t, database)
	storeTLSData(t, repo, hostID, ip, 443)
	storeTLSData(t, repo, hostID, ip, 2222)
	storeTLSData(t, repo, hostID, ip, 8443)
	storeTLSData(t, repo, otherID, otherIP, 443)
	before, _ := portRows(t, repo, hostID)

	for range 2 {
		outcome, err := repo.ReplaceTLSWithHTTP(ctx, ip, time.Now(), plainBanner(hostID, 443, "http"))
		require.NoError(t, err)
		assert.Equal(t, TLSReplaced, outcome)
	}
	outcome, err := repo.ReplaceTLSWithSSH(ctx, ip, time.Now(), plainBanner(hostID, 2222, "ssh"))
	require.NoError(t, err)
	assert.Equal(t, TLSReplaced, outcome)
	updated, err := repo.SetCertificateDNSNames(ctx, ip, before[443], []string{"web.example.com"})
	require.NoError(t, err)
	assert.False(t, updated)

	certs, banners := portRows(t, repo, hostID)
	assert.Len(t, certs, 1)
	assert.Contains(t, certs, 8443)
	for port, service := range map[int]string{443: "http", 2222: "ssh"} {
		b := banners[port]
		require.NotNil(t, b, port)
		assert.Equal(t, service, *b.Service)
		assert.Nil(t, b.HTTPTitle, port)
		assert.Nil(t, b.HTTPStatusCode, port)
		assert.Nil(t, b.HTTPRedirect, port)
		assert.Nil(t, b.HTTPResponseHeaders, port)
	}
	require.NotNil(t, banners[8443])
	assert.Equal(t, "TLS page", *banners[8443].HTTPTitle)
	certs, _ = portRows(t, repo, otherID)
	assert.Len(t, certs, 1, "another host's certificate must stay")
}

// TestReplaceTLSData_KeepsNewerCertificate checks that a certificate written
// since the grab began stops the replacement, while a banner row that only
// nmap's scripts wrote to since does not, and keeps what they wrote.
func TestReplaceTLSData_KeepsNewerCertificate(t *testing.T) {
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()
	repo := NewBannerRepository(database)
	hostID, ip := tlsDataHost(t, database)

	grabStarted := time.Now()
	storeTLSData(t, repo, hostID, ip, 443)
	outcome, err := repo.ReplaceTLSWithHTTP(ctx, ip, grabStarted, plainBanner(hostID, 443, "http"))
	require.NoError(t, err)
	assert.Equal(t, TLSDataNewer, outcome)
	certs, banners := portRows(t, repo, hostID)
	assert.Contains(t, certs, 443)
	assert.Equal(t, "https", *banners[443].Service)

	storeTLSData(t, repo, hostID, ip, 8443)
	grabStarted = time.Now()
	title := "Title from nmap"
	requireHeld(t)(repo.UpsertNSEPortData(ctx, ip, &PortBanner{
		HostID: hostID, Port: 8443, Protocol: ProtocolTCP, HTTPTitle: &title}))
	outcome, err = repo.ReplaceTLSWithHTTP(ctx, ip, grabStarted, plainBanner(hostID, 8443, "http"))
	require.NoError(t, err)
	assert.Equal(t, TLSReplaced, outcome)
	certs, banners = portRows(t, repo, hostID)
	assert.NotContains(t, certs, 8443)
	assert.Equal(t, "http", *banners[8443].Service)
	assert.Equal(t, title, *banners[8443].HTTPTitle)
	assert.Nil(t, banners[8443].HTTPRedirect)
}

// TestReplaceTLSData_HostLeftAddress checks that nothing changes for a host that
// no longer holds the probed address.
func TestReplaceTLSData_HostLeftAddress(t *testing.T) {
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()
	repo := NewBannerRepository(database)

	for name, leave := range map[string]string{
		"moved":   `UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1`,
		"vacated": `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`,
		"deleted": `DELETE FROM hosts WHERE id = $1`,
	} {
		hostID, ip := tlsDataHost(t, database)
		storeTLSData(t, repo, hostID, ip, 443)
		_, err := database.ExecContext(ctx, leave, hostID)
		require.NoError(t, err)

		outcome, err := repo.ReplaceTLSWithSSH(ctx, ip, time.Now(), plainBanner(hostID, 443, "ssh"))

		require.NoError(t, err, name)
		assert.Equal(t, TLSHostMoved, outcome, name)
		if name != "deleted" {
			certs, banners := portRows(t, repo, hostID)
			assert.Contains(t, certs, 443, name)
			assert.Equal(t, "https", *banners[443].Service, name)
		}
	}
}

// TestReplaceTLSData_FailedBannerKeepsCertificate checks that the certificate
// stays when the new banner cannot be stored.
func TestReplaceTLSData_FailedBannerKeepsCertificate(t *testing.T) {
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	repo := NewBannerRepository(database)
	hostID, ip := tlsDataHost(t, database)
	storeTLSData(t, repo, hostID, ip, 443)
	tooLong := strings.Repeat("x", 101) // port_banners.service is varchar(100)

	_, err := repo.ReplaceTLSWithHTTP(context.Background(), ip, time.Now(), plainBanner(hostID, 443, tooLong))

	require.Error(t, err)
	certs, banners := portRows(t, repo, hostID)
	assert.Contains(t, certs, 443)
	require.NotNil(t, banners[443])
	assert.Equal(t, "https", *banners[443].Service)
	assert.Equal(t, "TLS page", *banners[443].HTTPTitle)
}

func TestTLSDataStored(t *testing.T) {
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()
	repo := NewBannerRepository(database)

	hostID, ip := tlsDataHost(t, database)
	storeTLSData(t, repo, hostID, ip, 443)
	cn, https := "web.example.com", "https"
	requireHeld(t)(repo.UpsertCertificate(ctx, ip, &Certificate{HostID: hostID, Port: 25, SubjectCN: &cn}))
	requireHeld(t)(repo.UpsertPortBanner(ctx, ip, plainBanner(hostID, 8443, https)))
	guessed := plainBanner(hostID, 9443, https)
	guessed.ServiceGuessed = true
	requireHeld(t)(repo.UpsertPortBanner(ctx, ip, guessed))
	udp := plainBanner(hostID, 10443, https)
	udp.Protocol = "udp"
	requireHeld(t)(repo.UpsertPortBanner(ctx, ip, udp))
	requireHeld(t)(repo.UpsertPortBanner(ctx, ip, plainBanner(hostID, 8080, "http")))

	for port, want := range map[int][2]bool{
		443: {true, true}, 25: {true, false}, 8443: {false, true},
		9443: {}, 10443: {}, 8080: {}, 80: {},
	} {
		certificate, httpsBanner, err := repo.TLSDataStored(ctx, hostID, port)
		require.NoError(t, err, port)
		assert.Equal(t, want, [2]bool{certificate, httpsBanner}, port)
	}
}

// TestReplaceTLSData_WithOtherEnrichment runs a replacement together with what
// else writes to the host after a scan: banner, certificate, DNS and mDNS
// enrichment, nmap's script output and edits of the host. All of them lock the
// host row before the rows that belong to it, or hold no lock while they wait, so
// PostgreSQL must not find a deadlock.
func TestReplaceTLSData_WithOtherEnrichment(t *testing.T) {
	const (
		rounds = 100
		port   = 443
	)
	database := connectTestDB(t)
	t.Cleanup(func() { _ = database.Close() })
	repo, dnsRepo := NewBannerRepository(database), NewDNSRepository(database)
	hostRepo, deviceRepo := NewHostRepository(database), NewDeviceRepository(database)
	hostID, ip := tlsDataHost(t, database)
	addr := IPAddr{IP: net.ParseIP(ip)}
	cn, https, title, notes := "web.example.com", "https", "Page", "edited"

	held := func(held bool, err error) error {
		assert.True(t, held || err != nil, "the host holds its address all the time")
		return err
	}
	replace := func(ctx context.Context) error {
		outcome, err := repo.ReplaceTLSWithHTTP(ctx, ip, time.Now(), plainBanner(hostID, port, "http"))
		assert.NotEqual(t, TLSHostMoved, outcome)
		return err
	}
	writeDNS := func(ctx context.Context) error {
		written, err := dnsRepo.UpsertDNSRecords(ctx, hostID, addr, []DNSRecord{{RecordType: "PTR", Value: cn}})
		assert.True(t, written || err != nil)
		return err
	}
	writers := map[string]func(context.Context) error{
		"replace with HTTP": replace,
		"replace again":     replace,
		"replace with SSH": func(ctx context.Context) error {
			_, err := repo.ReplaceTLSWithSSH(ctx, ip, time.Now(), plainBanner(hostID, port, "ssh"))
			return err
		},
		"certificate": func(ctx context.Context) error {
			return held(repo.UpsertCertificate(ctx, ip, &Certificate{HostID: hostID, Port: port, SubjectCN: &cn}))
		},
		"https banner": func(ctx context.Context) error {
			return held(repo.UpsertHTTPPortData(ctx, ip, plainBanner(hostID, port, https)))
		},
		"script output": func(ctx context.Context) error {
			return held(repo.UpsertNSEPortData(ctx, ip, &PortBanner{
				HostID: hostID, Port: port, Protocol: ProtocolTCP, HTTPTitle: &title,
			}))
		},
		"DNS records":       writeDNS,
		"DNS records again": writeDNS,
		"PTR hostname": func(ctx context.Context) error {
			host, err := hostRepo.GetByIP(ctx, addr)
			if err != nil {
				return err
			}
			name := cn
			if host.Hostname != nil {
				name = ""
			}
			_, err = hostRepo.SetPTRHostname(ctx, host, name)
			return err
		},
		"mDNS name": func(ctx context.Context) error {
			return held(deviceRepo.UpdateMDNSInfo(ctx, hostID, addr, MDNSInfo{Name: "web"}))
		},
		"host edit": func(ctx context.Context) error {
			_, err := hostRepo.UpdateHost(ctx, hostID, UpdateHostInput{Notes: &notes})
			return err
		},
	}
	database.SetMaxOpenConns(len(writers))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	var wg sync.WaitGroup
	for name, write := range writers {
		wg.Go(func() {
			for range rounds {
				if err := write(ctx); err != nil {
					t.Errorf("%s: %v (cause: %v)", name, err, stderrors.Unwrap(err))
					return
				}
			}
		})
	}
	wg.Wait()

	// The host still accepts a replacement, which leaves only the new banner.
	outcome, err := repo.ReplaceTLSWithHTTP(ctx, ip, time.Now(), plainBanner(hostID, port, "http"))
	require.NoError(t, err)
	assert.Equal(t, TLSReplaced, outcome)
	certs, banners := portRows(t, repo, hostID)
	assert.Empty(t, certs)
	require.Contains(t, banners, port)
	assert.Equal(t, "http", *banners[port].Service)
}
