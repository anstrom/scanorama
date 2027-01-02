package db

import (
	"context"
	"database/sql"
	stderrors "errors"

	"github.com/google/uuid"
)

// joinSmartScan returns the Smart Scan a new step belongs to, adding its row if
// needed. That is, in order: the run the step is part of, the Smart Scan named
// by the input, the one whose scan the step follows up, or a new one. A step
// joins only for the same host, address and address period, and never a run
// it is not part of, which has ended by then.
func joinSmartScan(ctx context.Context, tx *sql.Tx, input *CreateScanInput, starter *Starter) (*uuid.UUID, error) {
	if input.Smart.Stage == "" {
		return nil, nil
	}
	if opts := input.RunOptions; opts != nil && opts.SmartRunID != nil {
		return opts.SmartRunID, nil
	}
	host := uuid.NullUUID{}
	host.UUID, host.Valid = input.TargetHostIDs[input.Smart.Address]
	var id uuid.UUID
	err := tx.QueryRowContext(ctx, `
		SELECT s.id FROM smart_scans s
		WHERE s.id = COALESCE($1, (SELECT smart_scan_id FROM scan_jobs WHERE id = $2))
		  AND s.state IS NULL AND s.host_id IS NOT DISTINCT FROM $3
		  AND s.address = $4::inet AND s.address_period = $5`,
		input.SmartScanID, input.FollowsScan, host, input.Smart.Address, input.Smart.Period).Scan(&id)
	if err == nil {
		return &id, nil
	}
	if !stderrors.Is(err, sql.ErrNoRows) {
		return nil, sanitizeDBError("find Smart Scan", err)
	}
	// The named one is new, or belongs to another host, address or period.
	err = tx.QueryRowContext(ctx, `
		INSERT INTO smart_scans (id, host_id, address, address_period, source, started_by)
		SELECT CASE WHEN $1::uuid IS NULL OR EXISTS (SELECT 1 FROM smart_scans WHERE id = $1)
			THEN $2::uuid ELSE $1 END, $3, $4::inet, $5, $6, $7
		RETURNING id`,
		input.SmartScanID, uuid.New(), host, input.Smart.Address, input.Smart.Period, input.Source, starter).Scan(&id)
	if err != nil {
		return nil, sanitizeDBError("create Smart Scan", err)
	}
	return &id, nil
}
