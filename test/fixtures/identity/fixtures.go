// Package identityfixture loads the examples of the operator decision contract
// for host hardware, OS and software (#2099). docs/PRODUCT_INVENTORY.md explains
// the rules. The JSON files need nothing from Go: other clients can read them.
//
//   - catalog.json lists the products the examples use and their support state.
//   - rules.json names each rule and the examples that must cover it.
//   - decisions.json gives a log of events and the identity a host response has
//     at a fixed time.
//   - requests.json gives requests with their status and response body.
//
// Load rejects a file that is malformed or leaves a field out. The tests of this
// package also check that the examples are complete and follow the rules.
package identityfixture

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"reflect"
	"strings"
	"time"
)

//go:embed *.json
var files embed.FS

const formatVersion = 1

// Set holds every example.
type Set struct {
	Products map[string]Product
	Rules    []Rule
	Cases    []Case
	Requests []Request
}

// Product is a catalog entry as far as the examples need it. Support is what
// an accepted choice with fresh evidence reports, nil without a schedule.
type Product struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	Parent  *string `json:"parent"`
	Support *string `json:"support"`
	Origin  string  `json:"origin"`
}

// Rule names the cases and requests that must exist to cover a rule. Every
// example belongs to one rule.
type Rule struct {
	Name      string   `json:"name"`
	Decisions []string `json:"decisions"`
	Requests  []string `json:"requests"`
}

// Case is one example. Rule says in words what it shows.
type Case struct {
	Name   string  `json:"name"`
	Rule   string  `json:"rule"`
	Issues []int   `json:"issues"`
	Hosts  []Host  `json:"hosts"`
	Events []Event `json:"events"`
	Checks []Check `json:"checks"`
}

// Host is a host before the first event. Period names the time in which it has
// its address, for reports that refer to it.
type Host struct {
	ID             string    `json:"id"`
	Address        string    `json:"address"`
	Period         string    `json:"period,omitempty"`
	Form           string    `json:"form"`
	VirtualAddress bool      `json:"virtual_address"`
	Role           *HostRole `json:"role,omitempty"`
}

// Role is a device type and where it came from.
type Role struct {
	Type   string `json:"type"`
	Source string `json:"source"`
}

// HostRole is the role of a host before the first event. From is the source of
// the only evidence that supports an inferred role.
type HostRole struct {
	Role
	From string `json:"from,omitempty"`
}

// Event is one change, in the order it reaches the server. ObservedAt is when
// an observation was made, which can be earlier than At. An assign event gives
// the host an address, which can be floating, and ends the one it had. That
// starts a new ownership period. A report names its period if ObservedAt can't
// tell it, because an address changed hands at that very time. An observation
// needs an ID only if the host has another one of the same time.
type Event struct {
	At          time.Time  `json:"at"`
	Type        string     `json:"type"`
	Host        string     `json:"host"`
	SourceHost  string     `json:"source_host,omitempty"`
	ID          string     `json:"id,omitempty"`
	Decision    *Decision  `json:"decision,omitempty"`
	OS          *OS        `json:"os,omitempty"`
	Service     *Service   `json:"service,omitempty"`
	ObservedAt  *time.Time `json:"observed_at,omitempty"`
	Address     string     `json:"address,omitempty"`
	Transport   string     `json:"transport,omitempty"`
	Port        int        `json:"port,omitempty"`
	VirtualHost string     `json:"virtual_host,omitempty"`
	Period      string     `json:"period,omitempty"`
	Floating    bool       `json:"virtual_address,omitempty"`
	Source      string     `json:"source,omitempty"`
	Strength    string     `json:"strength,omitempty"`
	Kind        string     `json:"kind,omitempty"`
	ProductID   string     `json:"product_id,omitempty"`
	Label       string     `json:"label,omitempty"`
	Family      string     `json:"family,omitempty"`
	Version     string     `json:"version,omitempty"`
	Edition     string     `json:"edition,omitempty"`
	Build       string     `json:"build,omitempty"`
}

