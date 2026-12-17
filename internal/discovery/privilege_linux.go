//go:build linux

package discovery

import (
	"os"
	"os/exec"
	"syscall"
)

// fileCapsXattr is the extended attribute that holds file capabilities.
const fileCapsXattr = "security.capability"

// maxFileCapsSize fits every vfs_cap_data revision.
const maxFileCapsSize = 64

// detectRawSockets reports whether nmap gets raw sockets: as root, through
// ambient capabilities, or through the nmap binary's file capabilities (the
// documented setcap install).
func detectRawSockets() RawSocketAccess {
	return linuxRawSocketAccess(linuxSystem{
		euid:          os.Geteuid,
		processStatus: func() ([]byte, error) { return os.ReadFile("/proc/self/status") },
		lookPath:      exec.LookPath,
		fileCaps:      readFileCapsXattr,
	})
}

// readFileCapsXattr reads path's security.capability attribute.
func readFileCapsXattr(path string) ([]byte, error) {
	buf := make([]byte, maxFileCapsSize)
	n, err := syscall.Getxattr(path, fileCapsXattr, buf)
	if err != nil { // ENODATA: no file capabilities
		return nil, err
	}
	return buf[:n], nil
}
