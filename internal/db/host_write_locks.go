package db

import (
	"context"

	"github.com/jmoiron/sqlx"
)

// Host writers lock hosts in ascending ID order, then networks in ascending
// ID order. Before writing hosts in separate statements, lock every network
// those statements will affect. The count trigger does this for one statement.
func lockHostCountNetworks(ctx context.Context, tx *sqlx.Tx, oldIP, newIP string) error {
	const query = `SELECT FROM lock_host_count_networks(ARRAY[$1::inet, $2::inet])`
	_, err := tx.ExecContext(ctx, query, oldIP, newIP)
	return sanitizeDBError("lock networks for host counts", err)
}

const orderedHostIDsForUpdateSQL = `SELECT id FROM hosts
	WHERE id = ANY($1::uuid[]) ORDER BY id FOR NO KEY UPDATE`
