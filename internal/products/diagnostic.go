package products

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"syscall"
)

// Validation errors can include arbitrary YAML and filesystem paths. Only
// known reasons and well-formed identifiers may cross the API boundary.
var diagnosticID = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")
var errUnsupportedSchema = errors.New("unsupported")

type ruleConflict struct {
	id, reason string
	cause      error
}

func (e *ruleConflict) Error() string { return fmt.Sprintf("local rule %q: %v", e.id, e.cause) }
func (e *ruleConflict) Unwrap() error { return e.cause }

// RuleConflictMessage describes a rejected rule without disclosing raw validation errors.
func RuleConflictMessage(err error) string {
	var conflict *ruleConflict
	if !errors.As(err, &conflict) {
		return ""
	}
	if diagnosticID.MatchString(conflict.id) {
		return conflict.id + ": " + conflict.reason
	}
	return "invalid rule ID, use a lowercase hyphenated identifier"
}

// SafeMessage returns a diagnostic for authenticated catalog clients.
func (d Diagnostic) SafeMessage() string {
	if d.Recovery == "" {
		return d.Message
	}
	if d.reason != "" {
		return d.reason
	}
	return "Catalog layer could not be activated. Check the catalog file format and permissions."
}

// CatalogFailureReason omits raw paths, database errors and validation input from logs.
func CatalogFailureReason(err error) string {
	var conflict *ruleConflict
	var errno syscall.Errno
	var syntax *json.SyntaxError
	var invalidType *json.UnmarshalTypeError
	switch {
	case errors.As(err, &conflict):
		return conflict.reason
	case errors.As(err, &syntax), errors.As(err, &invalidType):
		return "invalid catalog JSON"
	case errors.Is(err, errMissingRules):
		return errMissingRules.Error()
	case errors.Is(err, errPrivateDirMode):
		return errPrivateDirMode.Error()
	case errors.As(err, &errno):
		return errno.Error()
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.Is(err, fs.ErrNotExist):
		return "catalog directory or file missing"
	default:
		return fmt.Sprintf("unexpected error (%T)", err)
	}
}

func definitionConflict(rule *LocalRule, err error) error {
	reason := "invalid definition, check the YAML schema and rule ID"
	switch {
	case errors.Is(err, errUnsupportedSchema):
		reason = "unsupported schema_version"
	case errors.Is(err, errUnmatchableSignal):
		reason = errUnmatchableSignal.Error()
	}
	return &ruleConflict{rule.ID, reason, err}
}

func overrideConflict(rule *LocalRule, err error) error {
	reason := "ID collides with an existing definition"
	if rule.Override != nil {
		reason = "override target unavailable or changed, check its ID and version"
	}
	return &ruleConflict{rule.ID, reason, err}
}
