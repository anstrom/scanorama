package identity

import (
	"errors"
	"fmt"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/productrules"
	"github.com/anstrom/scanorama/internal/structured"
)

const mdnsServiceSource = "mdns.service"
const mdnsDeviceSource = "mdns.device"

type structuredHint struct {
	ID            yaml.Node        `yaml:"id"`
	Product       string           `yaml:"product"`
	Match         structured.Match `yaml:"match"`
	ServiceFamily bool             `yaml:"service_family"`
}

type structuredModelRule struct {
	id    string
	match structured.Match
	model ModelMatch
}

func (r *DeviceRecognition) addStructuredHint(deviceID string, hint *structuredHint, siblings []structuredHint) error {
	id := hint.ID.Value
	if hint.ID.ShortTag() != "!!str" || !recognitionID.MatchString(id) {
		return errors.New("invalid rule ID")
	}
	if err := hint.Match.Validate(); err != nil {
		return err
	}
	p := r.byID[hint.Product]
	if err := hint.validateTarget(deviceID, p, siblings); err != nil {
		return err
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
	if err := r.bindStructured(m, hint.Product); err != nil {
		return err
	}
	r.structured = append(r.structured, structuredModelRule{id, hint.Match, m})
	return nil
}

func (h *structuredHint) validateTarget(deviceID string, p *productcatalog.Product, siblings []structuredHint) error {
	if p == nil {
		return fmt.Errorf("invalid model %q", h.Product)
	}
	if h.ServiceFamily {
		if p.ID != deviceID || p.Model != "" || h.Match.Source != mdnsServiceSource ||
			len(h.Match.Fields) != 1 || !productrules.ValidMDNSType(h.Match.Fields["type"]) {
			return errors.New("expected a hardware family identified by its mDNS service type")
		}
		return nil
	}
	if !h.Match.ReportsHardware() && !namesServiceModel(h.Match) {
		return errors.New("source cannot identify host hardware")
	}
	// Even a reviewed model may name the whole family, such as a Cast receiver.
	if p.Model == "" && (p.ID != deviceID || !namesDeviceFamily(deviceID, h.Match, siblings)) {
		return fmt.Errorf("invalid model %q", h.Product)
	}
	return nil
}

func (r *DeviceRecognition) bindStructured(m ModelMatch, product string) error {
	if m.Model == "" {
		return r.bind(m, product)
	}
	if bound := r.HardwareID(m); bound == "" {
		_, err := r.bindModel(m.DeviceID, product)
		return err
	} else if bound != product {
		return fmt.Errorf("conflicting model %q", product)
	}
	return nil
}

// A family can use a manufacturer and model pair, or the exact Cast
// model already reviewed for the same product in its mDNS rule.
func namesDeviceFamily(deviceID string, m structured.Match, siblings []structuredHint) bool {
	if namesServiceModel(m) || m.ReportsHardware() && m.Fields["manufacturer"] != "" && m.Fields["model"] != "" {
		return true
	}
	if m.Source != capability.CastInfo || m.Fields["model"] == "" {
		return false
	}
	for i := range siblings {
		rule := &siblings[i]
		match := rule.Match
		if rule.Product == deviceID && match.Source == mdnsServiceSource && len(match.Fields) == 2 &&
			match.Fields["type"] == "_googlecast._tcp" && match.Fields["model"] == m.Fields["model"] {
			return true
		}
	}
	return false
}

// namesServiceModel accepts a rule for an advertised service only if it reviews the
// type together with the model: a print server advertises the models of its printers.
func namesServiceModel(m structured.Match) bool {
	return m.Source == mdnsServiceSource && m.Fields["type"] != "" && m.Fields["model"] != ""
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
