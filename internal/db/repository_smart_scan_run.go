package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const (
	RunRunning           = "running"
	RunDone              = "done"
	RunStopped           = "stopped"
	RunFailed            = "failed"
	RunInterrupted       = "interrupted"
	smartRunHistoryLimit = 5
)

// ErrNoSmartRun says that a host exists but never had a Smart Scan run.
var ErrNoSmartRun = errors.New("the host has no Smart Scan run")

type SmartRun struct {
	ID         uuid.UUID
	HostID     uuid.UUID
	Address    string
	Period     int64
	State      string
	StartedAt  time.Time
	FinishedAt *time.Time
	Report     []byte
}

type SmartRunRepository struct{ db *DB }

func NewSmartRunRepository(database *DB) *SmartRunRepository {
	return &SmartRunRepository{db: database}
}

func (r *SmartRunRepository) Start(ctx context.Context, run *SmartRun) error {
	tx, err := r.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin Smart Scan run: %w", err)
	}
	defer rollbackTx(tx)
	err = tx.QueryRowContext(ctx, `
		INSERT INTO smart_scan_runs (id, host_id, address, address_period, state, report)
		SELECT $1, id, ip_address, $4, 'running', $5::jsonb FROM hosts
		WHERE id=$2 AND ip_address=$3::inet AND address_period(ip_address)=$4 AND NOT ip_vacated
		ON CONFLICT (host_id) WHERE state='running' DO NOTHING
		RETURNING started_at`, run.ID, run.HostID, run.Address, run.Period, string(run.Report)).Scan(&run.StartedAt)
	var pg *pq.Error
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return apierrors.ErrConflictWithReason("Smart Scan", "A run is active or the host address changed.")
	case errors.As(err, &pg) && pg.Code == "23503":
		return apierrors.ErrNotFoundWithID("host", run.HostID.String())
	case err != nil:
		return sanitizeDBError("start Smart Scan run", err)
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO smart_scans (id, host_id, address, address_period, source, started_by, state, created_at)
		VALUES ($1, $2, $3::inet, $4, $5, $6, 'running', $7)`,
		run.ID, run.HostID, run.Address, run.Period, ScanSourceAPI, StarterFrom(ctx), run.StartedAt); err != nil {
		return sanitizeDBError("record Smart Scan", err)
	}
	_, err = tx.ExecContext(ctx, `
		DELETE FROM smart_scan_runs WHERE id IN (
			SELECT id FROM smart_scan_runs WHERE host_id=$1 AND id<>$2
			ORDER BY started_at DESC, id DESC OFFSET $3
		)`, run.HostID, run.ID, smartRunHistoryLimit-1)
	if err != nil {
		return sanitizeDBError("limit Smart Scan run history", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Smart Scan run: %w", err)
	}
	run.State = RunRunning
	return nil
}

const smartRunSelect = `
	SELECT id, host_id, host(address), address_period, state, started_at, finished_at, report
	FROM smart_scan_runs WHERE host_id=$1`

func readSmartRun(row *sql.Row) (SmartRun, error) {
	var run SmartRun
	err := row.Scan(
		&run.ID, &run.HostID, &run.Address, &run.Period, &run.State, &run.StartedAt, &run.FinishedAt, &run.Report)
	return run, err
}

// Latest returns the newest run of a host, ErrNoSmartRun for a host without
// one, and a not-found error for an unknown host.
func (r *SmartRunRepository) Latest(ctx context.Context, host uuid.UUID) (SmartRun, error) {
	run, err := readSmartRun(r.db.QueryRowContext(ctx,
		smartRunSelect+" ORDER BY started_at DESC, id DESC LIMIT 1", host))
	if errors.Is(err, sql.ErrNoRows) {
		if err := requireRow(ctx, r.db, hostExistsQuery, "host", host); err != nil {
			return run, err
		}
		return run, ErrNoSmartRun
	}
	if err != nil {
		return run, sanitizeDBError("read Smart Scan run", err)
	}
	return run, nil
}

// Get returns one run of a host, and a not-found error if the host has no such
// run or its report is no longer stored.
func (r *SmartRunRepository) Get(ctx context.Context, host, id uuid.UUID) (SmartRun, error) {
	run, err := readSmartRun(r.db.QueryRowContext(ctx, smartRunSelect+" AND id=$2", host, id))
	if errors.Is(err, sql.ErrNoRows) {
		return run, apierrors.ErrNotFoundWithID("Smart Scan run", id.String())
	}
	if err != nil {
		return run, sanitizeDBError("read Smart Scan run", err)
	}
	return run, nil
}

// Save stores the report of an active run and, once it has ended, its result.
// silent says that it ended because the host did not reply.
func (r *SmartRunRepository) Save(
	ctx context.Context, id uuid.UUID, state string, report []byte, silent bool,
) error {
	// The Smart Scan keeps its result even if the host and its runs are gone. A
	// run that is done but gives an end reason did not get through its checks.
	result, err := r.db.ExecContext(ctx, `
		WITH ended AS (
			UPDATE smart_scans SET finished_at=clock_timestamp(), no_answer=$4,
				state=CASE WHEN $2='done' AND $3::jsonb->>'end_reason'<>'' THEN 'failed' ELSE $2 END,
				end_reason=NULLIF($3::jsonb->>'end_reason', '')
			WHERE id=$1 AND state='running' AND $2<>'running'
		)
		UPDATE smart_scan_runs SET report=$3::jsonb, state=$2,
			finished_at=CASE WHEN $2<>'running' THEN clock_timestamp() END
		WHERE id=$1 AND state='running'`, id, state, string(report), silent)
	if err != nil {
		return sanitizeDBError("save Smart Scan run", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count updated Smart Scan runs: %w", err)
	}
	if n == 0 {
		return apierrors.ErrNotFoundWithID("active Smart Scan run", id.String())
	}
	return nil
}

func (r *SmartRunRepository) FinishStep(ctx context.Context, run uuid.UUID, key StageKey, state string) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO smart_scan_run_steps (run_id, stage, variant, outcome) VALUES ($1,$2,$3,$4)
		ON CONFLICT (run_id, stage, variant) DO UPDATE SET outcome=EXCLUDED.outcome`,
		run, key.Stage, key.Variant, state)
	if err != nil {
		return sanitizeDBError("finish Smart Scan step", err)
	}
	return nil
}

