package db

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
)

// AddressReviewRecord preserves the stored prefix and existing inventory links.
type AddressReviewRecord struct {
	HostID   uuid.UUID  `json:"host_id"`
	StoredIP string     `json:"stored_ip"`
	DeviceID *uuid.UUID `json:"device_id,omitempty"`
}

// AddressReview groups all current records that block discovery for one IP.
type AddressReview struct {
	IPAddress string                `json:"ip_address"`
	Records   []AddressReviewRecord `json:"records"`
}

// Page distinct IPs in native inet order before collecting their records.
// One snapshot keeps the total consistent even on an empty page.
const addressReviewsSQL = `
	WITH affected AS (
		SELECT address, host_id, stored_ip, device_id FROM host_address_review
	), addresses AS (
		SELECT DISTINCT address FROM affected
	), page AS (
		SELECT address FROM addresses ORDER BY address LIMIT $1 OFFSET $2
	)
	SELECT (SELECT count(*) FROM addresses),
		COALESCE(json_agg(json_build_object('ip_address', host(address), 'records', records)
			ORDER BY address), '[]'::json)
	FROM (
		SELECT address, json_agg(json_build_object(
			'host_id', host_id, 'stored_ip', stored_ip::text, 'device_id', device_id
		) ORDER BY masklen(stored_ip), host_id) AS records
		FROM page JOIN affected USING (address) GROUP BY address
	) grouped`

// ListAddressReviews lists current IPs with a legacy prefix, including unassigned records.
func (r *DeviceRepository) ListAddressReviews(
	ctx context.Context, offset, limit int,
) ([]AddressReview, int64, error) {
	var total int64
	var raw []byte
	if err := r.db.QueryRowContext(ctx, addressReviewsSQL, limit, offset).Scan(&total, &raw); err != nil {
		return nil, 0, sanitizeDBError("list address reviews", err)
	}
	rows := make([]AddressReview, 0)
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, 0, fmt.Errorf("decode address reviews: %w", err)
	}
	return rows, total, nil
}
