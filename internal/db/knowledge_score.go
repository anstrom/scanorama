package db

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
)

// scoreColumn is an SQL marker replaced with the snapshot projection before execution.
const scoreColumn = "h.knowledge_score"

func (db *DB) knowledgeInventory(ctx context.Context) (context.Context, func(), error) {
	if db.inventory(ctx) != nil {
		return ctx, func() {}, nil
	}
	v, err := NewIdentityRepository(db).BeginInventory(ctx)
	if err != nil {
		return ctx, nil, err
	}
	return v.Context(ctx), v.Close, nil
}

type scoreInputs struct {
	ID              uuid.UUID
	DeviceType      string `db:"device_type"`
	RegularScan     bool   `db:"regular_scan"`
	NoOpenFound     bool   `db:"no_open_found"`
	OpenPorts       int    `db:"open_ports"`
	IdentifiedPorts int    `db:"identified_ports"`
}

func (f scoreInputs) score(res *identity.Resolution) int {
	const rolePoints, makerPoints, modelPoints, scanPoints, servicePoints, osPoints = 25, 10, 20, 20, 25, 10
	points := 0
	if f.DeviceType != string(devicetype.Unknown) && devicetype.Valid(f.DeviceType) {
		points += rolePoints
	}
	maker, model := res.KnownHardware()
	switch {
	case model:
		points += modelPoints
	case maker:
		points += makerPoints
	}

	if f.RegularScan {
		points += scanPoints
	}
	switch {
	case f.OpenPorts > 0:
		points += servicePoints * f.IdentifiedPorts / f.OpenPorts
	case f.RegularScan && f.NoOpenFound:
		points += servicePoints
	}
	os := res.Established.OS
	if os.Known || os.Applicability == identity.OSEmbedded {
		points += osPoints
	}
	return points
}

// Resolve and count only requested addresses. A request that needs a score
// predicate or order can ask for all addresses once before SQL paginates.
func (v *InventoryRead) addressScores(ctx context.Context, ids []uuid.UUID) error {
	var missing []uuid.UUID
	for _, id := range ids {
		if _, ok := v.scores[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	window := newEvidenceWindow(v.at, v.repo.Policy)
	const selected = "SELECT unnest($1::uuid[])"
	query := `
		SELECT hosts.id, COALESCE(hosts.device_type, '') AS device_type,
			` + regularPortScanCurrentSQL("$3") + ` IS TRUE AS regular_scan,
			hosts.regular_port_scan_no_open AS no_open_found,
			COALESCE(ports.open_ports, 0) AS open_ports, COALESCE(ports.identified_ports, 0) AS identified_ports
		FROM hosts
		LEFT JOIN address_periods held ON held.ip_address = hosts.ip_address
		LEFT JOIN (` + portCoverageSQL(selected, "$2", "$3") + `) ports ON ports.host_id = hosts.id
		WHERE hosts.id IN (` + selected + `)`
	var rows []scoreInputs
	if err := v.tx.SelectContext(ctx, &rows, query, pq.Array(missing), window.since, window.until); err != nil {
		return sanitizeDBError("read knowledge score inputs", err)
	}
	existing := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		existing[i] = row.ID
	}
	if err := v.resolve(ctx, existing); err != nil {
		return err
	}
	if v.scores == nil {
		v.scores = make(map[uuid.UUID]int, len(rows))
	}
	for _, row := range rows {
		if res := v.hosts[row.ID]; res != nil {
			v.scores[row.ID] = row.score(res)
		}
	}
	return nil
}

func (v *InventoryRead) scoreFor(id uuid.UUID, devices bool) int {
	score := v.scores[id]
	if devices {
		for _, member := range v.groups[id] {
			score = max(score, v.scores[member])
		}
	}
	return score
}

func (v *InventoryRead) applyScores(ctx context.Context, hosts []*Host, devices bool) error {
	ids := make([]uuid.UUID, len(hosts))
	for i, host := range hosts {
		ids[i] = host.ID
	}
	if devices {
		ids = v.groups.expand(ids)
	}
	if err := v.addressScores(ctx, ids); err != nil {
		return err
	}
	for _, host := range hosts {
		host.KnowledgeScore = v.scoreFor(host.ID, devices)
	}
	return nil
}

func (db *DB) scoreKey(ctx context.Context, params *sqlArgs, devices bool) (string, error) {
	v := db.inventory(ctx)
	if v == nil {
		return "", fmt.Errorf("knowledge score requires an inventory snapshot")
	}
	if !v.allScores {
		var ids []uuid.UUID
		if err := v.tx.SelectContext(ctx, &ids, "SELECT id FROM hosts"); err != nil {
			return "", sanitizeDBError("list knowledge score hosts", err)
		}
		if err := v.addressScores(ctx, ids); err != nil {
			return "", err
		}
		v.allScores = true
	}
	scores := v.scores
	if devices && len(v.groups) != 0 {
		scores = maps.Clone(scores)
		for id := range v.groups {
			scores[id] = v.scoreFor(id, true)
		}
	}
	// Bind a keyed JSON object for indexed lookup by host in the SQL query.
	data, err := json.Marshal(scores)
	if err != nil {
		return "", fmt.Errorf("encode knowledge scores: %w", err)
	}
	return "COALESCE((" + params.add(string(data)) + "::jsonb ->> h.id::text)::int, 0)", nil
}

func (db *DB) bindScore(ctx context.Context, query string, params *sqlArgs, devices bool) (string, error) {
	if !strings.Contains(query, scoreColumn) {
		return query, nil
	}
	key, err := db.scoreKey(ctx, params, devices)
	return strings.ReplaceAll(query, scoreColumn, key), err
}

func (db *DB) listScoreKey(ctx context.Context, params *sqlArgs, where string, filters *HostFilters) (string, error) {
	if filters.SortBy != filterFieldKnowledgeScore && !strings.Contains(where, scoreColumn) {
		return scoreColumn, nil
	}
	return db.scoreKey(ctx, params, !filters.AddressesOnly)
}

func (e *FilterExpr) needsKnowledgeScore() bool {
	return e != nil && (e.Field == filterFieldKnowledgeScore ||
		slices.ContainsFunc(e.Conditions, func(c FilterExpr) bool { return c.needsKnowledgeScore() }))
}