func (r *SmartRunRepository) CheckOutcomes(ctx context.Context, scan uuid.UUID) (map[string]string, error) {
	var raw []byte
	err := r.db.QueryRowContext(ctx, "SELECT check_outcomes FROM smart_scan_run_steps WHERE scan_id=$1", scan).
		Scan(&raw)
	if err != nil {
		return nil, sanitizeDBError("read Smart Scan check outcomes", err)
	}
	var outcomes map[string]string
	if err := json.Unmarshal(raw, &outcomes); err != nil {
		return nil, fmt.Errorf("decode Smart Scan check outcomes: %w", err)
	}
	return outcomes, nil
}

var confirmedServicesOfHost = "SELECT port, protocol, service, service_seen FROM " +
	confirmedServicesSQL("$1::uuid", "$2", "$3", true, "$4") +
	" confirmed WHERE service IS NOT NULL ORDER BY port, protocol"

// ConfirmedServices lists the last service a reply confirmed on each port of a host,
// while the evidence still belongs to the host. Banners use the evidence window.
func (r *SmartRunRepository) ConfirmedServices(ctx context.Context, host uuid.UUID) ([]PortInfo, error) {
	window := r.db.evidenceWindow(InventoryTime(ctx))
	rows, err := r.db.QueryContext(ctx, confirmedServicesOfHost, host, window.since, window.until,
		ignoredNmapProductArg)
	if err != nil {
		return nil, sanitizeDBError("read confirmed services", err)
	}
	defer closeRows(rows)
	ports := make([]PortInfo, 0)
	for rows.Next() {
		var p PortInfo
		if err := rows.Scan(&p.Port, &p.Protocol, &p.Service, &p.LastSeen); err != nil {
			return nil, fmt.Errorf("read confirmed service: %w", err)
		}
		p.State = PortStateOpen
		ports = append(ports, p)
	}
	return ports, sanitizeDBError("read confirmed services", rows.Err())
}

