package identity

import (
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/anstrom/scanorama/internal/structured"
)

type structuredHint struct {
	ID      yaml.Node        `yaml:"id"`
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
	if hint.ID.ShortTag() != "!!str" || !recognitionID.MatchString(id) {
		return errors.New("invalid rule ID")
	}
	if err := hint.Match.Validate(); err != nil {
		return err
	}
	if !hint.Match.ReportsHardware() && !namesServiceModel(hint.Match) {
		return errors.New("source cannot identify host hardware")
	}
	p := r.byID[hint.Product]
	if p == nil || p.Model == "" {
		return fmt.Errorf("invalid model %q", hint.Product)
	}
	m := ModelMatch{DeviceID: deviceID, Model: p.Model}
	for _, rule := range r.structured {
		if rule.id == id {
			return errors.New("duplicate rule ID")
		}
		if rule.model != m && rule.match.Overlaps(hint.Match) {
			return fmt.Errorf("conflicts with %q", rule.id)
		}
	}
	// More than one structured rule can select a model. A board match
	// alone never enables hostname matching for the same product.
	if bound := r.HardwareID(m); bound == "" {
		if _, err := r.bindModel(deviceID, hint.Product); err != nil {
			return err
		}
	} else if bound != hint.Product {
		return fmt.Errorf("conflicting model %q", hint.Product)
	}
	r.structured = append(r.structured, structuredModelRule{id, hint.Match, m})
	return nil
}

// namesServiceModel accepts a rule for an advertised service only if it reviews the
// type together with the model: a print server advertises the models of its printers.
func namesServiceModel(m structured.Match) bool {
	return m.Source == "mdns.service" && m.Fields["type"] != "" && m.Fields["model"] != ""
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
