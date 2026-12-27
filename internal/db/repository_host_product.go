// Package db — the product a user says a host is.
package db

import (
	"context"
	"database/sql"
	stderrors "errors"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/errors"
)

// The answers a user can give about a host's product.
const (
	// ProductConfirmed names a catalog product.
	ProductConfirmed = "confirmed"
	// ProductNone records that none of the offered products fits.
	ProductNone = "none"
	// ProductUnknown records that the user does not know.
	ProductUnknown = "unknown"
)

// HostProductConfirmation is a user-supplied annotation. Automatic product
// matching, device type and public contributions never read it.
type HostProductConfirmation struct {
	// Status is ProductConfirmed, ProductNone or ProductUnknown.
	Status string
	// ProductID is set only with ProductConfirmed.
	ProductID string
	// Model is optional and set only with ProductConfirmed.
	Model string
	// Reason is the user's own note, "" without one.
	Reason string
	// ConfirmedAt is when the answer was saved; the database sets it.
	ConfirmedAt time.Time
}

// GetHostProductConfirmation returns the user's answer for a host, or nil
// when the user has not given one.
func (r *HostRepository) GetHostProductConfirmation(
	ctx context.Context, hostID uuid.UUID,
) (*HostProductConfirmation, error) {
	var status, productID, model, reason sql.NullString
	var confirmedAt sql.NullTime
	err := r.db.QueryRowContext(ctx, `
		SELECT product_confirmation_status, product_confirmation_id,
		       product_confirmation_model, product_confirmation_reason, product_confirmed_at
		FROM hosts
		WHERE id = $1`, hostID).Scan(&status, &productID, &model, &reason, &confirmedAt)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, errors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, sanitizeDBError("get host product confirmation", err)
	}
	if !status.Valid {
		return nil, nil
	}
	return &HostProductConfirmation{
		Status: status.String, ProductID: productID.String, Model: model.String,
		Reason: reason.String, ConfirmedAt: confirmedAt.Time,
	}, nil
}

// SetHostProductConfirmation replaces the user's answer for a host and
// returns it as saved. confirmation.ConfirmedAt is ignored.
func (r *HostRepository) SetHostProductConfirmation(
	ctx context.Context, hostID uuid.UUID, confirmation HostProductConfirmation,
) (*HostProductConfirmation, error) {
	err := r.db.QueryRowContext(ctx, `
		UPDATE hosts
		SET product_confirmation_status = $2,
		    product_confirmation_id = NULLIF($3, ''),
		    product_confirmation_reason = NULLIF($4, ''),
		    product_confirmation_model = NULLIF($5, ''),
		    product_confirmed_at = NOW()
		WHERE id = $1
		RETURNING product_confirmed_at`,
		hostID, confirmation.Status, confirmation.ProductID, confirmation.Reason, confirmation.Model,
	).Scan(&confirmation.ConfirmedAt)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, errors.ErrNotFoundWithID("host", hostID.String())
	}
	if err != nil {
		return nil, sanitizeDBError("set host product confirmation", err)
	}
	return &confirmation, nil
}

// ClearHostProductConfirmation removes the user's answer. Clearing a host
// that has none succeeds.
func (r *HostRepository) ClearHostProductConfirmation(ctx context.Context, hostID uuid.UUID) error {
	result, err := r.db.ExecContext(ctx, `
		UPDATE hosts
		SET product_confirmation_status = NULL, product_confirmation_id = NULL,
		    product_confirmation_model = NULL, product_confirmation_reason = NULL, product_confirmed_at = NULL
		WHERE id = $1`, hostID)
	if err != nil {
		return sanitizeDBError("clear host product confirmation", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return sanitizeDBError("clear host product confirmation", err)
	}
	if n == 0 {
		return errors.ErrNotFoundWithID("host", hostID.String())
	}
	return nil
}
