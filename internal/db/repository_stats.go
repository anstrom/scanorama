// Package db provides typed repository for dashboard summary statistics.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// statsQueryTimeout bounds each summary query, so one slow aggregate cannot
// hold a dashboard request open.
const statsQueryTimeout = 5 * time.Second

// OSFamilyCount is the number of hosts in one OS family.
type OSFamilyCount struct {
	Family string
	Count  int
}

// DeviceTypeCount is the number of hosts of one device type.
type DeviceTypeCount struct {
	DeviceType string
	Count      int
}

// PortCount is the number of hosts with one port open.
type PortCount struct {
	Port  int
	Count int
}

// KnowledgeScoreStats is the average knowledge score and the number of hosts
// in each quarter of the 0-100 range.
type KnowledgeScoreStats struct {
	Average     float64
	Band0to25   int
	Band25to50  int
	Band50to75  int
	Band75to100 int
}

// StatsRepository runs the aggregate queries behind the dashboard summary.
type StatsRepository struct {
	db *DB
}

// NewStatsRepository creates a new StatsRepository.
func NewStatsRepository(db *DB) *StatsRepository {
	return &StatsRepository{db: db}
}

// The same representative and summary fields as the list. Port counts
// retain individual endpoints until COUNT(DISTINCT device).
func (db *DB) statsSource(ctx context.Context, params *sqlArgs, withScore bool) (string, error) {
	d, where, err := db.deviceSelection(ctx, params, "")
	if err != nil || d == "" && !withScore {
		return "hosts", err
	}
	columns := "(SELECT h.id," + d.sort(filterColStatus) + " AS status," + d.sort(filterColDeviceType) +
		" AS device_type," + d.sort(filterColLastSeen) + " AS last_seen"
	if withScore {
		columns += "," + scoreColumn + " AS knowledge_score"
	}
	return db.bindScore(ctx, columns+" FROM hosts h "+where+")", params, true)
}

func (db *DB) distinctDevices(ctx context.Context, query string, params *sqlArgs) (string, error) {
	d, err := db.memberIDs(ctx, params)
	return strings.ReplaceAll(query, "COUNT(DISTINCT host_id)", "COUNT(DISTINCT "+d.id("host_id")+")"), err
}

// HostsByStatus returns the number of hosts in each status.
func (r *StatsRepository) HostsByStatus(ctx context.Context) (map[string]int, error) {
	ctx, cancel := context.WithTimeout(ctx, statsQueryTimeout)
	defer cancel()

	params := &sqlArgs{}
	d, err := r.db.memberIDs(ctx, params)
	if err != nil {
		return nil, err
	}
	query := "SELECT status, COUNT(*) FROM hosts h GROUP BY status"
	if d != "" {
		query = `SELECT states[priority],COUNT(*) FROM (
 SELECT ARRAY['gone','unknown','down','up'] AS states,
 max(array_position(ARRAY['gone','unknown','down','up'],h.status::text)) AS priority
 FROM hosts h GROUP BY ` + d.id("h.id") + `) devices GROUP BY states[priority]`
	}
	rows, err := r.db.QueryContext(ctx, query, params.values...)
	if err != nil {
		return nil, fmt.Errorf("count hosts by status: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]int)
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, fmt.Errorf("scan host status count: %w", err)
		}
		out[status] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count hosts by status: %w", err)
	}
	return out, nil
}

