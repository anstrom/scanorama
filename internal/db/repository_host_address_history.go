package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

// HostAddressDecisionRecord describes one review at a single address.
// Report is the observation used for that decision, even if more arrived later.
type HostAddressDecisionRecord struct {
	ReplacementHostID *uuid.UUID        `json:"replacement_host_id,omitempty"`
	CandidateID       uuid.UUID         `json:"candidate_id"`
	IPAddress         string            `json:"ip_address"`
	IncumbentDeviceID *uuid.UUID        `json:"incumbent_device_id,omitempty"`
	Action            string            `json:"action" enums:"keep_separate,merge,replace"`
	IncumbentMAC      string            `json:"incumbent_mac,omitempty"`
	CandidateMAC      string            `json:"candidate_mac,omitempty"`
	Report            HostAddressReport `json:"report"`
	ActorKind         string            `json:"actor_kind" enums:"api_key,oidc,config_key,unauthenticated"`
	DecidedAt         time.Time         `json:"decided_at"`
}

// The host lookup distinguishes an empty history from a missing host. Read
// only the original snapshots, never the current owner or candidate. Project
// MACs explicitly so future evidence and private reviewer data stay private.
const hostAddressHistorySQL = `
	SELECT (SELECT count(*) FROM host_address_decisions WHERE host_id=h.id),
		COALESCE((SELECT json_agg(json_build_object(
			'candidate_id', d.candidate_id, 'ip_address', host(d.observed_ip),
			'incumbent_device_id', d.incumbent_device_id, 'action', d.action,
			'replacement_host_id', d.replacement_host_id,
			'incumbent_mac', CASE WHEN d.incumbent_evidence->>'mac' ~ '^([0-9a-f]{2}:){5}[0-9a-f]{2}$'
				THEN d.incumbent_evidence->>'mac' END,
			'candidate_mac', CASE WHEN d.candidate_evidence->>'mac' ~ '^([0-9a-f]{2}:){5}[0-9a-f]{2}$'
				THEN d.candidate_evidence->>'mac' END,
			'report', json_build_object(
				'observation_kind', d.observation_kind, 'run_id', d.run_id,
				'observer_kind', d.observer_kind, 'observer_id', d.observer_id, 'observer_name', d.observer_name,
				'observed_at', to_char(d.observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')),
			'actor_kind', d.actor_kind,
			'decided_at', to_char(d.decided_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
		) ORDER BY d.decided_at DESC, d.candidate_id) FROM (
			SELECT replacement_host_id, candidate_id, observed_ip, incumbent_device_id, action,
				incumbent_evidence, candidate_evidence,
				observation_kind, run_id, observer_kind, observer_id, observer_name, observed_at, actor_kind, decided_at
			FROM host_address_decisions WHERE host_id=h.id
			ORDER BY decided_at DESC, candidate_id LIMIT $2 OFFSET $3
		) d), '[]'::json)
	FROM hosts h WHERE h.id=$1`

// GetHostAddressDecisions returns decisions made against this host, including
// after its retirement. A successor at the same IP has its own history.
func (r *HostRepository) GetHostAddressDecisions(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]HostAddressDecisionRecord, int64, error) {
	var total int64
	var raw []byte
	err := r.db.QueryRowContext(ctx, hostAddressHistorySQL, hostID, limit, offset).Scan(&total, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("list host address decisions", err)
	}
	records := make([]HostAddressDecisionRecord, 0)
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, 0, fmt.Errorf("decode host address decisions: %w", err)
	}
	return records, total, nil
}
