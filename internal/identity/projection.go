package identity

import (
	"net/netip"
	"slices"
	"strings"
	"time"
)

// A host's addresses are provenance. A listener, however, may expose
// different applications on two interfaces of the same host.
func subjectKey(s Subject) Subject {
	if s.Port == 0 {
		s.Address, s.Transport, s.VirtualHost = "", "", ""
		return s
	}
	s.Address = addressKey(s.Address)
	s.Transport = strings.ToLower(s.Transport)
	s.VirtualHost = strings.TrimSuffix(strings.ToLower(s.VirtualHost), ".")
	return s
}

func addressKey(address string) string {
	if ip, err := netip.ParseAddr(address); err == nil {
		return ip.Unmap().String()
	}
	return address
}

func listenerKey(s Subject) Subject {
	s.VirtualHost = ""
	return s
}

// Key returns the one form in which subjects are compared.
func (s Subject) Key() Subject { return subjectKey(s) }

type slot struct {
	subject     Subject
	component   string
	independent bool
}

// A closure applies to the entire listener, while evidence for one named
// route only reopens that route. A gap in coverage never implies closure.
type closures map[Subject]time.Time

func (closed closures) remember(s Subject, at time.Time) {
	if at.After(closed[s]) {
		closed[s] = at
	}
}

func (closed closures) covers(s Subject, at time.Time) bool {
	if s.Port == 0 {
		return false
	}
	listener := listenerKey(s)
	address := listener
	address.Port, address.Transport = 0, ""
	return !at.After(closed[s]) || !at.After(closed[listener]) || !at.After(closed[address])
}

const (
	accepted      = "accepted"
	candidate     = "candidate"
	disputed      = "disputed"
	closedState   = "closed"
	retiredState  = "retired"
	stale         = "stale"
	retracted     = "retracted"
	defaultMaxAge = 30 * 24 * time.Hour
)

// ObservationWindow is how long a report can contribute an accepted product.
func (p Policy) ObservationWindow() time.Duration {
	if p.ObservationMaxAge <= 0 {
		return defaultMaxAge
	}
	return p.ObservationMaxAge
}

func slotFor(c Claim) slot {
	return productSlot(c.Subject, c.Component, c.Product)
}

func productSlot(subject Subject, component, product string) slot {
	if component == "" {
		return slot{subject: subjectKey(subject), component: product, independent: true}
	}
	return slot{subject: subjectKey(subject), component: component}
}

func (closed closures) record(o Observation) {
	switch o.State {
	case closedState:
		closed.remember(subjectKey(o.Subject), o.ObservedAt)
	case retiredState:
		s := o.Subject
		s.Address = addressKey(s.Address)
		s.Port, s.Transport, s.VirtualHost = 0, "", ""
		closed.remember(s, o.ObservedAt)
	}
}

// Project derives current claims without modifying automatic evidence. History
// is in publication order. Replacing an observation's run cannot refresh its
// timestamp, and an empty replacement prevents older versions resurfacing.
func Project(history []Record, decisions []Decision, now time.Time, policy Policy) []Current {
	policy.ObservationMaxAge = policy.ObservationWindow()
	active := activeDecisions(observationsByID(history), decisions)
	history = newestOSReports(history, active, now)
	published := observationsByID(history)
	confirmed := make(map[slot][]Decision)
	for k := range active {
		d := active[k]
		if k.field == fieldIdentity && d.Verdict == confirm {
			confirmed[k.slot] = append(confirmed[k.slot], d)
		}
	}

	closed := make(closures)
	slots := make(map[slot][]Current)
	for i := range history {
		r := &history[i]
		o := &r.Observation
		if o.ObservedAt.After(now) {
			continue
		}
		if o.Source == sourceHostOS && o.State != "" {
			continue
		}
		closed.record(*o)
		live := published[o.ID]
		for j := range r.Claims {
			c := r.Claims[j]
			key := slotFor(c)
			if live != r && hasSlot(live, key) {
				continue
			}
			c.Subject = key.subject
			result := Current{Claim: c, State: c.Automatic}
			active.apply(&result)
			if live != r {
				result.State = retracted
			}
			slots[key] = append(slots[key], result)
		}
	}

	results := make([]Current, 0, len(slots))
	for k, group := range slots {
		slices.SortFunc(group, compareCurrent)
		latest := latestClaims(group, closed, published, now, policy)
		results = append(results, resolve(latest, confirmed[k])...)
	}
	slices.SortFunc(results, compareCurrent)
	return results
}

