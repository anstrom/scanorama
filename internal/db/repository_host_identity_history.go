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

// HostIdentityAddress describes one address and its owner before the decision.
type HostIdentityAddress struct {
	HostID     uuid.UUID  `json:"host_id"`
	IPAddress  string     `json:"ip_address"`
	DeviceID   *uuid.UUID `json:"device_id,omitempty"`
	DeviceName *string    `json:"device_name,omitempty"`
}

// HostIdentityDecisionRecord is a snapshot, independent of subsequent changes
// to the device or either address. Only the reviewer's authentication type is public.
type HostIdentityDecisionRecord struct {
	ID               uuid.UUID              `json:"id"`
	Action           string                 `json:"action" enums:"merge,keep_separate"`
	ActorKind        string                 `json:"actor_kind" enums:"api_key,oidc,config_key,unauthenticated"`
	DecidedAt        time.Time              `json:"decided_at"`
	SupersededAt     *time.Time             `json:"superseded_at,omitempty"`
	Selected         HostIdentityAddress    `json:"selected"`
	Other            HostIdentityAddress    `json:"other"`
	CreatedDevice    bool                   `json:"created_device"`
	ResultDeviceID   *uuid.UUID             `json:"result_device_id,omitempty"`
	ResultDeviceName *string                `json:"result_device_name,omitempty"`
	Shared           []HostIdentityEvidence `json:"shared"`
	Differences      []HostIdentityEvidence `json:"differences"`
}

// The outer host lookup distinguishes a missing host from an empty history.
// Project only the public fields, using the immutable address columns even
// when the peer has since been deleted or its IP assigned to another host.
const hostIdentityHistorySQL = `
	SELECT (SELECT count(*) FROM host_identity_decisions WHERE host_low=h.id OR host_high=h.id),
		COALESCE((SELECT json_agg(page ORDER BY decided_at DESC, id) FROM (
			SELECT id, action, actor_kind, decided_at, superseded_at,
				created_device, result_device_id, result_device_name,
				json_build_object('host_id', host_low, 'ip_address', host(ip_low),
					'device_id', device_low_before, 'device_name', evidence #>> '{low,device_name}') AS selected,
				json_build_object('host_id', host_high, 'ip_address', host(ip_high),
					'device_id', device_high_before, 'device_name', evidence #>> '{high,device_name}') AS other,
				COALESCE(evidence->'shared', '[]'::jsonb) AS shared,
				COALESCE(evidence->'differences', '[]'::jsonb) AS differences
			FROM host_identity_decisions
			WHERE host_low=h.id OR host_high=h.id
			ORDER BY decided_at DESC, id LIMIT $2 OFFSET $3
		) page), '[]'::json)
	FROM hosts h WHERE h.id=$1`

// GetHostIdentityDecisions includes superseded decisions, newest first.
func (r *HostRepository) GetHostIdentityDecisions(
	ctx context.Context, hostID uuid.UUID, offset, limit int,
) ([]HostIdentityDecisionRecord, int64, error) {
	var total int64
	var raw []byte
	err := r.db.QueryRowContext(ctx, hostIdentityHistorySQL, hostID, limit, offset).Scan(&total, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, apierrors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, 0, sanitizeDBError("list host identity decisions", err)
	}
	records := make([]HostIdentityDecisionRecord, 0)
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, 0, fmt.Errorf("decode host identity decisions: %w", err)
	}
	for i := range records {
		records[i].orient(hostID)
	}
	return records, total, nil
}

// The writer stores the low UUID first. Match the comparison view by
// flipping the two sets of differing values along with their addresses.
func (r *HostIdentityDecisionRecord) orient(hostID uuid.UUID) {
	if r.Other.HostID == hostID {
		r.Selected, r.Other = r.Other, r.Selected
		for i := range r.Differences {
			d := &r.Differences[i]
			d.Values, d.OtherValues = d.OtherValues, d.Values
		}
	}
	r.Selected.DeviceName = identityDeviceLabel(r.Selected.DeviceID, r.Selected.DeviceName)
	r.Other.DeviceName = identityDeviceLabel(r.Other.DeviceID, r.Other.DeviceName)
}
