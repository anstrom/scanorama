package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/anstrom/scanorama/internal/logging"
)

const (
	// serverShutdownTimeout bounds the wait for Start to return after cancel.
	// It exceeds api.Server's own 30s HTTP shutdown so that result is seen;
	// draining in-flight scans can still take longer.
	serverShutdownTimeout = 40 * time.Second
	// startupSleep is how long a server must survive before it is reported
	// as started, so an early failure such as a taken port surfaces first.
	startupSleep = 100 * time.Millisecond
)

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
// returns an error the server is stopped and that error returned.
func serveUntilSignal(
	srv serverStarter, sigChan <-chan os.Signal, logger *logging.Logger, onStarted func() error,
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
		if stopErr := awaitServerStop(serverDone, logger); stopErr != nil {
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
	return awaitServerStop(serverDone, logger)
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
func awaitServerStop(serverDone <-chan error, logger *logging.Logger) error {
	select {
	case err := <-serverDone:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("Server shutdown error", "error", err)
			return fmt.Errorf("server shutdown failed: %w", err)
		}
		fmt.Println("Server stopped successfully")
		return nil
	case <-time.After(serverShutdownTimeout):
		logger.Warn("Shutdown timeout exceeded, forcing stop")
		fmt.Println("Shutdown timeout exceeded, server may not have stopped cleanly")
		return fmt.Errorf("shutdown timeout exceeded")
	}
}
