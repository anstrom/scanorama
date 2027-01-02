package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

// InventoryRead belongs to one request. Like its transaction it is used
// sequentially, including when a caller reads several pages.
type InventoryRead struct {
	repo               *IdentityRepository
	tx                 *sqlx.Tx
	at                 time.Time
	clock              func() time.Time
	catalog            SupportCatalog
	hosts              map[uuid.UUID]*identity.Resolution
	facts              map[uuid.UUID]probe.Evidence
	systems            osProjection
	scores             map[uuid.UUID]int
	allScores          bool
	products           map[string][]uuid.UUID
	textMatches        map[hostTextSearch]hostTextMatches
	gapFilter          bool
	groups             deviceGroups
	devices            deviceIndex
	serviceProjections map[serviceProjectionKey]*serviceProducts
	// Extra addresses in the most recent list, before pagination.
	extraAddresses int64
}

type inventoryKey struct{}

// PrepareInventory lets an edit start its snapshot only when it reads
// back the committed host, or when selecting hosts before a bulk action.
// A nil clock uses PostgreSQL's transaction time.
func (r *IdentityRepository) PrepareInventory(clock func() time.Time) *InventoryRead {
	return &InventoryRead{repo: r, clock: clock}
}

// StartInventory opens the request's deferred read, if any.
func StartInventory(ctx context.Context) error {
	v, _ := ctx.Value(inventoryKey{}).(*InventoryRead)
	if v == nil || v.tx != nil {
		return nil
	}
	return v.open(ctx)
}

// EndInventory releases the selection before the first write or dispatch.
func EndInventory(ctx context.Context) {
	if v := InventoryFrom(ctx); v != nil {
		v.Close()
	}
}

// BeginInventory pins PostgreSQL's NOW() for Go's evidence and planning clocks.
// The caller owns Close and must release the read before sending a response.
func (r *IdentityRepository) BeginInventory(ctx context.Context) (*InventoryRead, error) {
	v := r.PrepareInventory(nil)
	if err := v.open(ctx); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *InventoryRead) open(ctx context.Context) error {
	if v.clock != nil {
		v.at = v.clock()
	}
	tx, err := v.repo.database.BeginTxx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return fmt.Errorf("begin inventory: %w", err)
	}
	v.tx = tx
	v.hosts = make(map[uuid.UUID]*identity.Resolution)
	v.facts = make(map[uuid.UUID]probe.Evidence)
	if v.clock != nil {
		return nil
	}
	if err := tx.QueryRowContext(ctx, "SELECT transaction_timestamp()").Scan(&v.at); err != nil {
		v.Close()
		return fmt.Errorf("read inventory time: %w", err)
	}
	return nil
}

func (v *InventoryRead) Close() {
	if v.hosts != nil {
		_ = v.tx.Rollback()
		v.hosts, v.facts, v.products, v.systems = nil, nil, nil, nil
		v.groups, v.devices, v.serviceProjections, v.textMatches = nil, nil, nil, nil
		v.scores, v.allScores = nil, false
	}
}

// Context passes the same view through services and repositories, including
// callers that derive a shorter deadline for one part of the read.
func (v *InventoryRead) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, inventoryKey{}, v)
}

func InventoryFrom(ctx context.Context) *InventoryRead {
	v, _ := ctx.Value(inventoryKey{}).(*InventoryRead)
	if v != nil && v.hosts == nil {
		return nil
	}
	return v
}

func InventoryTime(ctx context.Context) time.Time {
	if v := InventoryFrom(ctx); v != nil {
		return v.at
	}
	return time.Now()
}

// Keep even ancillary reads (name ranking, exclusions, linked hosts) on
// the same connection. An unrelated database must never join this read.
func (db *DB) inventory(ctx context.Context) *InventoryRead {
	if v := InventoryFrom(ctx); v != nil && v.repo.database.DB == db.DB {
		return v
	}
	return nil
}

func (db *DB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if v := db.inventory(ctx); v != nil {
		return v.tx.QueryContext(ctx, query, args...)
	}
	return db.DB.QueryContext(ctx, query, args...)
}

func (db *DB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if v := db.inventory(ctx); v != nil {
		return v.tx.QueryRowContext(ctx, query, args...)
	}
	return db.DB.QueryRowContext(ctx, query, args...)
}

func (db *DB) GetContext(ctx context.Context, dest any, query string, args ...any) error {
	if v := db.inventory(ctx); v != nil {
		return v.tx.GetContext(ctx, dest, query, args...)
	}
	return db.DB.GetContext(ctx, dest, query, args...)
}

func (db *DB) SelectContext(ctx context.Context, dest any, query string, args ...any) error {
	if v := db.inventory(ctx); v != nil {
		return v.tx.SelectContext(ctx, dest, query, args...)
	}
	return db.DB.SelectContext(ctx, dest, query, args...)
}

// FinishExportPage releases a disjoint page of this snapshot unless
// another selection (OS, product or gap) needs it again on the next page.
func (v *InventoryRead) FinishExportPage() {
	if v.systems == nil && !v.gapFilter {
		clear(v.hosts)
		clear(v.facts)
		if !v.allScores {
			clear(v.scores)
		}
	}
}

func (v *InventoryRead) loadCatalog(ctx context.Context) error {
	if v.catalog.Products == nil {
		repo := *v.repo
		if repo.SupportCatalog == nil {
			repo.SupportCatalog = repo.database.identityCatalog
		}
		catalog, err := repo.supportCatalog(ctx)
		if err != nil {
			return err
		}
		v.catalog = catalog
	}
	return nil
}

// Only read hosts that previous selections did not resolve.
// Keep display, membership and established facts separate throughout.
func (v *InventoryRead) resolve(ctx context.Context, ids []uuid.UUID) error {
	var missing []uuid.UUID
	for _, id := range ids {
		if _, ok := v.hosts[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if err := v.loadCatalog(ctx); err != nil {
		return err
	}
	page, err := v.repo.readResolverPage(ctx, v.tx.Tx, missing, v.at, v.catalog.Rules,
		func(id uuid.UUID, e *HostEvidence) { v.facts[id] = probeEvidence(e) })
	if err != nil {
		return err
	}
	page.eachResolution(v.catalog, func(id uuid.UUID, result *identity.Resolution) {
		result.States = nil
		v.hosts[id] = result
	})
	return nil
}

func (v *InventoryRead) Identities(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]identity.HostIdentity, error) {
	if err := v.resolve(ctx, ids); err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]identity.HostIdentity, len(ids))
	for _, id := range ids {
		if host := v.hosts[id]; host != nil {
			out[id] = host.Identity
		}
	}
	return out, nil
}

func (v *InventoryRead) all(ctx context.Context) error {
	if v.systems != nil {
		return nil
	}
	var ids []uuid.UUID
	if err := v.tx.SelectContext(ctx, &ids, "SELECT id FROM hosts"); err != nil {
		return sanitizeDBError("list inventory hosts", err)
	}
	if err := v.resolve(ctx, ids); err != nil {
		return err
	}
	v.systems = v.projection(ids)
	return nil
}

func (v *InventoryRead) projection(ids []uuid.UUID) osProjection {
	out := make(osProjection, len(ids))
	for _, id := range ids {
		h := v.hosts[id]
		if h == nil {
			continue
		}
		os := h.Identity.OS
		if d := v.devices[id]; d != nil {
			choice := v.deviceChoice(d)
			h = d.choices[choice.OS].Result
			os = choice.DisplayOS(d.choices)
		}
		out[id] = projectOS(h.Established.OS, os)
	}
	return out
}
