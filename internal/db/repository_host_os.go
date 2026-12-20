package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/errors"
)

// ManualOS is an operating system set by a user. Family is a normalized
// family (see internal/osfamily); Name and Version are free text, and empty
// stores NULL. Reason, when set, is kept in os_details.manual_reason while
// the OS stays manual.
type ManualOS struct {
	Family  string
	Name    string
	Version string
	Reason  string
}

// OS override statements, shared by the single-host and bulk paths.
const (
	// setManualOSSQL first saves the detected OS into os_details when it
	// is not there yet (hosts scanned before scans recorded the match name
	// there), so "automatic" can restore it later. nmap's confidence moves
	// into os_details.accuracy the same way and os_confidence is cleared: it
	// describes the guess the user replaced. It replaces the reason
	// in os_details.manual_reason, or drops it when $5 is empty.
	setManualOSSQL = `
		UPDATE hosts
		SET os_details = (COALESCE(CASE
		        WHEN os_source IS DISTINCT FROM 'manual'
		         AND NOT (COALESCE(os_details, '{}'::jsonb) ?| ARRAY['name', 'os_family'])
		         AND COALESCE(os_family, os_name, os_version) IS NOT NULL
		        THEN COALESCE(os_details, '{}'::jsonb) || jsonb_strip_nulls(jsonb_build_object(
		            'name', os_name, 'os_family', os_family, 'generation', os_version))
		        ELSE os_details END, '{}'::jsonb) - 'manual_reason')
		        || CASE
		        WHEN os_source IS DISTINCT FROM 'manual'
		         AND os_confidence IS NOT NULL
		         AND NOT (COALESCE(os_details, '{}'::jsonb) ? 'accuracy')
		        THEN jsonb_build_object('accuracy', os_confidence)
		        ELSE '{}'::jsonb END
		        || jsonb_strip_nulls(jsonb_build_object('manual_reason', NULLIF($5::text, ''))),
		    os_family = $2, os_name = NULLIF($3, ''), os_version = NULLIF($4, ''), os_source = 'manual',
		    os_confidence = NULL
		WHERE id = ANY($1::uuid[]) AND retired_at IS NULL`
	// clearManualOSSQL hands a manual OS back to detection: the values
	// come from nmap's last match in os_details, or stay empty until the
	// next scan when it recorded none, and the reason is dropped. Detected
	// rows are left alone.
	clearManualOSSQL = `
		UPDATE hosts
		SET os_details = CASE WHEN os_source = 'manual' THEN os_details - 'manual_reason' ELSE os_details END,
		    os_family  = CASE WHEN os_source = 'manual' THEN os_details->>'os_family' ELSE os_family END,
		    os_name    = CASE WHEN os_source = 'manual' THEN os_details->>'name' ELSE os_name END,
		    os_version = CASE WHEN os_source = 'manual' THEN os_details->>'generation' ELSE os_version END,
		    os_confidence = CASE WHEN os_source = 'manual' THEN (os_details->>'accuracy')::int ELSE os_confidence END,
		    os_source  = NULL
		WHERE id = ANY($1::uuid[]) AND retired_at IS NULL`
)

// SetManualOS sets a user-chosen OS on a host, which later scans keep, or,
// when os is nil, hands the OS back to detection. The device type is
// reclassified straight away, since the OS feeds the classifier; a failure
// there is logged, not returned. Returns the updated host.
func (r *HostRepository) SetManualOS(ctx context.Context, hostID uuid.UUID, os *ManualOS) (*Host, error) {
	n, err := r.BulkSetOS(ctx, []uuid.UUID{hostID}, os)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errors.ErrNotFoundWithID("host", hostID.String())
	}
	return r.GetHost(ctx, hostID)
}

// BulkSetOS sets a manual OS on every listed host, or clears the override
// when os is nil, and reclassifies their device types. Returns how many
// current hosts matched.
func (r *HostRepository) BulkSetOS(ctx context.Context, ids []uuid.UUID, os *ManualOS) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var (
		res sql.Result
		err error
	)
	if os != nil {
		res, err = r.db.ExecContext(ctx, setManualOSSQL, pq.Array(ids), os.Family, os.Name, os.Version, os.Reason)
	} else {
		res, err = r.db.ExecContext(ctx, clearManualOSSQL, pq.Array(ids))
	}
	if err != nil {
		return 0, sanitizeDBError("set manual os", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("set manual os: rows affected: %w", err)
	}
	if n > 0 {
		for _, id := range ids {
			if err := r.RefreshDeviceType(ctx, id); err != nil && !errors.IsNotFound(err) {
				slog.Warn("device type reclassification after an OS change failed",
					"host_id", id, "error", err)
			}
		}
	}
	return n, nil
}
