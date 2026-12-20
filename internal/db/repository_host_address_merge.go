package db

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// mergeReports accepts only the evidence represented in the locked review.
// Keep the original reports to recognize retries and preserve their provenance.
func (c *HostAddressCandidate) mergeReports(ctx context.Context, tx *sqlx.Tx, hostID uuid.UUID) error {
	if !c.MergeAvailable {
		return apierrors.ErrConflictWithReason("address candidate", "merge unavailable for this MAC or report")
	}
	if c.IncumbentDeviceID != nil {
		if err := recordDeviceMAC(ctx, tx, *c.IncumbentDeviceID, c.CandidateMAC,
			c.FirstReport.ObservedAt, c.LatestReport.ObservedAt); err != nil {
			return err
		}
	}

	const update = `UPDATE hosts SET mac_address=$2, vendor=NULLIF($3,'')
		WHERE id=$1 AND mac_address=$4 AND retired_at IS NULL`
	res, err := tx.ExecContext(ctx, update, hostID, c.CandidateMAC, c.MergeVendor, c.IncumbentMAC)
	if err != nil {
		return sanitizeDBError("apply reviewed MAC", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return apierrors.ErrConflictWithReason("address candidate", "host changed during review")
	}

	// A run already attributed to this host must never be overwritten or
	// silently counted twice. A uniqueness violation rolls back the merge.
	const accept = `INSERT INTO host_observations
		(host_id, observed_ip, device_id_at_observation, observation_kind, run_id,
		 observer_kind, observer_id, observer_name, observed_at, observed_mac,
		 observed_network_id, observed_network, discovery_method, discovery_response)
		SELECT host_id, COALESCE(observed_ip,$3::inet), $4, observation_kind, run_id,
		       observer_kind, observer_id, observer_name, observed_at, $5::macaddr,
		       observed_network_id, observed_network, discovery_method, discovery_response
		FROM host_address_candidate_observations
		WHERE host_id=$1 AND candidate_id=$2 AND (observed_ip IS NULL OR observed_ip=$3::inet)
		AND observation_kind IN ('discovery','enrichment')
		AND ` + reviewableReportTime
	res, err = tx.ExecContext(ctx, accept, hostID, c.ID, c.IPAddress, c.IncumbentDeviceID, c.CandidateMAC)
	if err != nil {
		return sanitizeDBError("accept reviewed MAC reports", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != c.ReportCount {
		return apierrors.ErrConflictWithReason("address candidate", "reports changed during review")
	}
	return nil
}

// A concurrent review for another device may claim the MAC after the
// comparison. Check ownership again in the unique-index conflict path.
func recordDeviceMAC(
	ctx context.Context, tx *sqlx.Tx, device uuid.UUID, mac string, first, last time.Time,
) error {
	const query = `INSERT INTO device_known_macs (device_id, mac_address, first_seen, last_seen)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (mac_address) DO UPDATE SET
			first_seen=LEAST(device_known_macs.first_seen, EXCLUDED.first_seen),
			last_seen=GREATEST(device_known_macs.last_seen, EXCLUDED.last_seen)
		WHERE device_known_macs.device_id = EXCLUDED.device_id`
	res, err := tx.ExecContext(ctx, query, device, mac, first, last)
	if err != nil {
		return sanitizeDBError("record device MAC", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return apierrors.ErrConflictWithReason("address candidate", "MAC belongs to another device")
	}
	return nil
}
