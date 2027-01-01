package daemon

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
)

// =============================================================================
// Core Daemon Functionality Tests
// =============================================================================

func TestNewDaemon(t *testing.T) {
	cfg := &config.Config{
		Daemon: config.DaemonConfig{
			User:    "nobody",
			Group:   "nobody",
			PIDFile: filepath.Join(t.TempDir(), "test.pid"),
		},
	}

	d := New(cfg)

	if d == nil {
		t.Fatal("New() returned nil daemon")
	}

	if d.config != cfg {
		t.Error("New() did not set config correctly")
	}

	if d.logger == nil {
		t.Error("New() did not initialize logger")
	}
}

// =============================================================================
// System Integration Tests
// =============================================================================

func TestPIDFileHandling(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "test.pid")
	cfg := &config.Config{
		Daemon: config.DaemonConfig{
			PIDFile: pidFile,
		},
	}

	d := New(cfg)

	// Test writing PID file
	if err := d.createPIDFile(); err != nil {
		t.Fatalf("createPIDFile() error = %v", err)
	}

	// Verify PID file content
	content, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("Failed to read PID file: %v", err)
	}

	expectedPID := fmt.Sprintf("%d", os.Getpid())
	if string(content) != expectedPID {
		t.Errorf("PID file content = %q, want %q", content, expectedPID)
	}

	// Test removing PID file
	d.cleanup()

	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Error("PID file was not removed")
	}
}

func TestPrivilegeDropping(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("Test requires root privileges")
	}

	tests := []struct {
		name      string
		config    config.DaemonConfig
		wantError bool
	}{
		{
			name: "valid user and group",
			config: config.DaemonConfig{
				User:  "nobody",
				Group: "nobody",
			},
			wantError: false,
		},
		{
			name: "invalid user",
			config: config.DaemonConfig{
				User:  "nonexistentuser",
				Group: "nobody",
			},
			wantError: true,
		},
		{
			name: "invalid group",
			config: config.DaemonConfig{
				User:  "nobody",
				Group: "nonexistentgroup",
			},
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := New(&config.Config{Daemon: tt.config})

			err := d.dropPrivileges()
			if (err != nil) != tt.wantError {
				t.Errorf("dropPrivileges() error = %v, wantError %v", err, tt.wantError)
			}
		})
	}
}

func TestSignalHandling(t *testing.T) {
	d := New(&config.Config{
		Daemon: config.DaemonConfig{
			PIDFile: filepath.Join(t.TempDir(), "test.pid"),
		},
	})

	// Setup signal handlers
	done := make(chan struct{})
	go func() {
		<-d.ctx.Done()
		close(done)
	}()
	d.setupSignalHandlers()

	// Send termination signal
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)

	// Wait for handler to process signal
	<-done
}

func TestWorkingDirectoryChange(t *testing.T) {
	// Save original working directory and restore it when done.
	originalDir, err := os.Getwd()
	require.NoError(t, err)
	defer func() {
		if err := os.Chdir(originalDir); err != nil {
			t.Logf("Warning: failed to restore working directory: %v", err)
		}
	}()

	tempDir := t.TempDir()
	cfg := &config.Config{
		Daemon: config.DaemonConfig{
			WorkDir: tempDir,
		},
	}

	d := New(cfg)

	require.NoError(t, os.Chdir(d.config.Daemon.WorkDir))

	cwd, err := os.Getwd()
	require.NoError(t, err)

	resolvedCwd, _ := filepath.EvalSymlinks(cwd)
	resolvedTempDir, _ := filepath.EvalSymlinks(tempDir)
	assert.Equal(t, resolvedTempDir, resolvedCwd)
}

// =============================================================================
// Configuration Management Tests
// =============================================================================

func TestReloadConfiguration(t *testing.T) {
	t.Run("returns error when no config file is set", func(t *testing.T) {
		d := New(&config.Config{
			API: config.APIConfig{Enabled: false},
		})
		// No SetConfigPath call, so there is no file to reload.
		err := d.reloadConfiguration()
		assert.ErrorContains(t, err, "no configuration file to reload")
	})
}

// =============================================================================
// Feature Tests
// =============================================================================

func TestToggleDebugMode(t *testing.T) {
	d := New(&config.Config{})

	// Test initial state
	if debugModeEnabled(d) {
		t.Error("Debug mode should be false initially")
	}

	// Test toggle to true
	d.toggleDebugMode()
	if !debugModeEnabled(d) {
		t.Error("Debug mode should be true after first toggle")
	}

	// Test toggle back to false
	d.toggleDebugMode()
	if debugModeEnabled(d) {
		t.Error("Debug mode should be false after second toggle")
	}
}

// =============================================================================
// Database Tests
// =============================================================================

func TestReconnectDatabase(t *testing.T) {
	// Test reconnection with invalid configuration should fail quickly
	t.Run("invalid config fails fast", func(t *testing.T) {
		d := New(&config.Config{
			Database: db.Config{
				// Invalid configuration - empty host
			},
		})
		d.reconnectBaseDelay = 5 * time.Millisecond

		// Set a short timeout to ensure the test doesn't hang
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		d.ctx = ctx

		err := d.reconnectDatabase()
		if err == nil {
			t.Error("Expected reconnection to fail with invalid config")
		}
	})

	t.Run("context cancellation", func(t *testing.T) {
		d := New(&config.Config{
			Database: db.Config{
				Host:     "nonexistent-host",
				Port:     5432,
				Username: "test",
				Password: "test",
				Database: "test",
			},
		})

		// Cancel context immediately
		ctx, cancel := context.WithCancel(context.Background())
		d.ctx = ctx
		cancel()

		err := d.reconnectDatabase()
		if err == nil {
			t.Error("Expected reconnection to fail with cancelled context")
		}
	})
}

// =============================================================================
// Concurrency and Performance Tests
// =============================================================================

func TestDebugModeConcurrency(t *testing.T) {
	d := New(&config.Config{})

	const numGoroutines = 10
	var wg sync.WaitGroup
	wg.Add(numGoroutines)

	// Test concurrent access to debug mode
	for i := 0; i < numGoroutines; i++ {
		go func() {
			defer wg.Done()
			d.toggleDebugMode()
			_ = debugModeEnabled(d)
		}()
	}

	wg.Wait()
	// Test passes if no race condition occurs
}

// =============================================================================
// Benchmark Tests
// =============================================================================

func BenchmarkDebugModeToggle(b *testing.B) {
	d := New(&config.Config{})

	// Suppress log output
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d.toggleDebugMode()
	}
}

func BenchmarkDebugModeEnabled(b *testing.B) {
	d := New(&config.Config{})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = debugModeEnabled(d)
	}
}

// debugModeEnabled reads the daemon's debug flag under its lock.
func debugModeEnabled(d *Daemon) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.debugMode
}
