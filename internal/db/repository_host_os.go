package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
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

// SeenOS is the detected OS a user looked at when confirming it, as the API
// returned it. An empty field means the host had none.
type SeenOS struct {
	Family  string
	Name    string
	Version string
}

// OS override statements, shared by the single-host and bulk paths.
const (
	// keepDetectedOSSQL is the os_details a user's decision on the OS leaves,
	// without the reason of an earlier one. It saves the detected OS there
	// when it is missing (hosts scanned before scans recorded the match name
	// there), so "automatic" can restore it later. nmap's confidence is saved
	// as os_details.accuracy the same way, since both statements below clear
	// os_confidence: it describes the detection, not the user's decision.
	keepDetectedOSSQL = `(COALESCE(CASE
		        WHEN (os_source IN ('manual', 'confirmed')) IS NOT TRUE
		         AND NOT (COALESCE(os_details, '{}'::jsonb) ?| ARRAY['name', 'os_family'])
		         AND COALESCE(os_family, os_name, os_version) IS NOT NULL
		        THEN COALESCE(os_details, '{}'::jsonb) || jsonb_strip_nulls(jsonb_build_object(
		            'name', os_name, 'os_family', os_family, 'generation', os_version))
		        ELSE os_details END, '{}'::jsonb) - 'manual_reason')
		        || CASE
		        WHEN (os_source IN ('manual', 'confirmed')) IS NOT TRUE
		         AND os_confidence IS NOT NULL
		         AND NOT (COALESCE(os_details, '{}'::jsonb) ? 'accuracy')
		        THEN jsonb_build_object('accuracy', os_confidence)
		        ELSE '{}'::jsonb END`
	// setManualOSSQL replaces the OS and the reason in
	// os_details.manual_reason, or drops the reason when $5 is empty.
	setManualOSSQL = `
		UPDATE hosts
		SET os_details = ` + keepDetectedOSSQL + `
		        || jsonb_strip_nulls(jsonb_build_object('manual_reason', NULLIF($5::text, ''))),
		    os_family = $2, os_name = NULLIF($3, ''), os_version = NULLIF($4, ''), os_source = 'manual',
		    os_confidence = NULL
		WHERE id = ANY($1::uuid[])`
	// confirmOSSQL makes a detected OS the operator's choice.
	confirmOSSQL = `
		UPDATE hosts
		SET os_details = ` + keepDetectedOSSQL + `,
		    os_family = $2, os_name = NULLIF($3, ''), os_version = NULLIF($4, ''),
		    os_source = 'confirmed', os_confidence = NULL
		WHERE id = $1`
	// clearManualOSSQL hands a manual or confirmed OS back to detection: the values
	// come from nmap's last match in os_details, or stay empty until the
	// next scan when it recorded none, and the reason is dropped. Detected
	// rows are left alone.
	clearManualOSSQL = `
		UPDATE hosts
		SET os_details = CASE WHEN os_source IN ('manual', 'confirmed')
		        THEN os_details - 'manual_reason' ELSE os_details END,
		    os_family = CASE WHEN os_source IN ('manual', 'confirmed')
		        THEN os_details->>'os_family' ELSE os_family END,
		    os_name = CASE WHEN os_source IN ('manual', 'confirmed')
		        THEN os_details->>'name' ELSE os_name END,
		    os_version = CASE WHEN os_source IN ('manual', 'confirmed')
		        THEN os_details->>'generation' ELSE os_version END,
		    os_confidence = CASE WHEN os_source IN ('manual', 'confirmed')
		        THEN (os_details->>'accuracy')::int ELSE os_confidence END,
		    os_source = NULL
		WHERE id = ANY($1::uuid[])`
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

// ConfirmOS makes a host's detected OS the user's choice. Later scans keep it, and
// SetManualOS with a nil OS hands it back to detection. Returns the updated host, or
// a conflict when the host has no single detected OS with a family (see
// identity.Resolver.DetectedOS), another one than the user saw, or an OS that was
// set by hand.
func (r *HostRepository) ConfirmOS(ctx context.Context, hostID uuid.UUID, seen SeenOS) (*Host, error) {
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return nil, sanitizeDBError("begin os confirmation", err)
	}
	defer rollbackTx(tx)
	// No scan can store another detection between the check and the update.
	detected, manual, err := r.lockDetectedOS(ctx, tx, catalog, hostID)
	if err != nil {
		return nil, err
	}
	if manual || detected.State != identity.AnswerAccepted || detected.Family == nil {
		return nil, errors.ErrConflictWithReason("host", "it has no detected OS to confirm")
	}
	if !catalog.ShowsOS(&detected, identity.OS(seen)) {
		return nil, errors.ErrConflictWithReason("host", "its OS has changed; check the new one before confirming it")
	}
	if _, err := tx.ExecContext(ctx, confirmOSSQL, hostID, seen.Family, seen.Name, seen.Version); err != nil {
		return nil, sanitizeDBError("confirm os", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, sanitizeDBError("commit os confirmation", err)
	}
	r.reclassifyAfterOSChange(ctx, hostID)
	return r.GetHost(ctx, hostID)
}

// reclassifyAfterOSChange refreshes the device type, which the OS feeds. A
// failure is logged: the OS change itself is saved.
func (r *HostRepository) reclassifyAfterOSChange(ctx context.Context, hostID uuid.UUID) {
	if err := r.RefreshDeviceType(ctx, hostID); err != nil && !errors.IsNotFound(err) {
		slog.Warn("device type reclassification after an OS change failed",
			"host_id", hostID, "error", err)
	}
}

// BulkSetOS sets a manual OS on every listed host, or clears the override
// when os is nil, and reclassifies their device types. Returns how many of
// the hosts exist.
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
			r.reclassifyAfterOSChange(ctx, id)
		}
	}
	return n, nil
}