func (r *SmartRunRepository) RecordCheck(ctx context.Context, scan uuid.UUID, check, outcome string) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE smart_scan_run_steps SET check_outcomes=check_outcomes || jsonb_build_object($2::text,$3::text)
		WHERE scan_id=$1`, scan, check, outcome)
	if err != nil {
		return sanitizeDBError("record Smart Scan check outcome", err)
	}
	return nil
}

// Interrupt runs before the dispatcher can requeue jobs from a previous server.
func (r *SmartRunRepository) Interrupt(ctx context.Context) error {
	return r.interrupt(ctx, nil)
}

func (r *SmartRunRepository) InterruptHost(ctx context.Context, host uuid.UUID) error {
	return r.interrupt(ctx, &host)
}

func (r *SmartRunRepository) interrupt(ctx context.Context, host *uuid.UUID) error {
	_, err := r.db.ExecContext(ctx, `
		WITH scans AS (
			UPDATE smart_scans SET state='interrupted', finished_at=clock_timestamp()
			WHERE state='running' AND ($1::uuid IS NULL OR host_id=$1)
		), ended AS (
			UPDATE smart_scan_runs SET state='interrupted', finished_at=clock_timestamp()
			WHERE state='running' AND ($1::uuid IS NULL OR host_id=$1) RETURNING id
		), steps AS (
			UPDATE smart_scan_run_steps SET outcome='failed' WHERE outcome='running'
			AND run_id IN (SELECT id FROM ended) RETURNING scan_id
		)
		UPDATE scan_jobs SET status='failed', started_at=COALESCE(started_at,NOW()),
			completed_at=NOW(), error_message='Smart Scan interrupted by restart'
		WHERE status IN ('pending','running') AND id IN (SELECT scan_id FROM steps)`, host)
	if err != nil {
		return sanitizeDBError("interrupt Smart Scan runs", err)
	}
	return nil
}

func linkSmartRunStep(ctx context.Context, tx *sql.Tx, run, job uuid.UUID, key StageKey) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO smart_scan_run_steps (run_id, stage, variant, scan_id, outcome)
		VALUES ($1,$2,$3,$4,'running')`, run, key.Stage, key.Variant, job)
	if err != nil {
		return sanitizeDBError("link Smart Scan job", err)
	}
	return nil
}

// CanScan rechecks the run's ownership and policy after the job leaves the queue.
func (r *SmartRunRepository) CanScan(ctx context.Context, run uuid.UUID) (bool, error) {
	var allowed bool
	err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT FROM smart_scan_runs r JOIN hosts h ON h.id=r.host_id
			WHERE r.id=$1 AND r.state='running' AND h.status='up'
			AND NOT h.ip_vacated AND NOT COALESCE(h.ignore_scanning,false)
			AND h.ip_address=r.address AND address_period(h.ip_address)=r.address_period
			AND NOT EXISTS (
				SELECT FROM network_exclusions e LEFT JOIN networks n ON n.id=e.network_id
				WHERE e.enabled AND h.ip_address <<= e.excluded_cidr
				AND (e.network_id IS NULL OR h.ip_address <<= n.cidr)
			)
		)`, run).Scan(&allowed)
	if err != nil {
		return false, sanitizeDBError("check queued Smart Scan run", err)
	}
	return allowed, nil
}
