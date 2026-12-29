package evidencerules

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"syscall"
)

// Diagnostic reports a local conflict, a recovery action or an override.
type Diagnostic struct {
	Source   Source
	Message  string
	Recovery string // absent when the message is only a notice
	reason   string
	// layer marks a whole layer that was rejected, not a single entry.
	layer bool
}

// LayerFailed reports whether the rules of a whole layer could not be read, at the start
// or by the last reload.
func (s *Snapshot) LayerFailed() bool {
	return slices.ContainsFunc(s.Diagnostics, func(d Diagnostic) bool { return d.layer })
}

// Validation errors can include arbitrary YAML and filesystem paths. Only
// known reasons and well-formed identifiers may cross the API boundary.
var diagnosticID = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")

// RuleConflictMessage describes a rejected entry or file without disclosing raw
// validation errors. It is empty for any other error.
func RuleConflictMessage(err error) string {
	var conflict *ruleConflict
	if !errors.As(err, &conflict) {
		return fileReason(err)
	}
	if diagnosticID.MatchString(conflict.id) {
		return conflict.id + ": " + conflict.reason
	}
	return "invalid rule ID: " + errLocalID.Error()
}

// SafeMessage returns a diagnostic for authenticated clients.
func (d Diagnostic) SafeMessage() string {
	if d.Recovery == "" {
		return d.Message
	}
	if d.reason != "" {
		return d.reason
	}
	return "Local rules could not be activated. Check the file format and permissions."
}

// FailureReason omits raw paths and validation input from logs.
func FailureReason(err error) string {
	var conflict *ruleConflict
	var errno syscall.Errno
	var syntax *json.SyntaxError
	var invalidType *json.UnmarshalTypeError
	switch {
	case errors.As(err, &conflict):
		return conflict.reason
	case fileReason(err) != "":
		return fileReason(err)
	case errors.As(err, &syntax), errors.As(err, &invalidType):
		return "invalid JSON"
	case errors.As(err, &errno):
		return errno.Error()
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.Is(err, fs.ErrNotExist):
		return "directory or file missing"
	default:
		return fmt.Sprintf("unexpected error (%T)", err)
	}
}

// fileReason returns the known reason for refusing a whole file, or "".
func fileReason(err error) string {
	return knownReason(err, errOldFile, errNewerFile, errMissingRules, errPrivateDirMode, errFileSize, errRuleCount,
		errKeys, errBrokenLink, errGeneration, errNotRegular, errSameDirectory)
}
