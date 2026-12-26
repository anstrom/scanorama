package services

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// HostIdentityStore reads what names hosts; *db.HostRepository implements it.
type HostIdentityStore interface {
	ListHostIdentities(ctx context.Context, ids []uuid.UUID) ([]*db.Host, error)
}

// HostNamer gives the display name to rows that show a host but are not built
// from a host row, such as the open ports of a service.
type HostNamer struct {
	hosts   HostIdentityStore
	ranking *IdentityRanking
}

// NewHostNamer creates a HostNamer; a nil ranking names by the default order.
func NewHostNamer(hosts HostIdentityStore, ranking *IdentityRanking) *HostNamer {
	return &HostNamer{hosts: hosts, ranking: ranking}
}

// NamedHost is one row to name: the host it shows and where its name goes.
type NamedHost struct {
	ID        uuid.UUID
	IPAddress string
	Name      *db.HostName
}

// SetNames resolves the display name of every row, the same one the host list
// shows. All rows are looked up together, so call it once per response: the
// number of queries does not depend on the number of rows. A host deleted
// meanwhile is named by its address. A nil n is a handler built without
// WithHostNames: that is an error, or no host would ever show its name.
func (n *HostNamer) SetNames(ctx context.Context, rows []NamedHost) error {
	if len(rows) == 0 {
		return nil
	}
	if n == nil {
		return errors.New("no host namer set to name the hosts shown")
	}
	byHost := make(map[uuid.UUID][]*db.HostName, len(rows))
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		*row.Name = db.HostName{DisplayName: row.IPAddress, DisplayNameSource: string(SourceIP)}
		if byHost[row.ID] == nil {
			ids = append(ids, row.ID)
		}
		byHost[row.ID] = append(byHost[row.ID], row.Name)
	}
	hosts, err := n.hosts.ListHostIdentities(ctx, ids)
	if err != nil {
		return err
	}
	rankOrder := n.ranking.Order(ctx)
	for _, host := range hosts {
		res := HostDisplayName(host, rankOrder)
		if res.Source == SourceIP {
			continue
		}
		for _, name := range byHost[host.ID] {
			*name = db.HostName{DisplayName: res.Name, DisplayNameSource: string(res.Source)}
		}
	}
	return nil
}

// HostDisplayName resolves the display name of a host loaded with its names
// from other tables, as ListHosts and ListHostIdentities load it. rankOrder
// comes from IdentityRanking.Order.
func HostDisplayName(host *db.Host, rankOrder []string) IdentityResolution {
	return ResolveDisplayName(HostIdentityInputs(host), rankOrder)
}
