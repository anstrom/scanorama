package services

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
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
	HostEvidence(context.Context, []uuid.UUID, time.Time) (map[uuid.UUID]*db.HostEvidence, error)
}

// observationBatch is how many hosts one read of stored evidence covers.
const observationBatch = 500

// observedHost is the stored evidence of one host that is eligible to identify it.
type observedHost struct {
	device  devicetype.Signals
	product products.Signals
	kind    devicetype.Type // the current device_type
	source  string          // the current device_type_source
}

// observeHosts reads the evidence of the hosts that is eligible at the given
// time, all of it at once. A host that does not exist is left out.
func observeHosts(
	ctx context.Context, ids []uuid.UUID, at time.Time, hosts productHosts,
) (map[uuid.UUID]*observedHost, error) {
	evidence, err := hosts.HostEvidence(ctx, ids, at)
	if err != nil {
		return nil, fmt.Errorf("load host evidence: %w", err)
	}
	out := make(map[uuid.UUID]*observedHost, len(evidence))
	for id, host := range evidence {
		out[id] = &observedHost{
			device: host.Signals, product: productSignals(host), kind: host.Type, source: host.Source,
		}
	}
	return out, nil
}

// eachObservedHost calls visit for every ID in order, with nil for a host that
// does not exist. It reads in batches that share one evaluation time, so the
// queries do not grow with each host and no host is judged later than another.
func eachObservedHost(
	ctx context.Context, ids []uuid.UUID, at time.Time, hosts productHosts,
	visit func(uuid.UUID, *observedHost) error,
) error {
	for batch := range slices.Chunk(ids, observationBatch) {
		observed, err := observeHosts(ctx, batch, at, hosts)
		if err != nil {
			return err
		}
		for _, id := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := visit(id, observed[id]); err != nil {
				return err
			}
		}
	}
	return nil
}

// ProductSignals loads the eligible observations of one host, independent of manual classification.
func ProductSignals(
	ctx context.Context, id uuid.UUID, hosts productHosts,
) (products.Signals, error) {
	host, err := observeHost(ctx, id, time.Now(), hosts)
	if err != nil {
		return nil, err
	}
	return host.product, nil
}

// observeHost is observeHosts for one host. One that does not exist is a
// not-found error.
func observeHost(
	ctx context.Context, id uuid.UUID, at time.Time, hosts productHosts,
) (*observedHost, error) {
	observed, err := observeHosts(ctx, []uuid.UUID{id}, at, hosts)
	if err != nil {
		return nil, err
	}
	if observed[id] == nil {
		return nil, scanerrors.ErrNotFoundWithID("host", id.String())
	}
	return observed[id], nil
}

func productSignals(host *db.HostEvidence) products.Signals {
	signals := storedProductSignals(&host.Signals)
	for _, cert := range host.Certificates {
		signals.AddCertificateNames(&cert.SubjectCN, cert.SANs)
	}
	for i := range host.Reads {
		signals.AddHTTPHeaders(host.Reads[i].HTTPHeaders)
	}
	return signals
}
