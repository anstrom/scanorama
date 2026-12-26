package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"time"

	"github.com/anstrom/scanorama/internal/logging"
)

const (
	// serverStopGrace is how much longer than daemon.shutdown_timeout, which
	// api.Server applies itself, to wait for Start to return after cancel, so
	// that its result is seen. Draining in-flight scans can still take longer.
	serverStopGrace = 10 * time.Second
	// startupSleep is how long a server must survive before it is reported
	// as started, so an early failure such as a taken port surfaces first.
	startupSleep = 100 * time.Millisecond
)

// addDuration returns a+b for positive durations, or the longest duration when
// the sum does not fit.
func addDuration(a, b time.Duration) time.Duration {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// serverStarter is the part of *api.Server that serveUntilSignal drives.
// Start blocks until ctx is cancelled, then stops the server and returns.
type serverStarter interface {
	Start(ctx context.Context) error
}

// serveUntilSignal starts the server once, runs it until a signal arrives or
// it fails, then cancels its context and waits for it to stop. Start must be
// called only here: it stops the server when its context ends, and an
// http.Server cannot be started again once it has been shut down.
//
// onStarted runs once the server has survived the startup window; if it
// returns an error the server is stopped and that error returned. stopTimeout
// bounds the wait for the server to stop.
func serveUntilSignal(
	srv serverStarter, sigChan <-chan os.Signal, logger *logging.Logger, stopTimeout time.Duration,
	onStarted func() error,
) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serverDone := make(chan error, 1)
	go func() {
		serverDone <- srv.Start(ctx)
	}()

	// Let an early failure, such as the port being taken, surface before
	// claiming the server is up.
	select {
	case err := <-serverDone:
		return unexpectedServerStop(err, logger)
	case <-time.After(startupSleep):
	}
	if err := onStarted(); err != nil {
		cancel()
		if stopErr := awaitServerStop(serverDone, logger, stopTimeout); stopErr != nil {
			logger.Error("Server stop after startup failure", "error", stopErr)
		}
		return err
	}

	select {
	case sig := <-sigChan:
		logger.Info("Received shutdown signal", "signal", sig.String())
		fmt.Printf("\nReceived %s signal, shutting down gracefully...\n", sig.String())
	case err := <-serverDone:
		return unexpectedServerStop(err, logger)
	}

	cancel()
	return awaitServerStop(serverDone, logger, stopTimeout)
}

// unexpectedServerStop reports a server that returned before it was asked to stop.
func unexpectedServerStop(err error, logger *logging.Logger) error {
	if err == nil {
		err = fmt.Errorf("server stopped unexpectedly")
	}
	logger.Error("API server error", "error", err)
	return fmt.Errorf("API server error: %w", err)
}

// awaitServerStop waits for Start to return after its context was cancelled.
func awaitServerStop(serverDone <-chan error, logger *logging.Logger, timeout time.Duration) error {
	select {
	case err := <-serverDone:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("Server shutdown error", "error", err)
			return fmt.Errorf("server shutdown failed: %w", err)
		}
		fmt.Println("Server stopped successfully")
		return nil
	case <-time.After(timeout):
		logger.Warn("Shutdown timeout exceeded, forcing stop")
		fmt.Println("Shutdown timeout exceeded, server may not have stopped cleanly")
		return fmt.Errorf("shutdown timeout exceeded")
	}
}
