package db

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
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
	// there), for display alongside the pin. nmap's confidence is saved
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
	pin, err := checkOSPin(catalog, &ManualOS{Family: seen.Family, Name: seen.Name, Version: seen.Version}, true)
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
	const guidance = "Confirming requires one current detection with an OS family. Scan again or set the OS by hand."
	if manual || detected.State != identity.AnswerAccepted || detected.Family == nil {
		return nil, errors.ErrConflictWithReason("host", "There is no detected OS to confirm. "+guidance)
	}
	if !catalog.ShowsOS(&detected, identity.OS(seen)) {
		return nil, errors.ErrConflictWithReason("host", "The OS has changed. "+guidance)
	}
	if _, err := tx.ExecContext(ctx, confirmOSSQL, hostID, seen.Family, seen.Name, seen.Version); err != nil {
		return nil, sanitizeDBError("confirm os", err)
	}
	if _, err := recordOSPin(ctx, tx, hostID, pin); err != nil {
		return nil, err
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

// checkOSPin turns an operator's OS into the decision that is stored for it. Its
// errors have CodeValidation.
func checkOSPin(catalog *identity.Catalog, os *ManualOS, confirmed bool) (identity.CheckedOSPin, error) {
	return identity.CheckOSPin(identity.OperatorDecision{
		Action: identity.ActionSelect, Kind: productcatalog.OS, Scope: identity.HostScope(),
		Target: catalog.OSTarget(os.Name), Release: identity.Release{Family: os.Family, Version: os.Version},
		Confirmed: confirmed, Reason: os.Reason,
	}, catalog.ProductInfo)
}

// osPin is the decision for the OS of a new host, nil if none is given.
func (i *CreateHostInput) osPin() (*identity.CheckedOSPin, error) {
	os := ManualOS{Family: i.OSFamily, Name: i.OSName, Version: i.OSVersion}
	if os == (ManualOS{}) {
		return nil, nil
	}
	return os.pin()
}

func (os *ManualOS) pin() (*identity.CheckedOSPin, error) {
	if os == nil {
		return nil, nil
	}
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return nil, err
	}
	pin, err := checkOSPin(catalog, os, false)
	return &pin, err
}

func (os *ManualOS) apply(ctx context.Context, tx *sqlx.Tx, ids []uuid.UUID) error {
	_, err := tx.ExecContext(ctx, setManualOSSQL, pq.Array(ids), os.Family, os.Name, os.Version, os.Reason)
	return sanitizeDBError("set manual os", err)
}

// BulkSetOS sets a manual OS on every listed host, or clears the override
// when os is nil, and reclassifies their device types. Each host gets its own
// decision, together with the change of the OS: either all hosts change or none.
// Returns how many of the hosts exist.
func (r *HostRepository) BulkSetOS(ctx context.Context, ids []uuid.UUID, os *ManualOS) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	pin, err := os.pin()
	if err != nil {
		return 0, err
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return 0, sanitizeDBError("begin manual os", err)
	}
	defer rollbackTx(tx)
	// In this order, so that two bulk changes of the same hosts wait instead of blocking each other.
	var hosts []uuid.UUID
	if err := tx.SelectContext(ctx, &hosts, `SELECT id FROM hosts WHERE id = ANY($1::uuid[])
		ORDER BY id FOR NO KEY UPDATE`, pq.Array(ids)); err != nil {
		return 0, sanitizeDBError("lock hosts for manual os", err)
	}
	if pin == nil {
		if err := r.showDetectedOS(ctx, tx, hosts, true); err != nil {
			return 0, err
		}
	} else if err := os.apply(ctx, tx, hosts); err != nil {
		return 0, err
	}
	for _, id := range hosts {
		if pin == nil {
			_, err = resetOSPins(ctx, tx, id)
		} else {
			_, err = recordOSPin(ctx, tx, id, *pin)
		}
		if err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, sanitizeDBError("commit manual os", err)
	}
	for _, id := range hosts {
		r.reclassifyAfterOSChange(ctx, id)
	}
	return int64(len(hosts)), nil
}
