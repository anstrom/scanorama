package products

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/google/jsonschema-go/jsonschema"
	"gopkg.in/yaml.v3"
)

//go:embed schema.json
var schemaJSON []byte

var resolvedSchema = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	var schema jsonschema.Schema
	if err := json.Unmarshal(schemaJSON, &schema); err != nil {
		return nil, fmt.Errorf("parse product schema: %w", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return nil, fmt.Errorf("resolve product schema: %w", err)
	}
	return resolved, nil
})

// ValidateDefinition decodes one YAML document and validates its fields and
// canonical, slash-separated path. Use Load to check references and ID uniqueness.
func ValidateDefinition(path string, data []byte) (Definition, error) {
	definition, err := decodeDefinition(data)
	if err != nil {
		return Definition{}, fmt.Errorf("%s: %w", path, err)
	}
	if expected := definition.canonicalPath(); path != expected {
		return Definition{}, fmt.Errorf("%s: expected canonical path %q", path, expected)
	}
	if err := validateValues(&definition); err != nil {
		return Definition{}, fmt.Errorf("%s: %w", path, err)
	}
	return definition, nil
}

func decodeDefinition(data []byte) (Definition, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var raw map[string]any
	if err := decoder.Decode(&raw); err != nil {
		return Definition{}, fmt.Errorf("decode YAML: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return Definition{}, fmt.Errorf("decode trailing YAML: %w", err)
		}
		return Definition{}, errors.New("expected one YAML document")
	}
	if v, ok := raw["schema_version"].(int); ok && v != SchemaVersion {
		return Definition{}, fmt.Errorf("schema_version %d is %w, expected %d", v, errUnsupportedSchema, SchemaVersion)
	}
	schema, err := resolvedSchema()
	if err != nil {
		return Definition{}, err
	}
	if err := schema.Validate(raw); err != nil {
		return Definition{}, fmt.Errorf("validate schema: %w", err)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return Definition{}, fmt.Errorf("encode definition: %w", err)
	}
	var definition Definition
	if err := json.Unmarshal(encoded, &definition); err != nil {
		return Definition{}, fmt.Errorf("decode definition: %w", err)
	}
	return definition, nil
}

func validateValues(definition *Definition) error {
	for i, rule := range definition.Rules {
		if rule.Operator != OperatorRegex {
			continue
		}
		if _, err := regexp.Compile(rule.Pattern); err != nil {
			return fmt.Errorf("rules[%d].pattern: %w", i, err)
		}
	}
	for i, link := range definition.Documentation {
		parsed, err := url.Parse(link)
		if err != nil || parsed.Hostname() == "" || parsed.User != nil {
			return fmt.Errorf("documentation[%d]: expected an HTTP(S) URL without credentials", i)
		}
	}
	for i, model := range definition.Models {
		if strings.TrimSpace(model) != model || strings.ContainsFunc(model, unicode.IsControl) {
			return fmt.Errorf("models[%d]: expected model name without surrounding whitespace or control characters", i)
		}
	}
	return validateBrandHints(definition.BrandHints)
}
