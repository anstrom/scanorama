package identity

import (
	"regexp"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/productcatalog"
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
	id := r.HardwareID(match)
	if r.hasLongerModel(id, "") {
		r.ambiguous[id] = true
	}
	addModelKey(r.models, key, match)
	if brand != "" && !strings.HasPrefix(key, brand) {
		addModelKey(r.models, brand+key, match)
	}
}

// Include manual and structured-only products. If a name rule uses the
// product name, check that label as well as the catalog model code.
func (r *DeviceRecognition) hasLongerModel(id, label string) bool {
	p := r.byID[id]
	brand := modelKey(p.Vendor)
	key := strings.TrimPrefix(modelKey(p.Model), brand)
	name := modelKey(label)
	for _, other := range r.byID {
		if other.Kind != productcatalog.Hardware || !strings.EqualFold(other.Vendor, p.Vendor) || other.ID == id {
			continue
		}
		if strings.HasPrefix(strings.TrimPrefix(modelKey(other.Model), brand), key) ||
			name != "" && strings.HasPrefix(modelKey(other.Name), name) {
			return true
		}
	}
	return false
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
	matches, label, shorter := r.exactModels(name)
	if len(matches) > 0 {
		return slices.Clone(matches)
	}
	if matches := r.closeModel(label); len(matches) > 0 {
		return matches
	}
	return r.closeModel(shorter)
}

// exactModels also returns the labels to try for a spelling suggestion.
func (r *DeviceRecognition) exactModels(name string) (matches []ModelMatch, label, shorter string) {
	label, _, _ = strings.Cut(strings.TrimSpace(name), ".")
	matches = r.models[modelKey(label)]
	if len(matches) == 0 {
		if suffix := deviceSuffix.FindString(label); strings.ContainsAny(suffix, "0123456789") {
			shorter = strings.TrimSuffix(label, suffix)
			matches = r.models[modelKey(shorter)]
		}
	}
	return matches, label, shorter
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
