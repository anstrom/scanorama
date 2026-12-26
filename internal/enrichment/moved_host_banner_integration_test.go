//go:build integration && !race

package enrichment

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// A host can lose its address while the banner pass grabs its ports. What the
// ports answer from then on is another device's, whichever way the banner is
// grabbed and stored (#1940).
func TestBannerGrabber_EnrichHosts_AddressChangedDuringGrab(t *testing.T) {
	_, https := splitAddr(t, startHTTPSServer(t))
	// No HTTP over TLS: grabbed with a handshake of its own.
	tlsOnlyAddr, _ := startTLSServer(t)
	_, tlsOnly := splitAddr(t, tlsOnlyAddr)
	_, plain := splitAddr(t, startTCPServer(t, "220 files.example.com ready\r\n"))
	_, ssh := splitAddr(t, startSSHServer(t))
	_, page := splitAddr(t, startPlainHTTP(servePage)(t))
	_, unknown := splitAddr(t, startTCPServer(t, "hello\r\n"))
	treatAsTLSPort(t, https)
	treatAsTLSPort(t, tlsOnly)
	ports := []PortInfo{
		{Number: https, Service: serviceHTTPS},
		{Number: tlsOnly, Service: "imaps"},
		{Number: plain, Service: serviceFTP},
		{Number: ssh, Service: serviceSSH},
		{Number: page, Service: serviceHTTP},
		{Number: unknown}, // gets the extended probe
	}

	for name, tc := range addressChanges {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			database, target := bannerHostFixture(t)
			change := sync.OnceFunc(changeAddress(t, database, target.HostID, tc.update))
			target.Ports = append([]PortInfo(nil), ports...)

			repo := db.NewBannerRepository(database)
			logger, logs := bufferLogger()
			g := NewBannerGrabber(repo, logger, "")
			g.mapAddr = func(addr string) string {
				change()
				return onLoopback(addr)
			}
			g.EnrichHosts(ctx, []BannerTarget{target})

			banners, err := repo.ListPortBanners(ctx, target.HostID)
			require.NoError(t, err)
			certs, err := repo.ListCertificates(ctx, target.HostID)
			require.NoError(t, err)
			probed, err := repo.IsExtendedProbeDone(ctx, target.HostID, unknown)
			require.NoError(t, err)
			if tc.kept {
				assert.Len(t, banners, len(ports))
				assert.Len(t, certs, 2)
			} else {
				assert.Empty(t, banners)
				assert.Empty(t, certs)
			}
			assert.Equal(t, tc.kept, probed, "extended probe recorded")
			assertDropLogged(t, logs.String(), target.HostID, !tc.kept)
		})
	}
}
