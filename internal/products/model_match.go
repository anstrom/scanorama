package products

import (
	"regexp"
	"slices"
	"strings"
)

// ModelMatch identifies a single catalog model, without retaining the observed name.
type ModelMatch struct {
	ProductID string
	Model     string
}

// indexModels is rebuilt with each immutable catalog, including local overrides.
// Keep every candidate so independent brand evidence can break a tie.
func indexModels(definitions []Definition) map[string][]ModelMatch {
	index := make(map[string][]ModelMatch)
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

func addModelKey(index map[string][]ModelMatch, key string, match ModelMatch) {
	if !slices.Contains(index[key], match) {
		index[key] = append(index[key], match)
	}
}

// Keep meaningful variant markers such as the plus in DS923+.
func modelKey(name string) string {
	return strings.Map(func(r rune) rune {
		if modelSeparator(r) {
			return -1
		}
		return r
	}, strings.ToLower(name))
}

func modelSeparator(r rune) bool {
	return r == ' ' || r == '-' || r == '_'
}

// Devices may append an instance number or a serial with at least one digit.
var deviceSuffix = regexp.MustCompile(`(?i)[-_](\d+|[a-z0-9]{6,})$`)

// ModelCandidates looks only at the device label, never at its DNS domain.
// A full model takes precedence over treating its last token as an instance.
func (c *Catalog) ModelCandidates(name string) []ModelMatch {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	key := modelKey(label)
	if match, found := c.models[key]; found {
		return slices.Clone(match)
	}
	var shorter string
	if suffix := deviceSuffix.FindString(label); strings.ContainsAny(suffix, "0123456789") {
		shorter = strings.TrimSuffix(label, suffix)
		if match, found := c.models[modelKey(shorter)]; found {
			return slices.Clone(match)
		}
	}
	if matches := c.closeModel(label); len(matches) > 0 {
		return matches
	}
	return c.closeModel(shorter)
}

// Permit one interior letter typo only in a long name. Preserve token
// boundaries from the catalog even if the reported name is compact.
func (c *Catalog) closeModel(label string) []ModelMatch {
	const minLength = 10
	length := len(modelKey(label))
	if length < minLength {
		return nil
	}
	var result []ModelMatch
	for spelling, matches := range c.models {
		if len(spelling) != length {
			continue
		}
		for _, match := range matches {
			brand := strings.TrimSuffix(spelling, modelKey(match.Model))
			if oneLetterOff(label, brand+" "+match.Model) && !slices.Contains(result, match) {
				result = append(result, match)
			}
		}
	}
	return result
}

func oneLetterOff(a, b string) bool {
	left, right := modelKey(a), modelKey(b)
	if len(left) != len(right) {
		return false
	}
	letter := func(c byte) bool { return c >= 'a' && c <= 'z' }
	for i := 0; i < len(left); i++ {
		if left[i] != right[i] {
			return i > 0 && i+1 < len(left) && letter(left[i-1]) && letter(left[i+1]) &&
				letter(left[i]) && letter(right[i]) && left[i+1:] == right[i+1:] &&
				tokenInterior(a, i) && tokenInterior(b, i)
		}
	}
	return false
}

func tokenInterior(name string, offset int) bool {
	for _, token := range strings.FieldsFunc(strings.ToLower(name), modelSeparator) {
		if offset < len(token) {
			return offset > 0 && offset+1 < len(token)
		}
		offset -= len(token)
	}
	return false
}
