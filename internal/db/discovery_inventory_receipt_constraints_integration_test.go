//go:build integration

package db

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// receiptDigestLen is the length of a SHA-256 report digest.
const receiptDigestLen = 32

// inventoryReceipt is one row of discovery_inventory_receipts. Fields are `any`
// so a case can set them to nil for SQL NULL.
type inventoryReceipt struct {
	run, ip, host, outcome, candidate, digest any
}

func newInventoryReceipt(run uuid.UUID, ip string) inventoryReceipt {
	return inventoryReceipt{
		run: run, ip: ip, host: uuid.New(), outcome: "created",
		digest: bytes.Repeat([]byte{0xab}, receiptDigestLen),
	}
}

func (r inventoryReceipt) insert(ctx context.Context, database *DB) error {
	_, err := database.ExecContext(ctx, `INSERT INTO discovery_inventory_receipts
		(run_id, observed_ip, host_id, outcome, candidate_id, report_digest)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		r.run, r.ip, r.host, r.outcome, r.candidate, r.digest)
	return err
}

func insertReceiptRun(t *testing.T, database *DB) uuid.UUID {
	t.Helper()
	return inventoryExec(t, database, `INSERT INTO discovery_jobs (network, method, status)
		VALUES ('192.0.2.0/24', 'ping', 'completed') RETURNING id`)
}

func TestDiscoveryInventoryReceiptConstraints(t *testing.T) {
	ctx := t.Context()
	database, _ := newDiscoveryScratchDB(ctx, t, "")
	run := insertReceiptRun(t, database)
	held := func(r *inventoryReceipt) { r.outcome, r.candidate = "held", uuid.New() }

	for i, tc := range []struct {
		name string
		edit func(*inventoryReceipt)
		code pqerror.Code // "" means valid
	}{
		{"created", func(*inventoryReceipt) {}, ""},
		{"updated", func(r *inventoryReceipt) { r.outcome = "updated" }, ""},
		{"held with candidate", held, ""},
		{"explicit /32", func(r *inventoryReceipt) { r.ip = "192.0.2.200/32" }, ""},
		{"ipv6", func(r *inventoryReceipt) { r.ip = "2001:db8::1" }, ""},
		{"explicit /128", func(r *inventoryReceipt) { r.ip = "2001:db8::2/128" }, ""},
		{"ipv4 /24 host", func(r *inventoryReceipt) { r.ip = "192.0.2.201/24" }, pqerror.CheckViolation},
		{"ipv4 /24 network", func(r *inventoryReceipt) { r.ip = "198.51.100.0/24" }, pqerror.CheckViolation},
		{"ipv4 /31", func(r *inventoryReceipt) { r.ip = "192.0.2.202/31" }, pqerror.CheckViolation},
		{"ipv6 /64", func(r *inventoryReceipt) { r.ip = "2001:db8::3/64" }, pqerror.CheckViolation},
		{"ipv6 /127", func(r *inventoryReceipt) { r.ip = "2001:db8::4/127" }, pqerror.CheckViolation},
		{"unknown outcome", func(r *inventoryReceipt) { r.outcome = "deleted" }, pqerror.CheckViolation},
		{"uppercase outcome", func(r *inventoryReceipt) { r.outcome = "CREATED" }, pqerror.CheckViolation},
		{"held without candidate", func(r *inventoryReceipt) { r.outcome = "held" }, pqerror.CheckViolation},
		{"created with candidate", func(r *inventoryReceipt) { r.candidate = uuid.New() }, pqerror.CheckViolation},
		{"updated with candidate", func(r *inventoryReceipt) {
			r.outcome, r.candidate = "updated", uuid.New()
		}, pqerror.CheckViolation},
		{"empty digest", func(r *inventoryReceipt) { r.digest = []byte{} }, pqerror.CheckViolation},
		{"short digest", func(r *inventoryReceipt) {
			r.digest = make([]byte, receiptDigestLen-1)
		}, pqerror.CheckViolation},
		{"long digest", func(r *inventoryReceipt) {
			r.digest = make([]byte, receiptDigestLen+1)
		}, pqerror.CheckViolation},
		{"unknown run", func(r *inventoryReceipt) { r.run = uuid.New() }, pqerror.ForeignKeyViolation},
		{"null run", func(r *inventoryReceipt) { r.run = nil }, pqerror.NotNullViolation},
		{"null ip", func(r *inventoryReceipt) { r.ip = nil }, pqerror.NotNullViolation},
		{"null host", func(r *inventoryReceipt) { r.host = nil }, pqerror.NotNullViolation},
		{"null outcome", func(r *inventoryReceipt) { r.outcome = nil }, pqerror.NotNullViolation},
		{"null digest", func(r *inventoryReceipt) { r.digest = nil }, pqerror.NotNullViolation},
	} {
		// Each case gets its own address and host so only the edited field can fail.
		r := newInventoryReceipt(run, fmt.Sprintf("192.0.2.%d", i+1))
		tc.edit(&r)
		err := r.insert(ctx, database)
		if tc.code == "" {
			require.NoError(t, err, tc.name)
			continue
		}
		requireCandidateError(t, err, tc.code, tc.name)
	}

	var ips []string
	require.NoError(t, database.SelectContext(ctx, &ips, `SELECT observed_ip::text
		FROM discovery_inventory_receipts WHERE run_id = $1
		AND recorded_at BETWEEN (SELECT created_at FROM discovery_jobs WHERE id=$1) AND clock_timestamp()`, run))
	assert.ElementsMatch(t, []string{
		"192.0.2.1/32", "192.0.2.2/32", "192.0.2.3/32", "192.0.2.200/32", "2001:db8::1/128", "2001:db8::2/128",
	}, ips, "only the valid cases are stored, as single addresses")

	_, err := database.ExecContext(ctx, `INSERT INTO discovery_inventory_receipts
		(run_id, observed_ip, host_id, outcome, report_digest, recorded_at)
		VALUES ($1, '192.0.2.250', $2, 'created', $3, NULL)`,
		run, uuid.New(), make([]byte, receiptDigestLen))
	requireCandidateError(t, err, pqerror.NotNullViolation, "explicit null recorded_at")
}