// OS is the body of PUT /hosts/{id}/os. Confirm pins the detected OS, which the
// body repeats. Automatic resets the OS.
type OS struct {
	Family    string `json:"family,omitempty"`
	Name      string `json:"name,omitempty"`
	Version   string `json:"version,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Confirm   bool   `json:"confirm,omitempty"`
	Automatic bool   `json:"automatic,omitempty"`
}

// Service is an advertised service. It says nothing about the host's hardware.
type Service struct {
	Type  string `json:"type"`
	Port  int    `json:"port"`
	Model string `json:"model"`
}

// Decision is the body of POST /hosts/{id}/identity/decisions.
type Decision struct {
	Action     string   `json:"action"`
	Kind       string   `json:"kind,omitempty"`
	Scope      *Scope   `json:"scope,omitempty"`
	ProductID  *string  `json:"product_id,omitempty"`
	Label      *string  `json:"label,omitempty"`
	Version    string   `json:"version,omitempty"`
	Edition    string   `json:"edition,omitempty"`
	Build      string   `json:"build,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Supersedes []string `json:"supersedes"`
}

// Scope is the host itself, or one endpoint of it.
type Scope struct {
	Type        string `json:"type"`
	Address     string `json:"address,omitempty"`
	Transport   string `json:"transport,omitempty"`
	Port        int    `json:"port,omitempty"`
	VirtualHost string `json:"virtual_host,omitempty"`
}

// Check is what the server reports about a host at a time. Decisions is a short
// form of the history, newest first.
type Check struct {
	At           time.Time       `json:"at"`
	Host         string          `json:"host"`
	Identity     Identity        `json:"identity"`
	Decisions    []DecisionState `json:"decisions"`
	Role         *Role           `json:"role,omitempty"`
	MDNSServices []Service       `json:"mdns_services,omitempty"`
}

// DecisionState is the part of a HistoryEntry that the checks compare.
type DecisionState struct {
	ID     string  `json:"id"`
	Action string  `json:"action"`
	State  *string `json:"state"`
	Reason string  `json:"reason"`
}

// HistoryEntry is a decision in GET /hosts/{id}/identity/decisions. State is
// live, inactive, superseded or revoked. A revocation has no state, target or
// scope of its own. An OS pin has the action select, a reset revoke. Family,
// Version, Edition and Build are what the operator stated.
type HistoryEntry struct {
	ID         string    `json:"id"`
	Action     string    `json:"action"`
	Kind       *string   `json:"kind"`
	Scope      *Scope    `json:"scope"`
	ProductID  *string   `json:"product_id"`
	Label      *string   `json:"label"`
	Family     *string   `json:"family"`
	Version    *string   `json:"version"`
	Edition    *string   `json:"edition"`
	Build      *string   `json:"build"`
	Reason     string    `json:"reason"`
	DecidedAt  time.Time `json:"decided_at"`
	Supersedes []string  `json:"supersedes"`
	State      *string   `json:"state"`
}

// Identity is the identity object of every host response.
type Identity struct {
	Hardware Answer           `json:"hardware"`
	OS       OSAnswer         `json:"os"`
	Software []SoftwareAnswer `json:"software"`
}

type Shown struct {
	State      string       `json:"state"`
	Source     string       `json:"source"`
	Label      string       `json:"label"`
	Target     *ShownTarget `json:"target"`
	Family     *string      `json:"family,omitempty"`
	ObservedAt *time.Time   `json:"observed_at,omitempty"`
}

// ShownTarget keeps the decision target separate from a versioned label.
// A maker description cannot be selected or rejected.
type ShownTarget struct {
	ProductID *string `json:"product_id"`
	Label     *string `json:"label"`
}

// Answer is what is known about one subject. A reported model has a label
// and evidence without an accepted product. Suggestions stay separate.
type Answer struct {
	Shown           *Shown       `json:"shown"`
	State           string       `json:"state"`
	Source          *string      `json:"source"`
	ProductID       *string      `json:"product_id"`
	Label           *string      `json:"label"`
	Description     *string      `json:"description,omitempty"`
	Scope           Scope        `json:"scope"`
	Evidence        *Evidence    `json:"evidence"`
	Support         string       `json:"support"`
	DecisionIDs     []string     `json:"decision_ids"`
	Choices         []Choice     `json:"choices"`
	SuggestionState string       `json:"suggestion_state"`
	Suggestions     []Suggestion `json:"suggestions"`
	Rejected        []Rejection  `json:"rejected"`
}

