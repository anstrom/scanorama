// Package nmapexec runs the system nmap binary and makes sure no nmap
// process outlives the scan, or the scanorama process, that started it.
//
// It stands in for Ullaakut/nmap's Scanner.Run, keeping that library's
// option builders and XML types: Run builds the arguments with
// nmap.NewScanner, executes nmap itself and parses the output with
// nmap.Parse. Running nmap itself is what allows:
//
//   - a parent-death signal on Linux, so nmap is killed when scanorama dies,
//     even by SIGKILL or a crash (the library's WithCustomSysProcAttr hook is
//     handed a nil SysProcAttr in v3.1.0 and cannot set one);
//   - tracking every running nmap process, so Halt can kill them all on a
//     graceful shutdown even when the scan's own context is never canceled.
package nmapexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ullaakut/nmap/v3"
)

const (
	// binaryName is the nmap executable looked up in PATH.
	binaryName = "nmap"

	// waitDelay bounds how long Run waits for nmap's output pipes to close
	// once the process has been killed.
	waitDelay = 5 * time.Second

	// exitCodeInterrupted is nmap's exit status after SIGINT.
	exitCodeInterrupted = 130

	// resolveNameError marks a name-resolution failure in nmap's XML output.
	resolveNameError = "Error resolving name"
)

// ErrHalted is returned by Run for a scan that Halt killed, or that was
// refused because Halt was called and Resume has not been since. It wraps
// nmap.ErrScanInterrupt.
var ErrHalted = fmt.Errorf("%w: nmap processes are being stopped", nmap.ErrScanInterrupt)

// Run runs nmap with the given options and returns the parsed result and
// nmap's warnings. Canceling ctx, or calling Halt, kills the nmap process;
// Run returns only after it has exited.
//
// Errors match the ones Ullaakut/nmap's Scanner.Run returns: ErrScanTimeout
// when ctx's deadline passed, ErrScanInterrupt when ctx was cancelled (or
// ErrHalted, which wraps it), ErrRequiresRoot and ErrMallocFailed from
// nmap's stderr, the *exec.ExitError of a failed nmap, ErrParseOutput, and
// ErrResolveName or another error nmap reported in its XML.
//
// One error is Run's own: a *NoTargetsError when nmap scanned nothing and
// rejected at least one target, for example a name that does not resolve.
// nmap itself exits with status 0 then. When nmap rejects only some targets,
// Run succeeds; SkippedTargets finds the rejected ones in the warnings.
//
// Only the arguments the options produce are used: options that act on
// Scanner itself (WithBinaryPath, WithFilterHost, WithFilterPort,
// WithCustomSysProcAttr, streaming and progress) have no effect. Use
// RunBinary to run an nmap other than the one in PATH.
func Run(ctx context.Context, options ...nmap.Option) (*nmap.Run, []string, error) {
	return RunBinary(ctx, "", options...)
}

// RunBinary is Run with the nmap executable at binary, or the one in PATH
// when binary is "".
//
// In a test binary it runs the Runner set by SetForTest; without one it
// refuses to start nmap (see ErrDisabledInTests).
func RunBinary(ctx context.Context, binary string, options ...nmap.Option) (*nmap.Run, []string, error) {
	return (*current.Load())(ctx, binary, options...)
}

