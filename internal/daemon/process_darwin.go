package daemon

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Values from the XNU sources, which golang.org/x/sys/unix does not define.
const (
	zombieState = 5      // SZOMB, sys/proc.h
	exitingFlag = 0x2000 // P_WEXIT, sys/proc.h

	callPIDInfo     = 2        // PROC_INFO_CALL_PIDINFO, sys/proc_info_private.h
	flavorPIDPath   = 11       // PROC_PIDPATHINFO, sys/proc_info.h
	pidPathInfoSize = 4 * 1024 // PROC_PIDPATHINFO_MAXSIZE, sys/proc_info.h
)

// Everybody can look up the executable of a process here, but only root and
// its owner the arguments. A name is never enough.
var hostProcesses = processSource{args: sysctlArgs, executable: kernelExecutable}

func sysctlArgs(pid int) ([]string, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return nil, fmt.Errorf("look up the process: %w", err)
	}
	if info.Proc.P_stat == zombieState || info.Proc.P_flag&exitingFlag != 0 {
		return nil, nil
	}
	data, err := unix.SysctlRaw("kern.procargs2", pid)
	if errors.Is(err, unix.EINVAL) {
		return nil, fmt.Errorf("only root and the owner of the process can read its arguments: %w", err)
	}
	if err != nil {
		return nil, fmt.Errorf("read its arguments: %w", err)
	}
	return parseProcArgs(data)
}

// kernelExecutable does what proc_pidpath of libproc does, without cgo. The
// path in kern.procargs2 would not do: it is the one given to exec, which can
// be relative, and the process can overwrite it. The call fails when the
// executable was deleted.
func kernelExecutable(pid int) (string, error) {
	buf := make([]byte, pidPathInfoSize)
	//nolint:staticcheck // golang.org/x/sys has no wrapper for this system call
	_, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, callPIDInfo, uintptr(pid), flavorPIDPath, 0,
		// The kernel gets the buffer together with its size.
		// nosemgrep: go.lang.security.audit.unsafe.use-of-unsafe-block
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if errno != 0 {
		return "", fmt.Errorf("look up its executable: %w", errno)
	}
	path := unix.ByteSliceToString(buf)
	if path == "" {
		return "", errors.New("look up its executable: no path")
	}
	return path, nil
}
