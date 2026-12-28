package services

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/products"
)

// ActiveCatalog returns the immutable catalog currently used by local rule previews.
func (s *PrivateCatalogService) ActiveCatalog() *products.Catalog {
	return s.store.Snapshot().Catalog
}

// ActiveDiagnostics reports what the active catalog leaves out or replaces.
func (s *PrivateCatalogService) ActiveDiagnostics() []products.Diagnostic {
	return s.store.Snapshot().Diagnostics
}

type productHosts interface {
	LoadDeviceTypeSignals(context.Context, uuid.UUID) (devicetype.Signals, string, error)
}

type productBanners interface {
	ListCertificates(context.Context, uuid.UUID) ([]*db.Certificate, error)
	ListPortBanners(context.Context, uuid.UUID) ([]*db.PortBanner, error)
}

// ProductSignals loads stored observations for one host, independent of manual classification.
func ProductSignals(
	ctx context.Context, id uuid.UUID, hosts productHosts, banners productBanners,
) (products.Signals, error) {
	host, _, err := hosts.LoadDeviceTypeSignals(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load host signals: %w", err)
	}
	return EnrichProductSignals(ctx, id, &host, banners)
}

// EnrichProductSignals combines a host's already loaded signals with its stored TLS and HTTP evidence.
func EnrichProductSignals(
	ctx context.Context, id uuid.UUID, host *devicetype.Signals, banners productBanners,
) (products.Signals, error) {
	certs, err := banners.ListCertificates(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load stored certificates: %w", err)
	}
	records, err := banners.ListPortBanners(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load stored banners: %w", err)
	}
	signals := storedProductSignals(host)
	for _, cert := range certs {
		if cert != nil {
			signals.AddCertificateNames(cert.SubjectCN, cert.SANs)
		}
	}
	for _, record := range records {
		signals.AddHTTPHeaders(record.HTTPResponseHeaders)
	}
	return signals, nil
}
