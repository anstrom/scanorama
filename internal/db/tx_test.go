package db

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
)

type fakeTx struct{ err error }

func (f fakeTx) Rollback() error { return f.err }

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestRollbackTx(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		wantLog bool
	}{
		{name: "rolled back", err: nil, wantLog: false},
		{name: "already committed", err: sql.ErrTxDone, wantLog: false},
		{name: "wrapped tx done", err: fmt.Errorf("wrap: %w", sql.ErrTxDone), wantLog: false},
		{name: "real failure", err: errors.New("connection reset"), wantLog: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			buf := captureSlog(t)
			rollbackTx(fakeTx{err: tt.err})
			if tt.wantLog {
				assert.Contains(t, buf.String(), "error rolling back transaction")
			} else {
				assert.Empty(t, buf.String())
			}
		})
	}
}
