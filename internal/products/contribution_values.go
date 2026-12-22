package products

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	publicLabelMaxLength    = 36
	publicLabelMaxWords     = 4
	publicWordMaxLength     = 16
	unclassifiedFixtureType = "unknown"
)

var (
	publicLabelShape = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*([ -][A-Za-z0-9]+)*$`)
	longDigitRun     = regexp.MustCompile(`\d{5,}`)
	versionToken     = regexp.MustCompile(`(?i)^(v|fw|sn|mac|imei)\d+$`)
	macLikeID        = regexp.MustCompile(`(?i)[a-f0-9]{12}|\b([a-f0-9]{2}[-: ]){5}[a-f0-9]{2}\b|` +
		`\b([a-f0-9]{4}[-. ]){2}[a-f0-9]{4}\b`)
)

func publicWords(label string) []string {
	return strings.Fields(strings.ReplaceAll(strings.ToLower(label), "-", " "))
}

func validPublicLabel(label string) bool {
	if len(label) > publicLabelMaxLength || macLikeID.MatchString(label) ||
		!publicLabelShape.MatchString(label) || longDigitRun.MatchString(label) {
		return false
	}
	words := publicWords(label)
	if len(words) > publicLabelMaxWords {
		return false
	}
	for _, word := range words {
		if len(word) > publicWordMaxLength || versionToken.MatchString(word) {
			return false
		}
		switch word {
		case "local", "private", "internal", "serial", "firmware", "password", "token", "imei", "ssid", "uuid",
			"key", "secret", "hostname":
			return false
		}
	}
	return true
}

func genericPublicLabel(label string) bool {
	for _, word := range publicWords(label) {
		switch word {
		case "gateway", "router", "switch", "camera", "printer", "nas", "device", "dashboard", "server",
			"network", "wireless", "web", "setup", "welcome", "heater", "heaters", "linux", "embedded", "controller",
			"generic", "status", "home", "interface", "admin", "manager", "login", "http", "service", "services",
			"ssh", "tcp", "udp", "tls", "ssl", "snmp", "esp", "idf", "system", "default":
			continue
		default:
			return false
		}
	}
	return true
}

func publicProductTitle(manufacturer, product string) string {
	if productWithoutManufacturer(manufacturer, product) != product {
		return product
	}
	return manufacturer + " " + product
}

func productWithoutManufacturer(manufacturer, product string) string {
	if strings.EqualFold(product, manufacturer) {
		return ""
	}
	if prefix := strings.ToLower(manufacturer); strings.HasPrefix(strings.ToLower(product), prefix+" ") ||
		strings.HasPrefix(strings.ToLower(product), prefix+"-") {
		return product[len(manufacturer)+1:]
	}
	return product
}

func publicSlug(label string) string {
	return strings.Join(publicWords(label), "-")
}

func contributionFixturePath(id, title string) string {
	return "testdata/contributions/" + contributionFixtureID(id, title) + ".yaml"
}

func contributionFixtureID(id, title string) string {
	sum := sha256.Sum256([]byte(title))
	return id + "-http-" + hex.EncodeToString(sum[:])
}

func syntheticContributionFixtures(definition *Definition, title string) []catalogFixture {
	base := contributionFixtureID(definition.ID, title)
	return []catalogFixture{
		{
			Name: base + "-positive", Signals: Signals{publicTitleSignal: {title}},
			Product: definition.ID, Type: unclassifiedFixtureType,
		},
		{
			Name: base + "-near-miss", Signals: Signals{publicTitleSignal: {title + " Setup"}},
			Type: unclassifiedFixtureType,
		},
		{Name: base + "-insufficient-evidence", Signals: Signals{}, Type: unclassifiedFixtureType},
	}
}

func contributionDefinition(
	files fs.FS, definition *Definition, rule Rule, decision ContributionDecision,
) ([]byte, error) {
	var document yaml.Node
	if decision == ContributionNew {
		copyOfDefinition := *definition
		copyOfDefinition.Rules = []Rule{rule}
		if err := document.Encode(&copyOfDefinition); err != nil {
			return nil, errors.New("cannot encode the public product definition")
		}
	} else if err := appendContributionRule(files, &document, definition.canonicalPath(), rule); err != nil {
		return nil, err
	}
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		return nil, errors.New("cannot encode the public product definition")
	}
	return output.Bytes(), nil
}

func appendContributionRule(files fs.FS, document *yaml.Node, path string, rule Rule) error {
	data, err := fs.ReadFile(files, path)
	if err != nil || yaml.Unmarshal(data, document) != nil {
		return errors.New("cannot read the embedded product for amendment")
	}
	fields := document.Content[0]
	promoteInventoryHint(fields)
	var newRule yaml.Node
	if err := newRule.Encode(rule); err != nil {
		return errors.New("cannot encode the public recognition rule")
	}
	for i := 0; i < len(fields.Content); i += 2 {
		if fields.Content[i].Value == "rules" {
			rules := fields.Content[i+1]
			rules.Content = append(rules.Content, &newRule)
			return nil
		}
	}
	key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "rules"}
	rules := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{&newRule}}
	fields.Content = append(fields.Content, key, rules)
	return nil
}

// A first identity rule supersedes the inventory disclaimer. Preserve the
// original attribution and leave unrelated operator notes intact.
func promoteInventoryHint(fields *yaml.Node) {
	const origin = "Scanorama device type inventory (#1532)."
	const disclaimer = "Type hint only. This entry does not identify a product or model."
	var provenance, notes *yaml.Node
	for i := 0; i < len(fields.Content); i += 2 {
		switch fields.Content[i].Value {
		case "provenance":
			provenance = fields.Content[i+1]
		case "notes":
			notes = fields.Content[i+1]
		}
	}
	if provenance != nil && provenance.Value == origin {
		provenance.Value += " " + contributionProvenance
		if notes != nil && notes.Value == disclaimer {
			notes.Value = "Product recognition requires the confirmed public HTTP title."
		}
	}
}
