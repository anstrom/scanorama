package nmapexec

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RecommendedMinVersion is the oldest nmap Scanorama recommends. 7.95 is the
// first release after the snapshot Debian and Ubuntu LTS ship as 7.94SVN; it
// brought large updates to the service and OS fingerprint databases that
// identification depends on.
const RecommendedMinVersion = "7.95"

const (
	// versionTimeout bounds one `nmap --version` run.
	versionTimeout = 5 * time.Second
	// versionCacheTTL is how long Detect reuses a result, so a status page
	// polled every few seconds does not start nmap each time, while an nmap
	// upgraded under a running server still shows within minutes.
	versionCacheTTL = 5 * time.Minute
)

// ErrNmapNotFound is returned by Detect when no nmap is in PATH.
var ErrNmapNotFound = errors.New("nmap not found in PATH")

// versionLine matches the first line of `nmap --version`:
// "Nmap version 7.94SVN ( https://nmap.org )".
var versionLine = regexp.MustCompile(`^Nmap version (\S+)`)

// Info describes an nmap binary, as its --version output reports it.
type Info struct {
	// Path is the binary that was run.
	Path string
	// Version is nmap's version string, such as "7.94SVN" or "7.993".
	Version string
	// Platform is the build's target triple ("x86_64-pc-linux-gnu").
	Platform string
	// CompiledWith lists the libraries nmap was built with, as nmap prints
	// them ("nmap-liblua-5.4.6 openssl-3.0.13 ...").
	CompiledWith string
}

// ParseVersionOutput reads the output of `nmap --version`. It fails when the
// output has no "Nmap version" line.
func ParseVersionOutput(out []byte) (Info, error) {
	var info Info
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if m := versionLine.FindStringSubmatch(line); m != nil {
			info.Version = m[1]
			continue
		}
		if rest, ok := strings.CutPrefix(line, "Platform:"); ok {
			info.Platform = strings.TrimSpace(rest)
			continue
		}
		if rest, ok := strings.CutPrefix(line, "Compiled with:"); ok {
			info.CompiledWith = strings.TrimSpace(rest)
		}
	}
	if info.Version == "" {
		return Info{}, errors.New("nmap --version printed no version line")
	}
	return info, nil
}

// Version is a parsed nmap version: the major number, the digits after the
// dot, and any suffix ("SVN", "BETA1").
type Version struct {
	Major    int
	Fraction string
	Suffix   string
}

// versionPattern splits "7.94SVN" into "7", "94" and "SVN".
var versionPattern = regexp.MustCompile(`^(\d+)\.(\d+)(\S*)$`)

// ParseVersion parses an nmap version string. It reports false for a string
// that is not "<major>.<digits>" with an optional suffix, such as a custom
// build's.
func ParseVersion(s string) (Version, bool) {
	m := versionPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Version{}, false
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return Version{}, false
	}
	return Version{Major: major, Fraction: m[2], Suffix: m[3]}, true
}

// Less reports whether v is an older release than o. The digits after the
// dot are a decimal fraction, which is how nmap numbers releases: 7.99 is
// followed by 7.991, and 7.95 is older than 7.991. The suffix is ignored, so
// a 7.94SVN snapshot counts as 7.94.
func (v Version) Less(o Version) bool {
	if v.Major != o.Major {
		return v.Major < o.Major
	}
	a, b := v.Fraction, o.Fraction
	if pad := len(b) - len(a); pad > 0 {
		a += strings.Repeat("0", pad)
	} else if pad < 0 {
		b += strings.Repeat("0", -pad)
	}
	// Equal-length digit strings compare like the numbers they spell.
	return a < b
}

// Outdated reports whether version is older than minimum. A version or
// minimum that does not parse is never outdated: a custom build is unknown,
// not old.
func Outdated(version, minimum string) bool {
	v, ok := ParseVersion(version)
	if !ok {
		return false
	}
	m, ok := ParseVersion(minimum)
	if !ok {
		return false
	}
	return v.Less(m)
}

// detectCache holds Detect's last result.
var detectCache struct {
	mu   sync.Mutex
	at   time.Time
	info Info
	err  error
}

// Detect runs the nmap in PATH with --version and returns what it reports.
// Results are cached for a few minutes. It returns ErrNmapNotFound when there
// is no nmap, and ErrDisabledInTests in a test binary that has not set
// RealNmapEnv.
func Detect(ctx context.Context) (Info, error) {
	if execDisabled() {
		return Info{}, ErrDisabledInTests
	}
	detectCache.mu.Lock()
	defer detectCache.mu.Unlock()
	if !detectCache.at.IsZero() && time.Since(detectCache.at) < versionCacheTTL {
		return detectCache.info, detectCache.err
	}
	info, err := Info{}, ErrNmapNotFound
	if path, lookErr := exec.LookPath(binaryName); lookErr == nil {
		info, err = detectBinary(ctx, path)
	}
	// A run the caller canceled says nothing about nmap: do not keep it.
	if ctx.Err() == nil {
		detectCache.info, detectCache.err, detectCache.at = info, err, time.Now()
	}
	return info, err
}

// detectBinary runs binary --version and parses its output.
func detectBinary(ctx context.Context, binary string) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	// #nosec G204 -- binary is the nmap found in PATH, or a test's fake nmap.
	out, err := exec.CommandContext(ctx, binary, "--version").Output()
	if err != nil {
		return Info{Path: binary}, fmt.Errorf("run %s --version: %w", binary, err)
	}
	info, err := ParseVersionOutput(out)
	info.Path = binary
	return info, err
}
