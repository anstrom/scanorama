package api

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blockingImports stands in for the scan service while an imported scan's
// results are being stored.
type blockingImports struct {
	waiting chan struct{}
	stored  chan struct{}
}

func (b *blockingImports) WaitForImports(ctx context.Context) error {
	close(b.waiting)
	select {
	case <-b.stored:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A scan left running is called interrupted by the server built next, so a
// stopping server lets an imported scan's results finish storing.
func TestServer_Stop_WaitsForImportsBeingStored(t *testing.T) {
	cfg := createTestConfig()
	cfg.API.Port = 0
	server, err := New(cfg, nil)
	require.NoError(t, err)
	imports := &blockingImports{waiting: make(chan struct{}), stored: make(chan struct{})}
	server.imports = imports
	require.NoError(t, server.Listen())
	go func() { _ = server.Start(context.Background()) }()
	require.Eventually(t, server.IsRunning, 2*time.Second, 10*time.Millisecond)

	stopped := make(chan error, 1)
	go func() { stopped <- server.Stop() }()

	select {
	case <-imports.waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not wait for the imports")
	}
	select {
	case <-stopped:
		t.Fatal("Stop returned while an import was still being stored")
	case <-time.After(50 * time.Millisecond):
	}
	close(imports.stored)
	select {
	case err := <-stopped:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return once the imports were stored")
	}
}

// Without a database nothing is imported, and Stop has nothing to wait for.
func TestServer_Stop_WithoutImportsReturns(t *testing.T) {
	cfg := createTestConfig()
	cfg.API.Port = 0
	server, err := New(cfg, nil)
	require.NoError(t, err)
	require.NoError(t, server.Listen())
	go func() { _ = server.Start(context.Background()) }()
	require.Eventually(t, server.IsRunning, 2*time.Second, 10*time.Millisecond)

	require.NoError(t, server.Stop())
}