// SoftwareAnswer is an Answer about software on an endpoint. Stated names the
// details that the operator gave. The others were observed.
type SoftwareAnswer struct {
	Answer
	Version *string  `json:"version"`
	Edition *string  `json:"edition"`
	Build   *string  `json:"build"`
	Stated  []string `json:"stated"`
}

// OSAnswer is an Answer about the OS. Family is nil when it is not known.
type OSAnswer struct {
	Answer
	Family  *string  `json:"family"`
	Version *string  `json:"version"`
	Stated  []string `json:"stated"`
}

// Evidence is the newest support for an answer. ObservedAt is when it was
// observed or stated, never when it was stored, merged or reviewed.
type Evidence struct {
	State      string    `json:"state"`
	ObservedAt time.Time `json:"observed_at"`
	Source     string    `json:"source"`
}

// Choice is a live answer that another one, or a rejection, contradicts.
type Choice struct {
	State      string  `json:"state"`
	ProductID  *string `json:"product_id"`
	Label      *string `json:"label"`
	Family     *string `json:"family"`
	Version    *string `json:"version"`
	Edition    *string `json:"edition"`
	Build      *string `json:"build"`
	DecisionID string  `json:"decision_id"`
}

// Suggestion is a target the evidence points to and nobody accepted.
type Suggestion struct {
	Family    *string  `json:"family,omitempty"`
	ProductID *string  `json:"product_id"`
	Label     string   `json:"label"`
	Source    string   `json:"source"`
	Evidence  Evidence `json:"evidence"`
	Refines   bool     `json:"refines"`
}

// Rejection is a hidden target and the decision to supersede to undo it.
type Rejection struct {
	ProductID  *string `json:"product_id"`
	Label      string  `json:"label"`
	DecisionID string  `json:"decision_id"`
}

// Request is one API call. Only Method, Path, Query and Body are sent, and only
// Response comes back. The rest describes the example: Hosts and Events give the
// state before the call, Unavailable names a dependency that cannot be read, and
// NewDecisionID is the ID the server gives the decision it stores, if any.
type Request struct {
	Name          string          `json:"name"`
	Rule          string          `json:"rule"`
	Now           time.Time       `json:"now"`
	Host          string          `json:"host"`
	Hosts         []Host          `json:"hosts"`
	Events        []Event         `json:"events"`
	Auth          Auth            `json:"auth"`
	Unavailable   string          `json:"unavailable,omitempty"`
	NewDecisionID string          `json:"new_decision_id,omitempty"`
	Method        string          `json:"method"`
	Path          string          `json:"path"`
	Query         string          `json:"query,omitempty"`
	Body          json.RawMessage `json:"body,omitempty"`
	Response      Response        `json:"response"`
}

// Auth is the fixture caller. Config keys and their sessions use the admin role.
// Role names the OIDC role when Credential is "session" without a config key.
type Auth struct {
	Enabled    bool   `json:"enabled"`
	Credential string `json:"credential"`
	Role       string `json:"role,omitempty"`
}

// Response is what the server sends. Body is a HostBody, a HistoryBody, an
// ErrorBody or, if supersedes does not match the live decisions, a ConflictBody.
type Response struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// HostBody is the part of a host response that the contract is about. The
// response has all other host fields as well.
type HostBody struct {
	ID       string   `json:"id"`
	Identity Identity `json:"identity"`
}

// HistoryBody is one page of a host's decisions, newest first.
type HistoryBody struct {
	Data       []HistoryEntry `json:"data"`
	Pagination Pagination     `json:"pagination"`
}

