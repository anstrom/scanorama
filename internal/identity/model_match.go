package identity

import (
	"regexp"
	"slices"
	"strings"
)

// ModelMatch identifies a single catalog model, without retaining the observed name.
type ModelMatch struct {
	DeviceID string
	Model    string
}

func (r *DeviceRecognition) indexModel(match ModelMatch, vendor string) {
	brand, key := modelKey(vendor), modelKey(match.Model)
	if key == "" || key == brand || strings.Trim(key, "0123456789") == "" {
		return
	}
	addModelKey(r.models, key, match)
	if brand != "" && !strings.HasPrefix(key, brand) {
		addModelKey(r.models, brand+key, match)
	}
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
func (r *DeviceRecognition) ModelCandidates(name string) []ModelMatch {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	key := modelKey(label)
	if match, found := r.models[key]; found {
		return slices.Clone(match)
	}
	var shorter string
	if suffix := deviceSuffix.FindString(label); strings.ContainsAny(suffix, "0123456789") {
		shorter = strings.TrimSuffix(label, suffix)
		if match, found := r.models[modelKey(shorter)]; found {
			return slices.Clone(match)
		}
	}
	if matches := r.closeModel(label); len(matches) > 0 {
		return matches
	}
	return r.closeModel(shorter)
}

// Permit one interior letter typo only in a long name. Preserve token
// boundaries from the catalog even if the reported name is compact.
func (r *DeviceRecognition) closeModel(label string) []ModelMatch {
	const minLength = 10
	length := len(modelKey(label))
	if length < minLength {
		return nil
	}
	var result []ModelMatch
	for spelling, matches := range r.models {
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
