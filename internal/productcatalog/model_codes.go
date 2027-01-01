package productcatalog

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"regexp/syntax"
	"strings"
)

// ModelCodeTable describes model codes found in one observed value. Its
// consumer supplies the adapter corroboration and chooses the evidence source.
type ModelCodeTable struct {
	ID           string            `yaml:"id"`
	Pattern      string            `yaml:"pattern"`
	Codes        map[string]string `yaml:"codes"`
	Fallback     string            `yaml:"fallback"`
	AdapterBrand string            `yaml:"adapter_brand"`
	Source       string            `yaml:"source"`
	License      string            `yaml:"license"`
	pattern      *regexp.Regexp
	lookup       map[string]string
}

var modelCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_,\-]*$`)
var tableID = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Compile validates the table against its catalog before it can match values.
func (t *ModelCodeTable) Compile(products map[string]*Product) error {
	if err := t.validateMetadata(products[t.Fallback]); err != nil {
		return fmt.Errorf("model code table %q: %w", t.ID, err)
	}
	pattern, code, err := codeCapture(t.Pattern)
	if err != nil {
		return fmt.Errorf("model code table %q: %w", t.ID, err)
	}
	if err := t.validateCodes(products, code); err != nil {
		return fmt.Errorf("model code table %q: %w", t.ID, err)
	}
	t.pattern = pattern
	return nil
}

func (t *ModelCodeTable) validateMetadata(family *Product) error {
	if !tableID.MatchString(t.ID) {
		return errors.New("expected a lowercase table ID")
	}
	source, err := url.Parse(t.Source)
	if err != nil || source.Scheme != "https" || source.Hostname() == "" || source.User != nil {
		return errors.New("source must be an HTTPS URL")
	}
	if strings.TrimSpace(t.License) == "" {
		return errors.New("specify the source license")
	}
	if family == nil || family.Kind != Hardware || family.Model != "" {
		return fmt.Errorf("fallback %q must be a hardware family", t.Fallback)
	}
	if t.AdapterBrand != "" && t.AdapterBrand != family.Vendor {
		return errors.New("adapter brand must be the fallback's vendor")
	}
	return nil
}

func (t *ModelCodeTable) validateCodes(products map[string]*Product, captured *regexp.Regexp) error {
	if len(t.Codes) == 0 {
		return errors.New("expected at least one code")
	}
	lookup := make(map[string]string, len(t.Codes))
	for code, id := range t.Codes {
		if !modelCode.MatchString(code) || !captured.MatchString(code) {
			return fmt.Errorf("code %q must match the code capture", code)
		}
		key := strings.ToLower(code)
		if _, exists := lookup[key]; exists {
			return fmt.Errorf("duplicate code %q (case-insensitive)", code)
		}
		lookup[key] = id
		if id == t.Fallback {
			continue
		}
		p := products[id]
		if p == nil || p.Kind != Hardware || p.Model == "" ||
			p.Vendor != products[t.Fallback].Vendor || p.Relations.Parent != t.Fallback {
			return fmt.Errorf("code %q: %q must be the fallback or a model of %q", code, id, t.Fallback)
		}
	}
	t.lookup = lookup
	return nil
}

func codeCapture(expr string) (pattern, code *regexp.Regexp, err error) {
	tree, err := syntax.Parse(expr, syntax.Perl)
	if err != nil || tree.Op != syntax.OpConcat || tree.Sub[0].Op != syntax.OpBeginText ||
		tree.Sub[len(tree.Sub)-1].Op != syntax.OpEndText {
		return nil, nil, fmt.Errorf("expected an anchored pattern, got %q", expr)
	}
	pattern, err = regexp.Compile("(?i)" + expr)
	if err != nil || pattern.NumSubexp() != 1 || pattern.SubexpIndex("code") != 1 {
		return nil, nil, errors.New("expected one named code capture")
	}
	code = capturePattern(tree)
	if code == nil || code.MatchString("") {
		return nil, nil, errors.New("the code capture must match a nonempty code")
	}
	return pattern, code, nil
}

func capturePattern(tree *syntax.Regexp) *regexp.Regexp {
	if tree.Op == syntax.OpCapture {
		// The full pattern was already compiled successfully.
		return regexp.MustCompile(`(?i)\A(?:` + tree.Sub[0].String() + `)\z`)
	}
	for _, child := range tree.Sub {
		if pattern := capturePattern(child); pattern != nil {
			return pattern
		}
	}
	return nil
}

// Lookup returns the mapped product, the fallback for an unknown captured
// code, or an empty string when the value does not match a compiled table.
func (t *ModelCodeTable) Lookup(value string) string {
	if t.pattern == nil {
		return ""
	}
	parts := t.pattern.FindStringSubmatch(value)
	if len(parts) == 0 || parts[1] == "" {
		return ""
	}
	if id := t.lookup[strings.ToLower(parts[1])]; id != "" {
		return id
	}
	return t.Fallback
}

// Example returns a value that carries the code, or an empty string when the
// pattern has any part other than fixed text around the capture.
func (t *ModelCodeTable) Example(code string) string {
	tree, err := syntax.Parse(t.Pattern, syntax.Perl)
	if t.pattern == nil || err != nil || tree.Op != syntax.OpConcat {
		return ""
	}
	var example strings.Builder
	for _, part := range tree.Sub {
		switch part.Op {
		case syntax.OpBeginText, syntax.OpEndText:
		case syntax.OpLiteral:
			example.WriteString(string(part.Rune))
		case syntax.OpCapture:
			example.WriteString(code)
		default:
			return ""
		}
	}
	match := t.pattern.FindStringSubmatch(example.String())
	if len(match) == 0 || match[1] != code {
		return ""
	}
	return example.String()
}
