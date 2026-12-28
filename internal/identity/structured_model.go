package identity

import (
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/anstrom/scanorama/internal/structured"
)

type structuredHint struct {
	ID      yaml.Node        `yaml:"id"`
	Label   string           `yaml:"label"`
	Product string           `yaml:"product"`
	Match   structured.Match `yaml:"match"`
}

type structuredModelRule struct {
	id    string
	match structured.Match
	model ModelMatch
}

func (r *DeviceRecognition) addStructuredHint(deviceID string, hint *structuredHint) error {
	id := hint.ID.Value
	if hint.ID.ShortTag() != "!!str" || !recognitionID.MatchString(id) || strings.TrimSpace(hint.Label) == "" {
		return errors.New("invalid rule ID or model label")
	}
	if err := hint.Match.Validate(); err != nil {
		return err
	}
	if !hint.Match.ReportsHardware() {
		return errors.New("source cannot identify host hardware")
	}
	m := ModelMatch{DeviceID: deviceID, Model: hint.Label}
	for _, rule := range r.structured {
		if rule.id == id {
			return errors.New("duplicate rule ID")
		}
		if rule.model != m && rule.match.Overlaps(hint.Match) {
			return fmt.Errorf("conflicts with %q", rule.id)
		}
	}
	if r.HardwareID(m) == "" {
		if err := r.bind(m, hint.Product); err != nil {
			return err
		}
		// Making a model selectable does not grant a hostname the same
		// authority as the structured evidence required by this rule.
		r.choices[deviceID] = append(r.choices[deviceID], hint.Label)
	}
	hardware, err := r.Resolve(m)
	if err != nil {
		return err
	}
	if hardware.ID != hint.Product || hardware.Model != m.Model {
		return fmt.Errorf("inconsistent hardware target %q", hint.Product)
	}
	r.structured = append(r.structured, structuredModelRule{id, hint.Match, m})
	return nil
}

// StructuredModel considers complete current replies from one host. A false
// result signals conflicting models, so callers can withhold weaker guesses.
// No match returns an empty model and true, allowing other hints to apply.
func (r *DeviceRecognition) StructuredModel(replies []structured.Reply) (ModelMatch, string, bool) {
	var result ModelMatch
	var source string
	for _, reply := range replies {
		for _, family := range r.families {
			match, ok := family.match(reply)
			if !ok {
				continue
			}
			if source != "" && result != match {
				return ModelMatch{}, "", false
			}
			if source == "" || reply.Source < source {
				result, source = match, reply.Source
			}
		}
		for _, rule := range r.structured {
			if !rule.match.Matches(reply) {
				continue
			}
			if source != "" && result != rule.model {
				return ModelMatch{}, "", false
			}
			// Report a stable source when several plugins agree.
			if source == "" || reply.Source < source {
				result, source = rule.model, reply.Source
			}
		}
	}
	return result, source, true
}
