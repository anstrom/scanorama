package identity

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// The types here and in host_identity.go and resolver.go implement the agreed
// rules in docs/PRODUCT_INVENTORY.md. Claim, Decision, Current and Project are
// the ones they replace, which #2166 deletes.

const (
	maxLabelLength = 120
	maxPort        = 1<<16 - 1
)

// ScopeType tells whether a scope is the host itself or one endpoint of it.
type ScopeType string

const (
	ScopeHost     ScopeType = "host"
	ScopeEndpoint ScopeType = "endpoint"
)

// Scope is what a decision or an answer is about.
type Scope struct {
	Type ScopeType `json:"type" validate:"required" enums:"host,endpoint"`
	Endpoint
}

// Endpoint is a place on the network. Without a port it is just an address.
type Endpoint struct {
	Address     string `json:"address,omitempty"`
	Transport   string `json:"transport,omitempty"`
	Port        int    `json:"port,omitempty"`
	VirtualHost string `json:"virtual_host,omitempty"`
}

// HostScope is the scope of hardware and the OS.
func HostScope() Scope { return Scope{Type: ScopeHost} }

// EndpointScope is the scope of software, in the one form used to compare it.
func EndpointScope(e Endpoint) Scope { return Scope{ScopeEndpoint, e.canonical()} }

// canonical is the one form of equivalent endpoints.
func (e Endpoint) canonical() Endpoint {
	e.Address = canonicalAddress(e.Address)
	e.Transport = strings.ToLower(e.Transport)
	e.VirtualHost, _ = CanonicalVirtualHost(e.VirtualHost)
	return e
}

func canonicalAddress(address string) string {
	if ip, err := netip.ParseAddr(address); err == nil {
		return ip.Unmap().String()
	}
	return address
}

// listener is the port of an endpoint, which all its virtual hosts share.
func (e Endpoint) listener() Endpoint {
	e.VirtualHost = ""
	return e
}

func (e Endpoint) valid() bool {
	_, err := netip.ParseAddr(e.Address)
	if _, ok := CanonicalVirtualHost(e.VirtualHost); !ok && e.VirtualHost != "" {
		return false
	}
	return err == nil && (e.Transport == "tcp" || e.Transport == "udp") && e.Port > 0 && e.Port <= maxPort
}

// Target is a catalog product or, outside the catalog, a label. A label is
// never matched to the catalog. Decisions have one of the two or neither.
type Target struct {
	ProductID string
	Label     string
}

// key is equal for equal targets. A product is its ID, whatever its label. Labels
// are compared without case and outer spaces. Nothing else compares them.
func (t Target) key() Target {
	if t.ProductID != "" {
		return Target{ProductID: t.ProductID}
	}
	return Target{Label: strings.ToLower(strings.TrimSpace(t.Label))}
}

// Release holds the details of a product besides its name. Only an OS has a
// family. An empty detail is not known, or not stated by the operator.
type Release struct {
	Family, Version, Edition, Build string
}

var detailNames = [...]string{"family", fieldVersion, fieldEdition, fieldBuild}

// details lists the values in the order of detailNames.
type details [len(detailNames)]string

func (r Release) details() details { return details{r.Family, r.Version, r.Edition, r.Build} }

func (d details) release() Release { return Release{d[0], d[1], d[2], d[3]} }

// contradicts reports whether both have the same detail with different values.
func (d details) contradicts(other details) bool {
	for i := range d {
		if d[i] != "" && other[i] != "" && d[i] != other[i] {
			return true
		}
	}
	return false
}

// DecisionAction is what the operator did.
type DecisionAction string

const (
	ActionSelect  DecisionAction = "select"
	ActionReject  DecisionAction = "reject"
	ActionUnknown DecisionAction = "unknown" // the operator doesn't know
	ActionNone    DecisionAction = "none"    // nothing fits
	ActionRevoke  DecisionAction = "revoke"  // undo the decisions in Supersedes
)

// DecisionState tells whether a decision still applies. A revocation has none.
type DecisionState string

const (
	DecisionLive DecisionState = "live"
	// DecisionInactive is a live decision about an endpoint that the host does not
	// have or whose port is closed. It applies again once the port opens.
	DecisionInactive   DecisionState = "inactive"
	DecisionSuperseded DecisionState = "superseded"
	DecisionRevoked    DecisionState = "revoked"
)

