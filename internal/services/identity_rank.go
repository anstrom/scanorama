package services

import (
	"context"
	"log/slog"
	"slices"

	"github.com/anstrom/scanorama/internal/errors"
)

// SettingIdentityRankOrder is the settings key of the order in which the
// automatic name sources are tried for a host's display name.
const SettingIdentityRankOrder = "identity.rank_order"

// rankOrderReader reads the saved order; *db.SettingsRepository implements it.
type rankOrderReader interface {
	GetStringSliceSetting(ctx context.Context, key string) ([]string, error)
}

// IdentityRanking gives the rank order an admin saved. It keeps no copy, so a
// change applies to the next request. Read it once per request and use that
// order for every host: the hosts are then named and sorted alike, and the
// number of queries does not depend on how many there are.
type IdentityRanking struct {
	settings rankOrderReader
	logger   *slog.Logger
}

// NewIdentityRanking creates an IdentityRanking.
func NewIdentityRanking(settings rankOrderReader, logger *slog.Logger) *IdentityRanking {
	return &IdentityRanking{settings: settings, logger: logger}
}

// Order returns the saved rank order, completed by completeRankOrder. Without a
// readable one, or on a nil r, it is the default order.
func (r *IdentityRanking) Order(ctx context.Context) []string {
	if r == nil {
		return slices.Clone(DefaultIdentityRankOrder)
	}
	saved, err := r.settings.GetStringSliceSetting(ctx, SettingIdentityRankOrder)
	if err != nil && !errors.IsNotFound(err) {
		r.logger.Warn("Failed to read the name source order; using the default",
			"key", SettingIdentityRankOrder, "error", err)
	}
	return completeRankOrder(saved)
}

// completeRankOrder returns the known sources of saved, each once, followed by
// the sources it leaves out in their default order. The setting ranks sources
// and turns none off: an order saved before a source existed must not hide the
// names that source gives.
func completeRankOrder(saved []string) []string {
	order := make([]string, 0, len(DefaultIdentityRankOrder))
	for _, source := range slices.Concat(saved, DefaultIdentityRankOrder) {
		if slices.Contains(DefaultIdentityRankOrder, source) && !slices.Contains(order, source) {
			order = append(order, source)
		}
	}
	return order
}
