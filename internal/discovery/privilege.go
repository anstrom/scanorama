package discovery

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"sync"

	"github.com/Ullaakut/nmap/v3"
)

// Linux capability numbers and vfs_cap_data layout (linux/capability.h).
const (
	capNetBindService = 10
	capNetAdmin       = 12
	capNetRaw         = 13

	vfsCapRevisionMask   = 0xFF000000
	vfsCapRevision1      = 0x01000000
	vfsCapFlagsEffective = 0x000001
	vfsCapHeaderSize     = 4
	vfsCapRevision1Size  = 12
	vfsCapRevision2Size  = 20
	vfsCapUpperWordShift = 32
	vfsCapUpperWordAt    = 12

	procStatusHexBase = 16
	procStatusBits    = 64
)

// RawSocketAccess says whether nmap can open raw sockets, and why. With
// raw sockets a host-discovery sweep sends ICMP and ARP probes and learns the
// MAC address of hosts on the local segment; without them nmap falls back to
// TCP connect probes and reports no MAC addresses.
type RawSocketAccess struct {
	Available bool
	Reason    string
}

// detectedRawSockets caches the platform probe: capabilities do not change
// while scanorama runs.
var detectedRawSockets = sync.OnceValue(detectRawSockets)

// RawSocketsAvailable reports whether the local nmap can open raw sockets.
func RawSocketsAvailable() bool {
	return detectedRawSockets().Available
}

// rawSocketAccess reports whether this engine's nmap runs get raw sockets.
func (e *Engine) rawSocketAccess() RawSocketAccess {
	if e.rawSockets != nil {
		return e.rawSockets()
	}
	return detectedRawSockets()
}

// unprivilegedWarning is the log message for a discovery that cannot use raw
// sockets.
const unprivilegedWarning = "discovery is running nmap without raw-socket privileges: " +
	"it sends TCP connect probes only, no ICMP or ARP, and collects no MAC addresses or vendors; " +
	"grant nmap cap_net_raw,cap_net_admin,cap_net_bind_service+eip (see docs/DEPLOYMENT.md)"

// isRawSocketError reports whether a failed privileged nmap run failed
// because nmap could not open a raw socket or capture device. Only nmap's
// own messages for that count: a bare "permission denied" can be anything.
func isRawSocketError(err error, warnings []string) bool {
	if errors.Is(err, nmap.ErrRequiresRoot) {
		return true
	}
	for _, w := range warnings {
		lower := strings.ToLower(w)
		for _, marker := range []string{
			"couldn't open a raw socket", "socket troubles", "failed to open device",
			"requires root privileges", "pcap_open_live",
		} {
			if strings.Contains(lower, marker) {
				return true
			}
		}
	}
	return false
}

// fileCaps holds what a binary's security.capability attribute grants.
type fileCaps struct {
	permitted uint64
	effective bool
}

// parseFileCaps decodes a security.capability extended attribute
// (struct vfs_cap_data, revisions 1 to 3).
func parseFileCaps(b []byte) (fileCaps, error) {
	if len(b) < vfsCapHeaderSize {
		return fileCaps{}, fmt.Errorf("capability attribute too short: %d bytes", len(b))
	}
	magic := binary.LittleEndian.Uint32(b)
	revision := magic & vfsCapRevisionMask
	caps := fileCaps{effective: magic&vfsCapFlagsEffective != 0}
	switch {
	case revision == vfsCapRevision1 && len(b) >= vfsCapRevision1Size:
		caps.permitted = uint64(binary.LittleEndian.Uint32(b[vfsCapHeaderSize:]))
	case revision > vfsCapRevision1 && len(b) >= vfsCapRevision2Size:
		lo := uint64(binary.LittleEndian.Uint32(b[vfsCapHeaderSize:]))
		hi := uint64(binary.LittleEndian.Uint32(b[vfsCapUpperWordAt:]))
		caps.permitted = lo | hi<<vfsCapUpperWordShift
	default:
		return fileCaps{}, fmt.Errorf("unsupported capability attribute: revision %#x, %d bytes", revision, len(b))
	}
	return caps, nil
}

// procCaps holds the capability state of this process (/proc/self/status).
type procCaps struct {
	bounding   uint64
	ambient    uint64
	noNewPrivs bool
}