// execNmap runs the nmap executable at binary, or the one in PATH when
// binary is "".
func execNmap(ctx context.Context, binary string, options ...nmap.Option) (*nmap.Run, []string, error) {
	if binary != "" {
		// Keeps NewScanner from requiring an nmap in PATH.
		options = append(slices.Clip(options), nmap.WithBinaryPath(binary))
	}
	scanner, err := nmap.NewScanner(ctx, options...)
	if err != nil {
		return nil, nil, err
	}
	if binary == "" {
		// NewScanner found nmap in PATH too, but does not expose the path.
		if binary, err = exec.LookPath(binaryName); err != nil {
			return nil, nil, nmap.ErrNmapNotInstalled
		}
	}

	runCtx, release, err := tracked.add(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer release()

	// -oX - writes the XML report to stdout, as Scanner.Run does.
	args := slices.Concat(scanner.Args(), []string{"-oX", "-"})
	stdout, stderr, runErr := execute(runCtx, binary, args)
	return parseResult(runCtx, stdout, stderr, runErr)
}

// execute runs binary to completion, killing it when ctx is done.
func execute(ctx context.Context, binary string, args []string) (stdout, stderr []byte, err error) {
	// The parent-death signal fires when the thread that started the child
	// exits, not the process. Keep this goroutine on its thread until nmap
	// has exited, so the runtime cannot retire that thread under it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var outBuf, errBuf bytes.Buffer
	// binary is nmap from PATH and args come from nmap options; no shell.
	cmd := exec.CommandContext(ctx, binary, args...) //nolint:gosec // see above
	cmd.SysProcAttr = sysProcAttr()
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	cmd.WaitDelay = waitDelay

	err = cmd.Run()
	return outBuf.Bytes(), errBuf.Bytes(), err
}

// parseResult turns nmap's output and exit into a result, in the same order
// of precedence as Ullaakut/nmap: stderr errors, then context, then exit
// status, then the XML report. A report without scanned hosts is an error when
// stderr says that nmap rejected a target (see NoTargetsError).
func parseResult(ctx context.Context, stdout, stderr []byte, runErr error) (*nmap.Run, []string, error) {
	warnings := stderrWarnings(stderr)
	if err := stderrError(warnings); err != nil {
		return nil, warnings, err
	}

	switch {
	case errors.Is(context.Cause(ctx), ErrHalted):
		return nil, warnings, ErrHalted
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, warnings, nmap.ErrScanTimeout
	case errors.Is(ctx.Err(), context.Canceled):
		return nil, warnings, nmap.ErrScanInterrupt
	case runErr != nil:
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) && exitErr.ExitCode() == exitCodeInterrupted {
			return nil, warnings, nmap.ErrScanInterrupt
		}
		return nil, warnings, runErr
	}

	result := &nmap.Run{}
	if err := nmap.Parse(stdout, result); err != nil {
		return nil, append(warnings, err.Error()), nmap.ErrParseOutput
	}
	if msg := result.Stats.Finished.ErrorMsg; msg != "" {
		if strings.Contains(msg, resolveNameError) {
			return nil, warnings, nmap.ErrResolveName
		}
		return nil, warnings, errors.New(msg)
	}
	if err := noTargetsError(result, warnings); err != nil {
		return nil, warnings, err
	}
	return result, warnings, nil
}

// stderrWarnings splits nmap's stderr into trimmed lines.
func stderrWarnings(stderr []byte) []string {
	trimmed := strings.Trim(string(stderr), "\n ")
	if trimmed == "" {
		return []string{}
	}
	lines := strings.Split(trimmed, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	return lines
}

// stderrError reports the stderr lines that mean the scan failed.
func stderrError(warnings []string) error {
	for _, w := range warnings {
		switch {
		case strings.Contains(w, "Malloc Failed!"):
			return nmap.ErrMallocFailed
		case strings.Contains(w, "requires root privileges."):
			return nmap.ErrRequiresRoot
		}
	}
	return nil
}

// registry tracks the nmap processes Run has started.
type registry struct {
	mu      sync.Mutex
	halted  bool // set by Halt, cleared by Resume; Run refuses to start nmap while set
	running map[*process]struct{}
}

// process is one running nmap.
type process struct {
	cancel context.CancelCauseFunc
	done   chan struct{} // closed once nmap has exited
}

var tracked = &registry{running: make(map[*process]struct{})}

// add registers a process about to start. The returned context is canceled
// by Halt; release must be called once the process has exited.
func (r *registry) add(ctx context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.halted {
		return nil, nil, ErrHalted
	}
	runCtx, cancel := context.WithCancelCause(ctx)
	p := &process{cancel: cancel, done: make(chan struct{})}
	r.running[p] = struct{}{}
	release := func() {
		r.mu.Lock()
		delete(r.running, p)
		r.mu.Unlock()
		cancel(nil)
		close(p.done)
	}
	return runCtx, release, nil
}

// Halt kills every nmap process started by Run and waits until they have
// exited, or until ctx is done. From then on Run refuses to start nmap and
// returns ErrHalted, until Resume is called: a process that is shutting
// down must not start nmap again, whichever goroutine asks.
func Halt(ctx context.Context) error {
	return tracked.halt(ctx)
}

// Resume lets Run start nmap again after Halt, for a server started again
// in the same process.
func Resume() {
	tracked.resume()
}

func (r *registry) halt(ctx context.Context) error {
	r.mu.Lock()
	r.halted = true
	procs := make([]*process, 0, len(r.running))
	for p := range r.running {
		p.cancel(ErrHalted)
		procs = append(procs, p)
	}
	r.mu.Unlock()

	for _, p := range procs {
		select {
		case <-p.done:
		case <-ctx.Done():
			return fmt.Errorf("waiting for nmap processes to exit: %w", ctx.Err())
		}
	}
	return nil
}

func (r *registry) resume() {
	r.mu.Lock()
	r.halted = false
	r.mu.Unlock()
}
