package daemon

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// ErrInvalidPIDFile is returned for a PID file that does not hold a PID.
var ErrInvalidPIDFile = errors.New("invalid PID file")

// binaryName is the name the scanorama binary is released under.
const binaryName = "scanorama"

// modulePath is the Go module that scanorama binaries are built from.
const modulePath = "github.com/anstrom/scanorama"

// ReadPIDFile returns the PID stored in path. A missing file is reported as
// os.ErrNotExist and unusable content as ErrInvalidPIDFile.
func ReadPIDFile(path string) (int, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the operator's --pid-file or daemon.pid_file
	if err != nil {
		return 0, fmt.Errorf("read PID file: %w", err)
	}
	// 0 and negative numbers address process groups when signaled.
	// PIDs are 32-bit: kill would cut a larger number down to another PID.
	pid, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 32)
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("%w: %s does not contain a process ID", ErrInvalidPIDFile, path)
	}
	return int(pid), nil
}

// IsDaemonProcess reports whether pid is a running scanorama daemon, whoever
// owns it. PIDs are reused, so a live process alone does not prove that a PID
// file is current. It returns an error when the process may be a daemon but
// cannot be identified.
func IsDaemonProcess(pid int) (bool, error) {
	if !processAlive(pid) {
		return false, nil
	}
	isDaemon, err := hostProcesses.isDaemon(pid)
	if err != nil {
		if processExited(pid) {
			return false, nil // since the first check
		}
		return false, fmt.Errorf("cannot tell whether process %d is a scanorama daemon: %w", pid, err)
	}
	return isDaemon, nil
}

// CheckNotRunning returns an error when the PID file at path names a running
// daemon or cannot be checked. A missing, invalid or stale file is fine.
func CheckNotRunning(path string) error {
	pid, err := ReadPIDFile(path)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrInvalidPIDFile) {
		return nil
	}
	if err != nil {
		return err
	}
	// A daemon calls this before it writes its own PID, so a file that names
	// it is left over from an earlier one, e.g. PID 1 of a restarted container.
	if pid == os.Getpid() {
		return nil
	}
	running, err := IsDaemonProcess(pid)
	if err != nil {
		return fmt.Errorf("check PID file %s: %w", path, err)
	}
	if running {
		return fmt.Errorf("daemon already running with PID %d (PID file: %s)", pid, path)
	}
	return nil
}

// processAlive reports whether pid exists. EPERM means that it does and
// belongs to another user.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// processSource reads what the operating system knows about a process.
// hostProcesses, defined per platform, is the one for this system.
type processSource struct {
	// args returns the command line of pid. It is empty for a process that
	// has exited but was not reaped yet.
	args func(pid int) ([]string, error)
	// executable returns a path to the file that pid runs, as the kernel
	// reports it: the process chooses its own arguments.
	executable func(pid int) (string, error)
	// trustName accepts a process named scanorama when its executable
	// cannot be read.
	trustName bool
}

// processExited reports whether pid is gone, or has exited and only waits to
// be reaped.
func processExited(pid int) bool {
	if !processAlive(pid) {
		return true
	}
	args, err := hostProcesses.args(pid)
	return err == nil && len(args) == 0
}

// isDaemon reports whether pid runs "scanorama daemon start" with flags
// anywhere. The executable is identified by the module it was built from,
// because any program can call itself scanorama.
func (s processSource) isDaemon(pid int) (bool, error) {
	args, argsErr := s.args(pid)
	if argsErr == nil && !isDaemonStart(args) {
		return false, nil
	}
	isScanorama, exeErr := s.runsScanorama(pid)
	switch {
	case exeErr == nil && !isScanorama:
		return false, nil
	case argsErr != nil:
		return false, argsErr
	case exeErr != nil && s.trustName && filepath.Base(args[0]) == binaryName:
		return true, nil
	}
	return isScanorama, exeErr
}

// isDaemonStart reports whether args hold the subcommand "daemon start".
func isDaemonStart(args []string) bool {
	i := slices.Index(args, "daemon")
	return i >= 1 && slices.Contains(args[i+1:], "start")
}

// runsScanorama reports whether the executable of pid is a build of scanorama.
func (s processSource) runsScanorama(pid int) (bool, error) {
	path, err := s.executable(pid)
	if err != nil {
		return false, err
	}
	exe, err := os.Open(path) //nolint:gosec // the path comes from the kernel
	if err != nil {
		return false, err
	}
	defer func() { _ = exe.Close() }()
	info, err := buildinfo.Read(exe)
	if err != nil {
		return false, nil // The executable is not a Go program.
	}
	return info.Main.Path == modulePath, nil
}
