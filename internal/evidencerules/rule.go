package evidencerules

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
)

// Operator describes how a pattern is compared with a value.
type Operator string

// Literal operators are case-sensitive. A regular expression sets its own flags.
const (
	OperatorExact    Operator = "exact"
	OperatorContains Operator = "contains"
	OperatorPrefix   Operator = "prefix"
	OperatorRegex    Operator = "regex"
)

// Together with maxRules, these keep the preview of a large inventory within a
// few seconds. Regular expressions take most of that time.
const (
	maxEntryRules        = 10
	maxExpressions       = 1000 // regular expressions of a revision
	maxPatternBytes      = 256
	maxPatternOperations = 1000 // of a compiled regular expression
)

// Rule matches one value of one signal. It has no weight, and it never changes
// the score of a device type.
type Rule struct {
	Signal   Signal   `json:"signal" yaml:"signal" validate:"required"`
	Operator Operator `json:"operator" yaml:"operator" validate:"required"`
	Pattern  string   `json:"pattern" yaml:"pattern" validate:"required"`
}

type compiledRule struct {
	Rule
	regex *regexp.Regexp
}

var errUnmatchableSignal = errors.New("tls_product and http_server match only normalized tokens " +
	"(tls_product: wiim-pro, linkplay; http_server: wiim-pro, linkplay, esp-idf) and http_body is not stored; " +
	"for other devices use hostname, http_title, os_text or service_banner")

var errWeakSignal = errors.New("signal cannot identify a product")

var errExpressions = fmt.Errorf("a revision can have at most %d regular expressions", maxExpressions)

var errRuleLimits = fmt.Errorf("an entry can have at most %d rules, with patterns of at most %d bytes and "+
	"without large repetitions", maxEntryRules, maxPatternBytes)

// compileRules validates the rules of one definition. Shared evidence may use a
// signal that cannot identify a product.
func compileRules(rules []Rule, source Source, shared bool) ([]compiledRule, error) {
	if len(rules) > maxEntryRules {
		return nil, errRuleLimits
	}
	compiled := make([]compiledRule, 0, len(rules))
	for i, rule := range rules {
		matcher, err := compileRule(rule, source, shared)
		if err != nil {
			return nil, fmt.Errorf("rules[%d]: %w", i, err)
		}
		if slices.Contains(rules[:i], rule) {
			return nil, fmt.Errorf("rules[%d]: repeated rule", i)
		}
		compiled = append(compiled, matcher)
	}
	slices.SortFunc(compiled, func(a, b compiledRule) int { return compareRules(a.Rule, b.Rule) })
	return compiled, nil
}

func compileRule(rule Rule, source Source, shared bool) (compiledRule, error) {
	policy, known := signalPolicies[rule.Signal]
	switch {
	case !known, policy.localOnly && source == SourceBundled:
		return compiledRule{}, fmt.Errorf("%w: %q", errWeakSignal, rule.Signal)
	case policy.sharedOnly && (!shared || source != SourceBundled):
		return compiledRule{}, errUnmatchableSignal
	}
	matcher := compiledRule{Rule: rule}
	if err := matcher.compilePattern(); err != nil {
		return compiledRule{}, err
	}
	if policy.tokens != nil && !slices.ContainsFunc(policy.tokens, matcher.matches) {
		return compiledRule{}, errUnmatchableSignal
	}
	return matcher, nil
}

func (r *compiledRule) compilePattern() (err error) {
	switch {
	case strings.TrimSpace(r.Pattern) == "":
		return errors.New("a pattern is required")
	case len(r.Pattern) > maxPatternBytes:
		return errRuleLimits
	}
	switch r.Operator {
	case OperatorContains, OperatorPrefix:
	case OperatorExact:
		if strings.TrimSpace(r.Pattern) != r.Pattern {
			return errors.New("an exact pattern cannot start or end with a space")
		}
	case OperatorRegex:
		if r.regex, err = compileExpression(r.Pattern); err != nil {
			return err
		}
		if r.regex.MatchString("") {
			return errors.New("pattern matches empty input")
		}
	default:
		return fmt.Errorf("unknown operator %q", r.Operator)
	}
	return nil
}

// compileExpression bounds the time that a value takes, which grows with the size
// of the compiled program.
func compileExpression(pattern string) (*regexp.Regexp, error) {
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, err
	}
	program, err := syntax.Compile(parsed.Simplify())
	if err != nil {
		return nil, err
	}
	if len(program.Inst) > maxPatternOperations {
		return nil, errRuleLimits
	}
	return regexp.Compile(pattern)
}

func (r *compiledRule) matches(value string) bool {
	switch r.Operator {
	case OperatorExact:
		return value == r.Pattern
	case OperatorContains:
		return strings.Contains(value, r.Pattern)
	case OperatorPrefix:
		return strings.HasPrefix(value, r.Pattern)
	case OperatorRegex:
		return r.regex.MatchString(value)
	default:
		return false
	}
}

func compareRules(a, b Rule) int {
	return cmp.Or(cmp.Compare(a.Signal, b.Signal), cmp.Compare(a.Operator, b.Operator),
		cmp.Compare(a.Pattern, b.Pattern))
}

// plainRules returns an independent copy without the compiled expressions.
func plainRules(compiled []compiledRule) []Rule {
	rules := make([]Rule, 0, len(compiled))
	for _, rule := range compiled {
		rules = append(rules, rule.Rule)
	}
	return rules
}

func (d *definition) expressions() int {
	count := 0
	if d.table != nil {
		count++
	}
	for i := range d.rules {
		if d.rules[i].regex != nil {
			count++
		}
	}
	return count
}

// matches compares text, one form of the observed value, with the rules.
func (d *definition) matches(v *observedValue, text string) bool {
	return slices.ContainsFunc(d.rules, func(rule compiledRule) bool {
		return rule.Signal == v.Signal && (!v.cut || rule.Operator != OperatorExact) && rule.matches(text)
	})
}
