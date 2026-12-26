package helpers

import (
	"context"
	"time"

	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/db"
)

const dropDatabaseTimeout = 30 * time.Second

// DropScratchDatabase drops a database that a test created, through admin, a
// connection to another database. Close the test's own connections to it first.
//
// It does not use WITH (FORCE): that fails at once when an autovacuum worker is
// in the database and the role is neither a superuser nor a member of
// pg_signal_backend. The plain form stops such workers itself, and waits up to
// five seconds for other sessions to end.
//
// A failure leaves a database behind but says nothing about the code under
// test, so it goes to logf (t.Logf in a test) with the database's name. There
// is no context parameter because cleanups run after the test's is canceled.
func DropScratchDatabase(admin *db.DB, name string, logf func(format string, args ...any)) {
	ctx, cancel := context.WithTimeout(context.Background(), dropDatabaseTimeout)
	defer cancel()
	stmt := "DROP DATABASE IF EXISTS " + pq.QuoteIdentifier(name)
	if _, err := admin.ExecContext(ctx, stmt); err != nil { //nolint:forbidigo // only tests import this package
		logf("Warning: could not drop scratch database %s: %v", name, err)
	}
}
