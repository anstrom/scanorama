package nmapexec

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Ullaakut/nmap/v3"
)

const (
	// maxSkippedTargets bounds how many skipped targets are listed for a run.
	maxSkippedTargets = 100

	// maxTargetLength bounds a listed target, in characters. A DNS name has
	// at most 253.
	maxTargetLength = 255

	// maxNamedTargets bounds how many targets an error message names.
	maxNamedTargets = 10

	reasonUnresolved = "host name does not resolve"
	reasonNoIPv4     = "host name has no IPv4 address"
	reasonIPv6       = "IPv6 target requires IPv6 scanning"
	reasonBadNetmask = "invalid netmask"
)

// The stable parts of the stderr lines with which nmap rejects a target
// (NetBlock::parse_expr and NetBlockHostname::resolve in nmap's
// libnetutil/NetBlock.cc). The target stands between prefix and marker.
const (
	unresolvedPrefix = `Failed to resolve "`
	unresolvedMarker = `".`
	noIPv4Prefix     = "Warning: Hostname "
	noIPv4Marker     = " resolves, but not to any IPv4 address"
	ipv6Marker       = " looks like an IPv6 target specification"
	badNetmaskPrefix = `Unable to split netmask from target expression: "`
	badNetmaskMarker = `"`
)

var rejections = []struct{ prefix, marker, reason string }{
	{unresolvedPrefix, unresolvedMarker, reasonUnresolved},
	{noIPv4Prefix, noIPv4Marker, reasonNoIPv4},
	{"", ipv6Marker, reasonIPv6},
	{badNetmaskPrefix, badNetmaskMarker, reasonBadNetmask},
}

// SkippedTarget is a target nmap rejected, as nmap names it: without the
// netmask it was given with, except for an invalid one.
type SkippedTarget struct {
	Target string
	Reason string
}

// Skipped counts targets left out before or during an nmap run.
type Skipped struct {
	// Targets lists the rejected targets, at most maxSkippedTargets. Never nil.
	Targets []SkippedTarget
	// Total counts every rejected target, including those not listed. Targets
	// that differ only in their netmask count once.
	Total int
}

// Add counts a skipped target and keeps the list bounded.
func (s *Skipped) Add(target SkippedTarget) {
	s.Total++
	if len(s.Targets) < maxSkippedTargets {
		s.Targets = append(s.Targets, target)
	}
}

// Merge includes the other count even if its list was already truncated.
func (s *Skipped) Merge(other Skipped) {
	s.Total += other.Total
	room := maxSkippedTargets - len(s.Targets)
	s.Targets = append(s.Targets, other.Targets[:min(room, len(other.Targets))]...)
}

// SkippedTargets finds the targets nmap rejected in the warnings Run
// returned. nmap scans the remaining targets and exits with status 0. The
// names come from nmap's stderr, so they are cut to maxTargetLength and
// characters that cannot be printed are replaced.
func SkippedTargets(warnings []string) Skipped {
	skipped := Skipped{Targets: make([]SkippedTarget, 0)}
	seen := make(map[string]bool)
	for _, line := range warnings {
		target, reason, ok := rejectedTarget(line)
		// nmap explains a name without an IPv4 address first and then also
		// reports it as unresolved; the first reason is the precise one.
		if !ok || seen[target] {
			continue
		}
		seen[target] = true
		skipped.Add(SkippedTarget{Target: cleanTarget(target), Reason: reason})
	}
	return skipped
}

// rejectedTarget returns the target a stderr line rejects, and why.
func rejectedTarget(line string) (target, reason string, ok bool) {
	for _, r := range rejections {
		rest, found := strings.CutPrefix(line, r.prefix)
		if !found {
			continue
		}
		if target, _, found = strings.Cut(rest, r.marker); found && target != "" {
			return target, r.reason, true
		}
	}
	return "", "", false
}

// cleanTarget makes a target from nmap's stderr safe to store and show.
func cleanTarget(target string) string {
	printable := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return utf8.RuneError
	}, target)
	if runes := []rune(printable); len(runes) > maxTargetLength {
		return string(runes[:maxTargetLength]) + "…"
	}
	return printable
}

// ErrNoTargets means a run accepted no target.
var ErrNoTargets = errors.New("nmap scanned no targets")

// NoTargetsError is returned by Run when nmap scanned nothing and rejected
// at least one target.
type NoTargetsError struct {
	Skipped Skipped
}

func (e *NoTargetsError) Error() string {
	named := e.Skipped.Targets[:min(len(e.Skipped.Targets), maxNamedTargets)]
	parts := make([]string, 0, len(named)+1)
	for _, s := range named {
		parts = append(parts, fmt.Sprintf("%s (%s)", s.Target, s.Reason))
	}
	if more := e.Skipped.Total - len(named); more > 0 {
		parts = append(parts, fmt.Sprintf("and %d more", more))
	}
	return ErrNoTargets.Error() + ": " + strings.Join(parts, ", ")
}

// noTargetsError returns a NoTargetsError when nmap scanned nothing and
// rejected a target. A run that scanned nothing because its targets were all
// excluded rejected none, and is not a failure.
func noTargetsError(result *nmap.Run, warnings []string) error {
	if result.Stats.Hosts.Total > 0 || len(result.Hosts) > 0 {
		return nil
	}
	if skipped := SkippedTargets(warnings); skipped.Total > 0 {
		return &NoTargetsError{Skipped: skipped}
	}
	return nil
}