// HostsByOSFamily counts the groups used by the OS filter, largest first.
// Named platforms stand alone. Only general hosts can count as missing.
func (r *StatsRepository) HostsByOSFamily(ctx context.Context) ([]OSFamilyCount, error) {
	ctx, cancel := context.WithTimeout(ctx, statsQueryTimeout)
	defer cancel()

	params := &sqlArgs{}
	from, err := r.db.statsSource(ctx, params, false)
	if err != nil {
		return nil, err
	}
	column, err := r.db.bindOSFamily(ctx, filterColOSFamilyOrUnknown, params)
	if err != nil {
		return nil, err
	}
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+column+` AS family, COUNT(*) AS cnt FROM `+from+` h
		GROUP BY 1 HAVING `+column+` IS NOT NULL ORDER BY cnt DESC, family`, params.values...)
	if err != nil {
		return nil, fmt.Errorf("count hosts by OS family: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]OSFamilyCount, 0)
	for rows.Next() {
		var entry OSFamilyCount
		if err := rows.Scan(&entry.Family, &entry.Count); err != nil {
			return nil, fmt.Errorf("scan OS family count: %w", err)
		}
		result = append(result, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count hosts by OS family: %w", err)
	}
	return result, nil
}

// HostsByDeviceType returns the number of hosts of each device type, largest
// first. Unclassified hosts count as "unknown".
func (r *StatsRepository) HostsByDeviceType(ctx context.Context) ([]DeviceTypeCount, error) {
	ctx, cancel := context.WithTimeout(ctx, statsQueryTimeout)
	defer cancel()

	params := &sqlArgs{}
	from, err := r.db.statsSource(ctx, params, false)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT COALESCE(device_type, 'unknown') AS device_type, COUNT(*) AS cnt FROM `+from+` h
 GROUP BY 1 ORDER BY cnt DESC, device_type`, params.values...)
	if err != nil {
		return nil, fmt.Errorf("count hosts by device type: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]DeviceTypeCount, 0)
	for rows.Next() {
		var entry DeviceTypeCount
		if err := rows.Scan(&entry.DeviceType, &entry.Count); err != nil {
			return nil, fmt.Errorf("scan device type count: %w", err)
		}
		result = append(result, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count hosts by device type: %w", err)
	}
	return result, nil
}

// TopOpenPorts returns the five ports open on the most hosts, largest first.
// A host counts once per port, whatever the protocol, and only while the
// port's latest state is open: the rule of the open_port host filter.
func (r *StatsRepository) TopOpenPorts(ctx context.Context) ([]PortCount, error) {
	ctx, cancel := context.WithTimeout(ctx, statsQueryTimeout)
	defer cancel()

	// currentPortScans is fixed text; the query takes no input.
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	params := &sqlArgs{}
	query, err := r.db.distinctDevices(ctx, `SELECT port, COUNT(DISTINCT host_id) AS cnt FROM `+currentPortScans+` cps
		WHERE state = 'open' GROUP BY port ORDER BY cnt DESC, port LIMIT 5`, params)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, query, params.values...)
	if err != nil {
		return nil, fmt.Errorf("count open ports: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]PortCount, 0)
	for rows.Next() {
		var entry PortCount
		if err := rows.Scan(&entry.Port, &entry.Count); err != nil {
			return nil, fmt.Errorf("scan open port count: %w", err)
		}
		result = append(result, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count open ports: %w", err)
	}
	return result, nil
}

// MACConflictCounts counts pending reports and distinct affected hosts in one snapshot.
func (r *StatsRepository) MACConflictCounts(ctx context.Context) (reports, hosts int, err error) {
	ctx, cancel := context.WithTimeout(ctx, statsQueryTimeout)
	defer cancel()
	params := &sqlArgs{}
	query, err := r.db.distinctDevices(ctx, "SELECT COUNT(*), COUNT(DISTINCT host_id) FROM host_mac_conflicts", params)
	if err != nil {
		return 0, 0, err
	}
	row := r.db.QueryRowContext(ctx, query, params.values...)
	if err := row.Scan(&reports, &hosts); err != nil {
		return 0, 0, fmt.Errorf("count pending MAC conflicts: %w", err)
	}
	return reports, hosts, nil
}

// StaleHostCount returns the number of hosts not seen for a week that are
// not already marked gone.
func (r *StatsRepository) StaleHostCount(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, statsQueryTimeout)
	defer cancel()

	var count int
	params := &sqlArgs{}
	from, err := r.db.statsSource(ctx, params, false)
	if err != nil {
		return 0, err
	}
	row := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM `+from+` h
		WHERE last_seen < NOW() - INTERVAL '7 days' AND status != 'gone'`, params.values...)
	if err := row.Scan(&count); err != nil {
		return 0, fmt.Errorf("count stale hosts: %w", err)
	}
	return count, nil
}

// AvgScanDurationSeconds returns the average duration of scans completed in
// the last 30 days, or 0 when there are none.
func (r *StatsRepository) AvgScanDurationSeconds(ctx context.Context) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, statsQueryTimeout)
	defer cancel()

	var avg sql.NullFloat64
	row := r.db.QueryRowContext(ctx,
		`SELECT AVG(EXTRACT(EPOCH FROM (completed_at - started_at)))
		FROM scan_jobs
		WHERE status = 'completed'
		AND completed_at IS NOT NULL AND started_at IS NOT NULL
		AND completed_at > NOW() - INTERVAL '30 days'`)
	if err := row.Scan(&avg); err != nil {
		return 0, fmt.Errorf("average scan duration: %w", err)
	}
	return avg.Float64, nil
}

// KnowledgeScoreStats returns the average knowledge score and its
// distribution. The average is 0 when there are no hosts.
func (r *StatsRepository) KnowledgeScoreStats(ctx context.Context) (KnowledgeScoreStats, error) {
	ctx, release, err := r.db.knowledgeInventory(ctx)
	if err != nil {
		return KnowledgeScoreStats{}, err
	}
	defer release()

	ctx, cancel := context.WithTimeout(ctx, statsQueryTimeout)
	defer cancel()

	var avg sql.NullFloat64
	var stats KnowledgeScoreStats
	params := &sqlArgs{}
	from, err := r.db.statsSource(ctx, params, true)
	if err != nil {
		return stats, err
	}
	row := r.db.QueryRowContext(ctx, `
		SELECT
			AVG(knowledge_score),
			COUNT(*) FILTER (WHERE knowledge_score < 25),
			COUNT(*) FILTER (WHERE knowledge_score >= 25 AND knowledge_score < 50),
			COUNT(*) FILTER (WHERE knowledge_score >= 50 AND knowledge_score < 75),
			COUNT(*) FILTER (WHERE knowledge_score >= 75)
		FROM `+from+` h
	`, params.values...)
	if err := row.Scan(&avg, &stats.Band0to25, &stats.Band25to50, &stats.Band50to75, &stats.Band75to100); err != nil {
		return KnowledgeScoreStats{}, fmt.Errorf("knowledge score stats: %w", err)
	}
	stats.Average = avg.Float64
	return stats, nil
}