// Pagination is the same as in the other lists of the API.
type Pagination struct {
	Page       int `json:"page"`
	PageSize   int `json:"page_size"`
	TotalItems int `json:"total_items"`
	TotalPages int `json:"total_pages"`
}

// ErrorBody is the error envelope of the API. The message is an example, except
// for 401 and 403, where both texts are the ones the API sends today.
type ErrorBody struct {
	Error     string    `json:"error"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
	RequestID string    `json:"request_id"`
}

// ConflictBody adds the live decisions that the request had to name.
type ConflictBody struct {
	ErrorBody
	CurrentDecisionIDs []string `json:"current_decision_ids"`
}

// Load reads the examples in this directory.
func Load() (*Set, error) { return load(files) }

func load(source fs.FS) (*Set, error) {
	var catalog struct {
		Version  int       `json:"version"`
		Products []Product `json:"products"`
	}
	var rules struct {
		Version int    `json:"version"`
		Rules   []Rule `json:"rules"`
	}
	var decisions struct {
		Version int    `json:"version"`
		Cases   []Case `json:"cases"`
	}
	var requests struct {
		Version  int       `json:"version"`
		Requests []Request `json:"requests"`
	}
	for name, into := range map[string]any{
		"catalog.json": &catalog, "rules.json": &rules, "decisions.json": &decisions, "requests.json": &requests,
	} {
		data, err := fs.ReadFile(source, name)
		if err != nil {
			return nil, err
		}
		if err := decode(data, into); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, version := range []int{catalog.Version, rules.Version, decisions.Version, requests.Version} {
		if version != formatVersion {
			return nil, fmt.Errorf("every file must have version %d", formatVersion)
		}
	}
	set := &Set{
		Products: make(map[string]Product), Rules: rules.Rules, Cases: decisions.Cases, Requests: requests.Requests,
	}
	for _, p := range catalog.Products {
		if _, repeated := set.Products[p.ID]; repeated || p.ID == "" || p.Name == "" {
			return nil, fmt.Errorf("catalog.json: empty or repeated product %q", p.ID)
		}
		set.Products[p.ID] = p
	}
	return set, nil
}

// decode accepts one JSON value that spells out every field. A field that is
// unknown, or missing without being optional, is an error, as is null for a list.
func decode(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return errors.New("more than one JSON value")
	}
	if path := nullList("", reflect.ValueOf(into)); path != "" {
		return fmt.Errorf("%s is null or missing, want a list", path)
	}
	complete, err := json.Marshal(into)
	if err != nil {
		return err
	}
	var got, want any
	if err := json.Unmarshal(data, &got); err != nil {
		return err
	}
	if err := json.Unmarshal(complete, &want); err != nil {
		return err
	}
	return sameFields("", got, want)
}

// nullList finds a list without omitempty that is nil.
func nullList(path string, v reflect.Value) string {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			return nullList(path, v.Elem())
		}
	case reflect.Slice:
		for i := range v.Len() {
			if found := nullList(fmt.Sprintf("%s[%d]", path, i), v.Index(i)); found != "" {
				return found
			}
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			return ""
		}
		for i := range v.NumField() {
			tag := v.Type().Field(i).Tag.Get("json")
			name, options, _ := strings.Cut(tag, ",")
			field := v.Field(i)
			if field.Kind() == reflect.Slice && field.IsNil() && options == "" {
				return path + "." + name
			}
			if found := nullList(path+"."+name, field); found != "" {
				return found
			}
		}
	}
	return ""
}

func sameFields(path string, got, want any) error {
	switch want := want.(type) {
	case map[string]any:
		object, _ := got.(map[string]any)
		for key := range want {
			value, ok := object[key]
			if !ok {
				return fmt.Errorf("%s.%s is missing", path, key)
			}
			if err := sameFields(path+"."+key, value, want[key]); err != nil {
				return err
			}
		}
	case []any:
		list, _ := got.([]any)
		for i := range want {
			if err := sameFields(fmt.Sprintf("%s[%d]", path, i), list[i], want[i]); err != nil {
				return err
			}
		}
	default:
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("%s is %v, want %v", path, got, want)
		}
	}
	return nil
}
