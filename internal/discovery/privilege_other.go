//go:build !linux

package discovery

import "os"

// detectRawSockets reports whether nmap gets raw sockets. Outside Linux only
// root has them.
func detectRawSockets() RawSocketAccess {
	if os.Geteuid() == 0 {
		return RawSocketAccess{Available: true, Reason: "scanorama runs as root"}
	}
	return RawSocketAccess{Reason: "scanorama is not root"}
}
