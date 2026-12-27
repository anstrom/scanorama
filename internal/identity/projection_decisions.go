package identity

import (
	"errors"
	"strings"
)

const (
	fieldIdentity = "identity"
	fieldVersion  = "version"
	fieldEdition  = "edition"
	fieldBuild    = "build"
	confirm       = "confirmed"
	reject        = "rejected"
	revoke        = "revoked"
	unknown       = "unknown"
)

// Identity decisions follow their subject. Other decisions apply only to
// the observation whose release details the operator reviewed.
type decisionKey struct {
	slot
	product, field, basis string
}

func keyFor(c Claim, field string) decisionKey {
	key := decisionKey{slot: slotFor(c), product: c.Product, field: field}
	if field != fieldIdentity {
		key.basis = c.ObservationID
	}
	return key
}

func observationsByID(history []Record) map[string]*Record {
	records := make(map[string]*Record, len(history))
	for i := range history {
		r := &history[i]
		records[r.Observation.ID] = r
	}
	return records
}

func (d Decision) key(records map[string]*Record) (decisionKey, bool) {
	r := records[d.BasisObservation]
	if r == nil {
		return decisionKey{}, false
	}
	key := decisionKey{
		slot:    productSlot(r.Observation.Subject, d.Component, d.Product),
		product: d.Product, field: d.Field,
	}
	if d.Field != fieldIdentity {
		key.basis = d.BasisObservation
	}
	return key, true
}

func (d Decision) validateFields() error {
	if strings.TrimSpace(d.ID) == "" || strings.TrimSpace(d.Actor) == "" || d.DecidedAt.IsZero() {
		return errors.New("decision requires ID, actor and timestamp")
	}
	switch d.Field {
	case fieldIdentity:
		if d.Value != "" {
			return errors.New("identity decision uses product, not value")
		}
	case fieldVersion, fieldEdition, fieldBuild:
		if strings.TrimSpace(d.Value) == "" {
			return errors.New("release decision requires a value")
		}
	default:
		return errors.New("invalid decision field")
	}
	switch d.Verdict {
	case confirm, reject, unknown:
	case revoke:
		if d.Supersedes == "" {
			return errors.New("revocation requires a prior decision")
		}
	default:
		return errors.New("invalid decision verdict")
	}
	return nil
}

// ValidateDecision checks an append to an ordered decision log. Explicit
// supersession prevents stale operator edits from silently winning.
func ValidateDecision(history []Record, decisions []Decision, d Decision) error {
	if err := d.validateFields(); err != nil {
		return err
	}
	records := observationsByID(history)
	key, ok := d.key(records)
	if !ok {
		return errors.New("unknown basis observation")
	}
	var previous Decision
	for i := range decisions {
		old := &decisions[i]
		if old.ID == d.ID {
			return errors.New("duplicate decision ID")
		}
		if k, exists := old.key(records); exists && k == key {
			previous = *old
		}
	}
	if previous.ID != d.Supersedes || previous.DecidedAt.After(d.DecidedAt) {
		return errors.New("decision must supersede the latest decision for the same field")
	}
	if d.Verdict == revoke {
		if previous.Verdict == revoke || d.Value != previous.Value {
			return errors.New("revocation must match the active decision")
		}
		return nil
	}
	for i := range records[d.BasisObservation].Claims {
		c := &records[d.BasisObservation].Claims[i]
		if c.Product == d.Product && c.Component == d.Component {
			return nil
		}
	}
	return errors.New("basis observation has no such product and component")
}

type decisionSet map[decisionKey]Decision

func activeDecisions(records map[string]*Record, decisions []Decision) decisionSet {
	active := make(decisionSet)
	for i := range decisions {
		d := &decisions[i]
		key, ok := d.key(records)
		if !ok {
			continue
		}
		// Retain the latest ID, including revocations, so a later report
		// can link its next edit to the correct predecessor.
		active[key] = *d
	}
	return active
}

func (active decisionSet) apply(c *Current) {
	if d, ok := active[keyFor(c.Claim, fieldIdentity)]; ok {
		c.DecisionIDs = append(c.DecisionIDs, d.ID)
		switch d.Verdict {
		case confirm:
			c.State = accepted
		case reject:
			c.State = reject
		case unknown:
			c.State = candidate
		}
	}
	// Confirming an identity cannot upgrade an untrusted version.
	if c.Automatic != accepted {
		c.Version, c.Edition, c.Build = "", "", ""
	}
	active.release(c, fieldVersion, &c.Version)
	active.release(c, fieldEdition, &c.Edition)
	active.release(c, fieldBuild, &c.Build)
}

func (active decisionSet) release(c *Current, field string, value *string) {
	d, ok := active[keyFor(c.Claim, field)]
	if !ok {
		return
	}
	c.DecisionIDs = append(c.DecisionIDs, d.ID)
	if d.Verdict == revoke {
		return
	}
	if d.Verdict == confirm {
		*value = d.Value
	} else if d.Verdict == unknown || *value == d.Value {
		*value = ""
		c.Reason = field + "-unverified"
	}
}