// OperatorDecision is one entry in the history of a host. It never changes once
// it is stored. A revocation has no Kind, Scope, Target or Release.
type OperatorDecision struct {
	ID      string
	Action  DecisionAction
	Kind    productcatalog.Kind
	Scope   Scope
	Target  Target
	Release Release // what the operator stated
	// Confirmed marks an OS pin that confirms the detected OS instead of setting one.
	Confirmed bool
	Reason    string
	DecidedAt time.Time
	// Supersedes has the decisions that this one replaced or undid, oldest first.
	Supersedes []string
}

// IsOSPin reports whether the decision sets or confirms the OS.
func (d *OperatorDecision) IsOSPin() bool {
	return d.Action == ActionSelect && d.Kind == productcatalog.OS
}

func invalidDecision(format string, args ...any) error {
	return apierrors.NewScanError(apierrors.CodeValidation, fmt.Sprintf(format, args...))
}

// CheckedDecision is a decision that can be stored: complete, in the form in which
// decisions are compared, and about a product that exists.
type CheckedDecision struct {
	decision OperatorDecision
	osName   string
}

// Decision returns the checked decision.
func (c CheckedDecision) Decision() OperatorDecision { return c.decision }

// OSName is the manual name for the host columns, before mapping an alias to an ID.
func (c CheckedDecision) OSName() string { return c.osName }

// CheckDecision checks what an operator decided, except for an OS pin. What
// depends on the host is checked when the decision is stored. Its errors have
// CodeValidation.
func CheckDecision(d OperatorDecision, products ProductLookup) (CheckedDecision, error) {
	if d.IsOSPin() {
		return CheckedDecision{}, invalidDecision("an OS is pinned, not selected")
	}
	d, err := d.normalized(products)
	if err != nil {
		return CheckedDecision{}, err
	}
	return CheckedDecision{decision: d}, nil
}

// CheckedOSPin is an OS pin that can be stored. Only CheckOSPin makes one.
type CheckedOSPin struct{ pin OperatorDecision }

// Pin returns the checked pin.
func (c CheckedOSPin) Pin() OperatorDecision { return c.pin }

// CheckOSPin checks a selected or confirmed OS. Its errors have CodeValidation.
func CheckOSPin(pin OperatorDecision, products ProductLookup) (CheckedOSPin, error) {
	if !pin.IsOSPin() {
		return CheckedOSPin{}, invalidDecision("%s of %s is no OS pin", pin.Action, pin.Kind)
	}
	pin, err := pin.normalized(products)
	if err != nil {
		return CheckedOSPin{}, err
	}
	return CheckedOSPin{pin}, nil
}

// normalized checks a decision and brings it into the one form.
func (d OperatorDecision) normalized(products ProductLookup) (OperatorDecision, error) {
	d.Scope.Endpoint = d.Scope.canonical()
	d.Supersedes = slices.Clone(d.Supersedes)
	if err := d.validateTexts(); err != nil {
		return d, err
	}
	if d.Action == ActionRevoke {
		if len(d.Supersedes) == 0 || d.Kind != "" || d.Scope != (Scope{}) || d.Target != (Target{}) ||
			d.Release != (Release{}) || d.Confirmed {
			return d, invalidDecision("revoke takes only the decisions that it undoes")
		}
		return d, nil
	}
	if d.IsOSPin() {
		d.Release.Family, _ = osfamily.Known(d.Release.Family)
		d.Release.Version = strings.TrimSpace(d.Release.Version)
		d.Target.Label = strings.TrimSpace(d.Target.Label)
	}
	if err := d.validateTarget(); err != nil {
		return d, err
	}
	if err := d.validateScope(); err != nil {
		return d, err
	}
	if err := d.validateRelease(); err != nil {
		return d, err
	}
	err := d.validateProduct(products)
	return d, err
}

// validateTexts refuses what PostgreSQL can't store, and repeated IDs.
func (d *OperatorDecision) validateTexts() error {
	release := d.Release.details()
	texts := slices.Concat(release[:], d.Supersedes,
		[]string{d.Reason, d.Scope.VirtualHost, d.Target.ProductID, d.Target.Label})
	if slices.ContainsFunc(texts, func(s string) bool {
		return !utf8.ValidString(s) || strings.ContainsRune(s, 0)
	}) {
		return invalidDecision("text has to be UTF-8 without zero bytes")
	}
	if ids := slices.Sorted(slices.Values(d.Supersedes)); len(slices.Compact(ids)) != len(d.Supersedes) {
		return invalidDecision("supersedes names a decision twice")
	}
	return nil
}

func (d *OperatorDecision) validateProduct(products ProductLookup) error {
	if d.Target.ProductID == "" {
		return nil
	}
	if p, ok := products(d.Target.ProductID); !ok || p.Kind != d.Kind {
		return invalidDecision("no %s product %q", d.Kind, d.Target.ProductID)
	}
	return nil
}

