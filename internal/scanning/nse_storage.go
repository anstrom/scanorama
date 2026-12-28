package scanning

import (
	"context"
	"log/slog"
	"net"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
)

const nseStorageTimeout = 2 * time.Minute

// runNSEDataStorage writes NSE script data from the scan result into the
// port_banners and certificates tables. Runs as a best-effort background
// goroutine after every scan — errors are logged but never propagated.
// stored and observations are the matching slices returned by storeHostResults.
func runNSEDataStorage(database *db.DB, stored []*db.Host, observations []Host) {
	defer func() {
		if r := recover(); r != nil {
			logging.Error("panic in NSE storage goroutine", "error", r)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), nseStorageTimeout)
	defer cancel()

	bannerRepo := db.NewBannerRepository(database)

	for i := range observations {
		h := &observations[i]
		if h.Status != "up" {
			continue
		}
		if !hasNSEData(h) || net.ParseIP(h.Address) == nil {
			continue
		}

		storeHostNSE(ctx, bannerRepo, stored[i].ID, h)
	}
}

// storeHostNSE writes the NSE data of a scanned host's ports, until the address
// changes hands or a pending MAC conflict makes ownership uncertain.
func storeHostNSE(ctx context.Context, bannerRepo *db.BannerRepository, hostID uuid.UUID, h *Host) {
	for i := range h.Ports {
		p := &h.Ports[i]
		if p.NSE == nil {
			continue
		}
		if !storePortNSE(ctx, bannerRepo, hostID, h, p) {
			slog.Default().Info("nse storage: script output dropped, the host moved or has a pending MAC conflict",
				"host_id", hostID, "ip", h.Address)
			return
		}
	}
}

// hasNSEData reports whether any port on the host has NSE output to persist.
func hasNSEData(h *Host) bool {
	for i := range h.Ports {
		if h.Ports[i].NSE != nil {
			return true
		}
	}
	return false
}

// storePortNSE writes the NSE data for a single port to the appropriate tables.
// It returns false if the host lost the address or has a pending MAC conflict.
// Write failures are logged separately.
func storePortNSE(
	ctx context.Context, bannerRepo *db.BannerRepository, hostID uuid.UUID, h *Host, p *Port,
) bool {
	nse, ip := p.NSE, h.Address
	// The scan's snapshot was taken before nmap ran, by this server or by the
	// remote scanner, so a device that came or went since is noticed.
	read := db.EvidenceRead{Snapshot: h.ownershipSnapshot, MAC: h.MACAddress, ObservedAt: h.readAt}

	// Persist http_title, ssh_key_fingerprint, and raw banner into port_banners.
	if nse.Banner != "" || nse.HTTPTitle != "" || nse.SSHKeyFingerprint != "" {
		b := &db.PortBanner{
			HostID:   hostID,
			Port:     int(p.Number),
			Protocol: p.Protocol,

			Read: read,
		}
		if nse.Banner != "" {
			b.RawBanner = &nse.Banner
		}
		if nse.HTTPTitle != "" {
			b.HTTPTitle = &nse.HTTPTitle
		}
		if nse.SSHKeyFingerprint != "" {
			b.SSHKeyFingerprint = &nse.SSHKeyFingerprint
		}
		held, err := bannerRepo.UpsertNSEPortData(ctx, ip, b)
		if !nseHostHeld(held, err, "port banner", b.HostID, b.Port) {
			return false
		}
	}

	// Persist ssl-cert data into the certificates table, which holds TCP ports
	// only: nmap also reads the certificate of a DTLS port.
	if nse.SSLCert != nil && p.Protocol == db.ProtocolTCP {
		cert := nseToDBCert(hostID, int(p.Number), nse.SSLCert)
		cert.Read = read
		held, err := bannerRepo.UpsertCertificate(ctx, ip, cert)
		return nseHostHeld(held, err, "certificate", cert.HostID, cert.Port)
	}
	return true
}

// nseHostHeld returns whether the host held the scanned address when what was
// written. A failed write is logged and does not count as a lost address.
func nseHostHeld(held bool, err error, what string, hostID uuid.UUID, port int) bool {
	if err != nil {
		slog.Default().Warn("nse storage: failed to upsert "+what,
			"host_id", hostID, "port", port, "error", err)
		return true
	}
	return held
}

// nseToDBCert converts NSECertData to a db.Certificate ready for upsert.
func nseToDBCert(hostID uuid.UUID, port int, c *NSECertData) *db.Certificate {
	cert := &db.Certificate{
		HostID: hostID,
		Port:   port,
		SANs:   c.SANs,

		Fingerprint: c.Fingerprint,
	}
	if c.SubjectCN != "" {
		cert.SubjectCN = &c.SubjectCN
	}
	if c.Issuer != "" {
		cert.Issuer = &c.Issuer
	}
	if !c.NotBefore.IsZero() {
		cert.NotBefore = &c.NotBefore
	}
	if !c.NotAfter.IsZero() {
		cert.NotAfter = &c.NotAfter
	}
	if c.KeyType != "" {
		cert.KeyType = &c.KeyType
	}
	return cert
}
