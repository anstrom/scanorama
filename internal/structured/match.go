// Package structured matches named fields from one reviewed reply at a time.
// It has no dependency on plugins, network transports or inventory storage.
package structured

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/capability"
)

// Reply contains only fields from a single observation.
type Reply struct {
	Source string
	Fields map[string]string
}

// Match is an exact, case-sensitive conjunction. A reply may contain
// additional reviewed fields, but all required values must occur together.
type Match struct {
	Source string
	Fields map[string]string
}

// ReportsHardware reports whether this rule may suggest a host model.
func (m Match) ReportsHardware() bool { return capability.ReportsHardware(m.Source) }

// ReportsHardware reports whether this reply may supply host model evidence.
func (r Reply) ReportsHardware() bool { return capability.ReportsHardware(r.Source) }

// FromFacts projects one complete set of stored facts. A mismatched parser,
// unrelated capability or ambiguous field invalidates the entire reply.
func FromFacts(source string, facts []capability.StoredFact) (Reply, bool) {
	if len(facts) == 0 {
		return Reply{}, false
	}
	reply := Reply{Source: source, Fields: make(map[string]string, len(facts))}
	for _, fact := range facts {
		field, bound := strings.CutPrefix(fact.Source, source+".")
		out, reviewed := capability.Field(source, field)
		if !bound || !reviewed || out.ParserRef != fact.ParserRef || !validText(fact.Value) {
			return Reply{}, false
		}
		if _, duplicate := reply.Fields[field]; duplicate {
			return Reply{}, false
		}
		reply.Fields[field] = fact.Value
	}
	return reply, true
}

func validText(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// Validate checks that each field belongs to this source.
func (m *Match) Validate() error {
	if m == nil || len(m.Fields) == 0 {
		return fmt.Errorf("expected at least one structured field")
	}
	for field, value := range m.Fields {
		if _, ok := capability.Field(m.Source, field); !ok {
			return fmt.Errorf("unreviewed source %q or field %q", m.Source, field)
		}
		if !validText(value) {
			return fmt.Errorf("invalid string for field %q", field)
		}
	}
	return nil
}

// Matches compares a validated rule to a single reply.
func (m Match) Matches(r Reply) bool {
	if m.Source != r.Source || m.Validate() != nil {
		return false
	}
	for field, value := range m.Fields {
		if r.Fields[field] != value {
			return false
		}
	}
	return true
}

// UnmarshalYAML checks tags before decoding because yaml.v3 otherwise
// coerces numbers and booleans to strings. Reject aliases and merge keys too.
func (m *Match) UnmarshalYAML(node *yaml.Node) error {
	var decoded Match
	err := mapping(node, func(key string, value *yaml.Node) error {
		switch key {
		case "source":
			if !isString(value) {
				return fmt.Errorf("expected string source")
			}
			decoded.Source = value.Value
		case "fields":
			decoded.Fields = make(map[string]string)
			return mapping(value, func(field string, v *yaml.Node) error {
				if !isString(v) {
					return fmt.Errorf("expected string value for %q", field)
				}
				decoded.Fields[field] = v.Value
				return nil
			})
		default:
			return fmt.Errorf("unexpected structured match key %q", key)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*m = decoded
	return nil
}

func isString(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str"
}

func mapping(n *yaml.Node, visit func(string, *yaml.Node) error) error {
	if n.Kind != yaml.MappingNode || n.ShortTag() != "!!map" {
		return fmt.Errorf("expected a mapping at line %d", n.Line)
	}
	seen := make(map[string]bool)
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		if !isString(key) || seen[key.Value] {
			return fmt.Errorf("expected a distinct string key at line %d", key.Line)
		}
		seen[key.Value] = true
		if err := visit(key.Value, n.Content[i+1]); err != nil {
			return err
		}
	}
	return nil
}

// Overlaps reports whether one reply could satisfy both validated rules.
// A shared field requiring two different values makes that impossible.
func (m Match) Overlaps(other Match) bool {
	if m.Source != other.Source {
		return false
	}
	for field, value := range m.Fields {
		if want, ok := other.Fields[field]; ok && want != value {
			return false
		}
	}
	return true
}
