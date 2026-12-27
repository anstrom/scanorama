package products

import (
	"regexp"
	"strings"
)

// ModelMatch identifies a single catalog model, without retaining the observed name.
type ModelMatch struct {
	ProductID string
	Model     string
}

// indexModels is rebuilt with each immutable catalog, including local overrides.
// The zero value marks a spelling shared by multiple products or models.
func indexModels(definitions []Definition) map[string]ModelMatch {
	index := make(map[string]ModelMatch)
	for i := range definitions {
		d := &definitions[i]
		brand := modelKey(d.Manufacturer)
		for _, model := range d.Models {
			key := modelKey(model)
			if key == "" || key == brand || strings.Trim(key, "0123456789") == "" {
				continue
			}
			match := ModelMatch{ProductID: d.ID, Model: model}
			addModelKey(index, key, match)
			if brand != "" && !strings.HasPrefix(key, brand) {
				addModelKey(index, brand+key, match)
			}
		}
	}
	return index
}

func addModelKey(index map[string]ModelMatch, key string, match ModelMatch) {
	if prior, found := index[key]; found && prior != match {
		match = ModelMatch{}
	}
	index[key] = match
}

// Keep meaningful variant markers such as the plus in DS923+.
func modelKey(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '_':
			return -1
		default:
			return r
		}
	}, strings.ToLower(name))
}

// Devices may append an instance number or a serial with at least one digit.
var deviceSuffix = regexp.MustCompile(`(?i)[-_](\d+|[a-z0-9]{6,})$`)

// MatchModelName looks only at the device label, never at its DNS domain.
// A full model takes precedence over treating its last token as an instance.
func (c *Catalog) MatchModelName(name string) ModelMatch {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	key := modelKey(label)
	if match, found := c.models[key]; found {
		return match
	}
	if suffix := deviceSuffix.FindString(label); strings.ContainsAny(suffix, "0123456789") {
		key = modelKey(strings.TrimSuffix(label, suffix))
		if match, found := c.models[key]; found {
			return match
		}
	}
	return c.closeModel(key)
}

// Permit one interior letter typo only in a long name. Do not edit model
// numbers, generation letters beside digits, or the ends of the identifier.
func (c *Catalog) closeModel(key string) ModelMatch {
	const minLength = 10
	if len(key) < minLength {
		return ModelMatch{}
	}
	var result ModelMatch
	for spelling, match := range c.models {
		if !oneLetterOff(key, spelling) {
			continue
		}
		if match.ProductID == "" || (result.ProductID != "" && result != match) {
			return ModelMatch{}
		}
		result = match
	}
	return result
}

func oneLetterOff(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	letter := func(c byte) bool { return c >= 'a' && c <= 'z' }
	for i := 0; i < len(a); i++ {
		if a[i] != b[i] {
			return i > 0 && i+1 < len(a) && letter(a[i-1]) && letter(a[i+1]) &&
				letter(a[i]) && letter(b[i]) && a[i+1:] == b[i+1:]
		}
	}
	return false
}
