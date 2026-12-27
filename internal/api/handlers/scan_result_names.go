package handlers

import (
	"context"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

// WithHostNames sets what names the hosts of scan results.
func (h *ScanHandler) WithHostNames(names *services.HostNamer) *ScanHandler {
	h.names = names
	return h
}

// nameResults gives every result the display name of the host stored on its
// row, so an old scan does not take the name of a host that has the address
// now. rows[i] is the database row behind results[i].
func (h *ScanHandler) nameResults(ctx context.Context, results []ScanResult, rows []*db.ScanResult) error {
	named := make([]services.NamedHost, len(results))
	for i := range results {
		named[i] = services.NamedHost{ID: rows[i].HostID, IPAddress: results[i].HostIP, Name: &results[i].HostName}
	}
	if err := h.names.SetNames(ctx, named); err != nil {
		return err
	}
	for i := range results {
		if results[i].DisplayNameSource != string(services.SourceIP) {
			results[i].Hostname = results[i].DisplayName
		}
	}
	return nil
}