// parseProcStatus reads the capability fields of /proc/self/status.
func parseProcStatus(status string) (procCaps, error) {
	var caps procCaps
	seen := 0
	scanner := bufio.NewScanner(strings.NewReader(status))
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		var err error
		switch key {
		case "CapBnd":
			caps.bounding, err = strconv.ParseUint(value, procStatusHexBase, procStatusBits)
			seen++
		case "CapAmb":
			caps.ambient, err = strconv.ParseUint(value, procStatusHexBase, procStatusBits)
		case "NoNewPrivs":
			caps.noNewPrivs = value == "1"
		}
		if err != nil {
			return procCaps{}, fmt.Errorf("parse %s: %w", key, err)
		}
	}
	if seen == 0 {
		return procCaps{}, fmt.Errorf("no CapBnd line in process status")
	}
	return caps, nil
}

// hasCap reports whether capability set has capability c.
func hasCap(set uint64, c uint) bool {
	return set&(1<<c) != 0
}

// Name the capabilities the installer grants and keep the number for any
// additional capabilities an administrator has assigned.
func missingCapabilityNames(missing uint64) string {
	var names []string
	for missing != 0 {
		id := bits.TrailingZeros64(missing)
		switch id {
		case capNetBindService:
			names = append(names, "CAP_NET_BIND_SERVICE")
		case capNetAdmin:
			names = append(names, "CAP_NET_ADMIN")
		case capNetRaw:
			names = append(names, "CAP_NET_RAW")
		default:
			names = append(names, fmt.Sprintf("capability %d", id))
		}
		missing &^= 1 << id
	}
	return strings.Join(names, ", ")
}

// nmapRawSocketAccess decides whether an nmap exec'd by this unprivileged
// process gets CAP_NET_RAW: through this process's ambient set, or through
// the nmap binary's file capabilities, which the kernel only honors when the
// bounding set keeps the capability and no_new_privs is off. fileCaps is nil
// when the binary has none.
func nmapRawSocketAccess(proc procCaps, file *fileCaps, nmapPath string) RawSocketAccess {
	// With +e, Linux checks the entire file grant at exec, even if the
	// service already has CAP_NET_RAW in its ambient set.
	if file != nil && file.effective {
		if missing := file.permitted &^ proc.bounding; missing != 0 {
			return RawSocketAccess{Reason: "cannot start " + nmapPath +
				": scanorama's capability bounding set excludes " + missingCapabilityNames(missing)}
		}
	}
	if hasCap(proc.ambient, capNetRaw) {
		return RawSocketAccess{Available: true, Reason: "scanorama has ambient CAP_NET_RAW"}
	}
	switch {
	case file == nil || !hasCap(file.permitted, capNetRaw):
		return RawSocketAccess{Reason: nmapPath + " has no cap_net_raw file capability and scanorama is not root"}
	case !file.effective:
		return RawSocketAccess{Reason: nmapPath + " has cap_net_raw without the effective flag (+e)"}
	case proc.noNewPrivs:
		return RawSocketAccess{Reason: "no_new_privs is set (e.g. systemd NoNewPrivileges=yes), " +
			"so the kernel ignores " + nmapPath + "'s file capabilities"}
	}
	return RawSocketAccess{Available: true, Reason: nmapPath + " has cap_net_raw"}
}

// linuxSystem is what the Linux raw-socket check reads, injectable for tests.
type linuxSystem struct {
	euid          func() int
	processStatus func() ([]byte, error)            // /proc/self/status
	lookPath      func(file string) (string, error) // exec.LookPath
	fileCaps      func(path string) ([]byte, error) // security.capability xattr
}

// linuxRawSocketAccess decides whether an nmap exec'd by this process gets
// raw sockets on Linux.
func linuxRawSocketAccess(sys linuxSystem) RawSocketAccess {
	if sys.euid() == 0 {
		return RawSocketAccess{Available: true, Reason: "scanorama runs as root"}
	}
	status, err := sys.processStatus()
	if err != nil {
		return RawSocketAccess{Reason: "cannot read process capabilities: " + err.Error()}
	}
	proc, err := parseProcStatus(string(status))
	if err != nil {
		return RawSocketAccess{Reason: "cannot read process capabilities: " + err.Error()}
	}
	path, err := sys.lookPath("nmap")
	if err != nil {
		return RawSocketAccess{Reason: "nmap not found in PATH"}
	}
	var file *fileCaps
	if raw, err := sys.fileCaps(path); err == nil {
		if caps, err := parseFileCaps(raw); err == nil {
			file = &caps
		}
	}
	return nmapRawSocketAccess(proc, file, path)
}
