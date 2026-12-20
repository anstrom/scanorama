package db

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

const (
	correctionMerge = "merge"
	mergeResource   = "device merge"
)

var evidenceVersionPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// DeviceMergeRequest confirms a reviewed merge. EvidenceVersion is the
// value PreviewDeviceMerge returned for the state the operator saw.
type DeviceMergeRequest struct {
	EvidenceVersion string
	Reason          string
}

func (r DeviceMergeRequest) normalize(source, target uuid.UUID) (DeviceMergeRequest, error) {
	r.EvidenceVersion = strings.TrimSpace(r.EvidenceVersion)
	r.Reason = strings.TrimSpace(r.Reason)
	if err := validateMergeDevices(source, target); err != nil {
		return r, err
	}
	invalid := func(msg string) (DeviceMergeRequest, error) {
		return r, apierrors.NewScanError(apierrors.CodeValidation, msg)
	}
	switch {
	case !evidenceVersionPattern.MatchString(r.EvidenceVersion):
		return invalid("reviewed evidence version is required")
	case r.Reason == "":
		return invalid("reason is required")
	case utf8.RuneCountInString(r.Reason) > maxCorrectionReason:
		return invalid("reason is too long")
	}
	return r, nil
}

// Validate checks the request before the handler calls the service.
func (r DeviceMergeRequest) Validate(source, target uuid.UUID) error {
	_, err := r.normalize(source, target)
	return err
}

func validateMergeDevices(source, target uuid.UUID) error {
	switch {
	case source == uuid.Nil || target == uuid.Nil:
		return apierrors.NewScanError(apierrors.CodeValidation, "source and target device IDs are required")
	case source == target:
		return apierrors.NewScanError(apierrors.CodeValidation, "target device must differ from the source device")
	}
	return nil
}

// PreviewDeviceMerge shows what merging source into target would change,
// with the evidence version MergeDevices requires. It reads one snapshot
// and writes nothing.
func (r *DeviceRepository) PreviewDeviceMerge(
	ctx context.Context, source, target uuid.UUID,
) (*DeviceMergePreview, error) {
	if err := validateMergeDevices(source, target); err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, sanitizeDBError("begin device merge preview", err)
	}
	defer rollbackTx(tx)
	return loadDeviceMerge(ctx, tx, source, target)
}

// MergeDevices retires source into target. The target keeps its ID and name,
// gains the source's current addresses, known MACs and names, and fills each
// empty setting group from the source. History, retired addresses and
// dismissed suggestions stay recorded under the source, which remains readable
// and links to the target. An exact retry succeeds without writing.
func (r *DeviceRepository) MergeDevices(
	ctx context.Context, source, target uuid.UUID, change DeviceMergeRequest, actor DecisionActor,
) error {
	change, err := change.normalize(source, target)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx)
	if err != nil {
		return sanitizeDBError("begin device merge", err)
	}
	defer rollbackTx(tx)

	m := &deviceMerge{tx: tx, source: source, target: target, change: change}
	if err := m.lockDevices(ctx); err != nil {
		return err
	}
	done, err := m.replay(ctx)
	if err != nil || done {
		return err
	}
	if err := m.prepare(ctx); err != nil {
		return err
	}
	if err := m.apply(ctx, actor); err != nil {
		return err
	}
	return sanitizeDBError("commit device merge", tx.Commit())
}

// deviceMerge carries the locked state of one merge transaction.
type deviceMerge struct {
	tx             *sqlx.Tx
	source, target uuid.UUID
	change         DeviceMergeRequest

	state *DeviceMergePreview // read under every lock
}

// Merge writers lock both device rows FOR UPDATE in ID order before checking
// anything (see migration 083). New links, MAC and name rows take FOR KEY
// SHARE on their device and wait.
func (m *deviceMerge) lockDevices(ctx context.Context) error {
	const lock = `SELECT id FROM devices WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`
	var locked []uuid.UUID
	if err := m.tx.SelectContext(ctx, &locked, lock, pqUUIDs([]uuid.UUID{m.source, m.target})); err != nil {
		return sanitizeDBError("lock merged devices", err)
	}
	return nil
}

// A retry of the same review succeeds even after the devices changed. Any
// other request on that review conflicts. The device locks order this read
// after a concurrent identical merge.
func (m *deviceMerge) replay(ctx context.Context) (bool, error) {
	const query = `SELECT action, target_device_id, reason
		FROM device_corrections WHERE source_device_id=$1 AND basis_version=$2`
	var action, reason string
	var target uuid.UUID
	err := m.tx.QueryRowContext(ctx, query, m.source, m.change.EvidenceVersion).Scan(&action, &target, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, sanitizeDBError("check device merge", err)
	}
	if action != correctionMerge || target != m.target || reason != m.change.Reason {
		return false, apierrors.ErrConflictWithReason("device", "already corrected differently")
	}
	return true, nil
}