func (d *OperatorDecision) validateTarget() error {
	switch d.Action {
	case ActionSelect, ActionReject:
		none := d.Target == Target{}
		both := d.Target.ProductID != "" && d.Target.Label != ""
		if both || none && !d.IsOSPin() { // which can name just a family
			return invalidDecision("one of product_id and label is required")
		}
	case ActionUnknown, ActionNone:
		if d.Kind != productcatalog.Hardware || d.Target != (Target{}) {
			return invalidDecision("%s is an answer about hardware and has no target", d.Action)
		}
	default:
		return invalidDecision("unknown action %q", d.Action)
	}
	if d.Target.Label != "" && !validLabel(d.Target.Label) {
		return invalidDecision("a label has 1 to %d characters and no control characters", maxLabelLength)
	}
	return nil
}

func validLabel(label string) bool {
	return strings.TrimSpace(label) != "" && utf8.RuneCountInString(label) <= maxLabelLength &&
		!strings.ContainsFunc(label, unicode.IsControl)
}

func (d *OperatorDecision) validateRelease() error {
	if d.IsOSPin() {
		if _, known := osfamily.Known(d.Release.Family); !known {
			return invalidDecision("unknown OS family %q", d.Release.Family)
		}
		if d.Release.Edition != "" || d.Release.Build != "" {
			return invalidDecision("an OS has no edition or build")
		}
		return nil
	}
	if d.Confirmed {
		return invalidDecision("only a detected OS can be confirmed")
	}
	choice := d.Kind == productcatalog.Software && d.Action == ActionSelect
	if d.Release.Family != "" || !choice && d.Release != (Release{}) {
		return invalidDecision("only a software choice has a version, an edition or a build")
	}
	return nil
}

func (d *OperatorDecision) validateScope() error {
	switch d.Kind {
	case productcatalog.Hardware, productcatalog.OS:
		if d.Scope != HostScope() {
			return invalidDecision("%s belongs to the host", d.Kind)
		}
	case productcatalog.Software:
		if d.Scope.Type != ScopeEndpoint || !d.Scope.valid() {
			return invalidDecision("software belongs to an endpoint with an address, tcp or udp, and a port")
		}
	default:
		return invalidDecision("unknown kind %q", d.Kind)
	}
	return nil
}

// CheckAddress makes sure that an endpoint is at the address that the host has now,
// "" for none. Its error has CodeValidation.
func (d *OperatorDecision) CheckAddress(host string) error {
	if d.Scope.Type == ScopeEndpoint && d.Scope.Address != canonicalAddress(host) {
		return invalidDecision("the host does not have the address %s", d.Scope.Address)
	}
	return nil
}

// Current returns the live decisions that d affects, oldest first, and whether
// Supersedes names them: all of them, or for a revocation at least one and no
// other decision. live has the live decisions of the host and ended those that d
// names and that no longer are.
func (d *OperatorDecision) Current(live, ended []OperatorDecision) (ids []string, ok bool) {
	affecting := []OperatorDecision{*d}
	if d.Action == ActionRevoke {
		affecting = slices.DeleteFunc(slices.Concat(live, ended), func(o OperatorDecision) bool {
			return !slices.Contains(d.Supersedes, o.ID)
		})
	}
	ids = make([]string, 0)
	for i := range live {
		if slices.ContainsFunc(affecting, func(a OperatorDecision) bool { return a.replaces(&live[i]) }) {
			ids = append(ids, live[i].ID)
		}
	}
	if d.Action == ActionRevoke {
		return ids, len(d.Supersedes) > 0 &&
			!slices.ContainsFunc(d.Supersedes, func(id string) bool { return !slices.Contains(ids, id) })
	}
	return ids, slices.Equal(slices.Sorted(slices.Values(ids)), slices.Sorted(slices.Values(d.Supersedes)))
}

// replaces reports whether d takes the place of a live decision. A host has one
// answer for its hardware and one for its OS. Otherwise only decisions about the
// same target replace each other.
func (d *OperatorDecision) replaces(old *OperatorDecision) bool {
	if d.Kind != old.Kind || d.Scope != old.Scope {
		return false
	}
	oneAnswer := d.Kind != productcatalog.Software && d.Action != ActionReject && old.Action != ActionReject
	return oneAnswer || d.Target.key() == old.Target.key()
}

// contradicts reports whether two live answers cannot both be right.
func (d *OperatorDecision) contradicts(other *OperatorDecision) bool {
	return d.Action != other.Action || d.Target.key() != other.Target.key() ||
		d.Release.details().contradicts(other.Release.details())
}
