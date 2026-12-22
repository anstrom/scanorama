package products

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Signals holds stored values keyed by the signal names in schema.json.
// Send multiple observations as separate values. An absent or blank value
// supplies no evidence.
type Signals map[string][]string

// Evidence identifies the rule and stored observation behind a match.
type Evidence struct {
	Rule   Rule
	Value  string
	Shared bool // A platform or generic rule also matched this observation.
}

// Match identifies a definition with matching evidence.
type Match struct {
	ID       string
	Evidence []Evidence
}

// Evaluation reports independent product and platform matches.
// ProductID is set only when exactly one product qualifies.
type Evaluation struct {
	ProductID         string
	Ambiguous         bool
	ProductCandidates []Match
	PlatformMatches   []Match
}

type compiledDefinition struct {
	id    string
	kind  Kind
	rules []compiledRule
}

type compiledRule struct {
	rule  Rule
	regex *regexp.Regexp
}

func compileDefinitions(definitions []Definition) []compiledDefinition {
	compiled := make([]compiledDefinition, 0, len(definitions))
	for i := range definitions {
		definition := &definitions[i]
		if len(definition.Rules) == 0 {
			continue
		}
		rules := make([]compiledRule, 0, len(definition.Rules))
		for _, rule := range definition.Rules {
			rules = append(rules, compileRule(rule))
		}
		compiled = append(compiled, compiledDefinition{id: definition.ID, kind: definition.Kind, rules: rules})
	}
	return compiled
}

// compileRule requires a rule whose expression validateValues accepted.
func compileRule(rule Rule) compiledRule {
	matcher := compiledRule{rule: rule}
	if rule.Operator == OperatorRegex {
		matcher.regex = regexp.MustCompile(rule.Pattern)
	}
	return matcher
}

type observation struct {
	signal string
	value  string
}

const hostnameSignal = "hostname"

// Evaluate matches stored evidence against the catalog without changing it or
// consulting the device-type classifier.
func (c *Catalog) Evaluate(signals Signals) Evaluation {
	shared := make(map[observation]bool)
	platforms := make([]Match, 0)
	for i := range c.matchers {
		definition := &c.matchers[i]
		if definition.kind == KindProduct {
			continue
		}
		evidence := definition.match(signals)
		for _, item := range evidence {
			shared[observation{item.Rule.Signal, item.Value}] = true
		}
		if definition.kind == KindPlatform && len(evidence) > 0 {
			platforms = append(platforms, Match{ID: definition.id, Evidence: evidence})
		}
	}

	result := Evaluation{ProductCandidates: make([]Match, 0), PlatformMatches: platforms}
	for i := range c.matchers {
		definition := &c.matchers[i]
		if definition.kind == KindProduct {
			private := c.Source(definition.id) == SourcePrivate
			result.addProduct(definition.id, definition.match(signals), shared, private)
		}
	}
	return result
}

func (result *Evaluation) addProduct(id string, evidence []Evidence, shared map[observation]bool, localHostname bool) {
	if len(evidence) == 0 {
		return
	}
	qualifies := false
	for i := range evidence {
		item := &evidence[i]
		item.Shared = shared[observation{item.Rule.Signal, item.Value}]
		identity := identitySignal(item.Rule.Signal) || (localHostname && item.Rule.Signal == hostnameSignal)
		if !item.Shared && item.Rule.Strength == StrengthStrong && identity {
			qualifies = true
		}
	}
	result.ProductCandidates = append(result.ProductCandidates, Match{ID: id, Evidence: evidence})
	if qualifies {
		result.Ambiguous = result.Ambiguous || result.ProductID != ""
		if result.Ambiguous {
			result.ProductID = ""
		} else {
			result.ProductID = id
		}
	}
}

func identitySignal(signal string) bool {
	switch signal {
	case tlsProduct, httpServer, "os_text", "service_banner", "http_title", "snmp_text", "snmp_oid", "mdns_service":
		return true
	default:
		return false
	}
}

func (d *compiledDefinition) match(signals Signals) []Evidence {
	matched := make(map[observation]Rule)
	for _, matcher := range d.rules {
		for _, raw := range signals[matcher.rule.Signal] {
			value := normalizedValue(matcher.rule.Signal, raw)
			if value == "" || !matcher.matches(value) {
				continue
			}
			key := observation{matcher.rule.Signal, value}
			if previous, exists := matched[key]; !exists || stronger(matcher.rule.Strength, previous.Strength) {
				matched[key] = matcher.rule
			}
		}
	}
	ordered := slices.SortedFunc(maps.Keys(matched), func(a, b observation) int {
		return cmp.Or(cmp.Compare(a.signal, b.signal), cmp.Compare(a.value, b.value))
	})
	evidence := make([]Evidence, 0, len(ordered))
	for _, key := range ordered {
		evidence = append(evidence, Evidence{Rule: matched[key], Value: key.value})
	}
	return evidence
}

func stronger(a, b Strength) bool {
	return (a == StrengthStrong && b != StrengthStrong) || (a == StrengthModerate && b == StrengthWeak)
}

func (m compiledRule) matches(value string) bool {
	switch m.rule.Operator {
	case OperatorExact:
		return value == m.rule.Pattern
	case OperatorContains:
		return strings.Contains(value, m.rule.Pattern)
	case OperatorPrefix:
		return strings.HasPrefix(value, m.rule.Pattern)
	case OperatorRegex:
		return m.regex.MatchString(value)
	default:
		return false
	}
}
