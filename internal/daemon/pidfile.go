package daemon

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	args, err := processArgs(pid)
	isDaemon := false
	if err == nil {
		isDaemon, err = isDaemonCommand(pid, args)
	}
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

// processArgs returns the command line of pid. It is empty for a process that
// has exited but was not reaped yet.
func processArgs(pid int) ([]string, error) {
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil {
			return nil, err
		}
		return strings.FieldsFunc(string(data), func(r rune) bool { return r == 0 }), nil
	}
	//nolint:gosec // the only variable argument is a number
	out, err := exec.Command("ps", "-ww", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return nil, fmt.Errorf("run ps: %w", err)
	}
	return strings.Fields(string(out)), nil
}

// processExited reports whether pid is gone, or has exited and only waits to
// be reaped.
func processExited(pid int) bool {
	if !processAlive(pid) {
		return true
	}
	args, err := processArgs(pid)
	return err == nil && len(args) == 0
}

// isDaemonCommand reports whether args, the command line of pid, is
// "scanorama daemon start" with flags anywhere. The executable is identified
// by the module it was built from, because any program can call itself
// scanorama. The name only decides when the executable cannot be read.
func isDaemonCommand(pid int, args []string) (bool, error) {
	i := slices.Index(args, "daemon")
	if i < 1 || !slices.Contains(args[i+1:], "start") {
		return false, nil
	}
	isScanorama, err := isScanoramaBinary(pid)
	if err != nil && filepath.Base(args[0]) == binaryName {
		return true, nil
	}
	return isScanorama, err
}

// isScanoramaBinary reports whether pid runs a build of scanorama. Only root
// and the owner of the process can read that.
func isScanoramaBinary(pid int) (bool, error) {
	if runtime.GOOS != "linux" {
		return false, errors.New("its executable cannot be identified on this system")
	}
	exe, err := os.Open(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return false, err
	}
	defer func() { _ = exe.Close() }()
	info, err := buildinfo.Read(exe)
	if err != nil {
		return false, nil //nolint:nilerr // not a Go program
	}
	return info.Main.Path == modulePath, nil
}