func hasSlot(r *Record, k slot) bool {
	for i := range r.Claims {
		if slotFor(r.Claims[i]) == k {
			return true
		}
	}
	return false
}

func compareCurrent(a, b Current) int {
	if order := b.ObservedAt.Compare(a.ObservedAt); order != 0 {
		return order
	}
	return strings.Compare(a.ID, b.ID)
}

// Compare each independent reporter's last observation, including ties.
// Expired or closed reports cannot veto fresh evidence.
func latestClaims(group []Current, closed closures, published map[string]*Record,
	now time.Time, policy Policy,
) []Current {
	// A later timestamp in the previous period must not mask a current
	// report of the same product. Keep closed claims when nothing replaced them.
	current := func(c Current) bool {
		r := published[c.ObservationID]
		return r != nil && r.PortCurrent != nil && *r.PortCurrent
	}
	if slices.ContainsFunc(group, current) {
		group = slices.DeleteFunc(group, func(c Current) bool { return !current(c) })
	}
	newest := group[0].ObservedAt
	seen := make(map[string]time.Time)
	latest := group[:0]
	for i := range group {
		c := &group[i]
		if policy.ReportingInterval > 0 && newest.Sub(c.ObservedAt) > policy.ReportingInterval {
			break
		}
		if seen[c.Source].After(c.ObservedAt) {
			continue
		}
		seen[c.Source] = c.ObservedAt
		switch {
		case closed.ends(c, published[c.ObservationID]):
			c.State = closedState
		case now.Sub(c.ObservedAt) >= policy.ObservationMaxAge:
			c.State = stale
		}
		if c.ObservedAt.Before(newest) && (c.State == closedState || c.State == stale || c.State == retracted) {
			continue
		}
		latest = append(latest, *c)
	}
	return latest
}

func (closed closures) ends(c *Current, r *Record) bool {
	if r != nil && r.PortCurrent != nil {
		return !*r.PortCurrent
	}
	return closed.covers(c.Subject, c.ObservedAt)
}

func resolve(latest []Current, confirmed []Decision) []Current {
	products := make(map[string]int)
	contenders := make(map[string]bool)
	resolved := make([]Current, 0, len(latest))
	for i := range latest {
		c := &latest[i]
		if c.State == accepted || c.State == candidate {
			contenders[c.Product] = true
		}
		if n, exists := products[c.Product]; exists {
			checkRelease(&resolved[n], c)
			continue
		}
		products[c.Product] = len(resolved)
		resolved = append(resolved, *c)
	}
	for i := range confirmed {
		contenders[confirmed[i].Product] = true
	}
	if len(contenders) > 1 {
		for i := range resolved {
			if resolved[i].State == accepted || resolved[i].State == candidate {
				resolved[i].State = disputed
				resolved[i].Reason = "identity-conflict"
			}
		}
	}
	return resolved
}

// The newest claim is the only source of release information. Older claims
// may invalidate its fields but can never supply a missing value.
func checkRelease(c, other *Current) {
	if other.State != accepted || c.State != accepted {
		return
	}
	if other.Version != "" && c.Version != "" && c.Version != other.Version {
		c.Version, c.Reason = "", "version-conflict"
	}
	if other.Edition != "" && other.Edition != c.Edition {
		c.Edition, c.Reason = "", "edition-conflict"
	}
	if other.Build != "" && other.Build != c.Build {
		c.Build, c.Reason = "", "build-conflict"
	}
	if other.PackageSource != "" && other.PackageSource != c.PackageSource {
		c.PackageSource, c.Reason = "", "package-source-conflict"
	}
}
