package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Security: decoder errors can include credentials. Keep the cause for
// errors.Is and errors.As, and build the displayed message from metadata.
type configError struct {
	message string
	cause   error
}

func (e *configError) Error() string { return e.message }
func (e *configError) Unwrap() error { return e.cause }

func typeMessage(line int, field, found, expected string) string {
	if field != "" {
		field += ": "
	}
	return fmt.Sprintf("line %d: %sfound %s, expected %s", line, field, found, expected)
}

// yaml.v3 supplies one string per problem. Match the whole diagnostic,
// including the final Go type, since a scalar can contain quotes and newlines.
var (
	unknownYAMLField = regexp.MustCompile(`(?s)^line \d+: field .* not found in type \S+$`)
	yamlType         = regexp.MustCompile(`(?s)^line (\d+): cannot unmarshal (\S+).* into (\S+)$`)
	yamlLine         = regexp.MustCompile(`^(?:yaml: )?line (\d+):`)
	yamlDuplicate    = regexp.MustCompile(`^line (\d+): mapping key .* already defined at line (\d+)$`)
)

var yamlKinds = map[string]string{
	"!!str": "string", "!!int": "integer", "!!bool": "boolean", "!!float": "float",
	"!!seq": "sequence", "!!map": "map", "!!null": "null", "!!timestamp": "timestamp",
	"!!binary": "binary",
}

func yamlConfigError(doc *yaml.Node, err error) error {
	var problems *yaml.TypeError
	if errors.As(err, &problems) {
		fields := yamlFieldIndex{paths: make(map[yamlLocation]string), aliases: make(map[yamlTarget]bool)}
		if len(doc.Content) != 0 {
			fields.visit(doc.Content[0], reflect.TypeFor[Config](), []string{})
		}
		messages := make([]string, 0, len(problems.Errors))
		for _, problem := range problems.Errors {
			messages = append(messages, yamlProblem(problem, fields.paths))
		}
		return &configError{strings.Join(messages, "\n  "), err}
	}
	if strings.HasPrefix(err.Error(), "yaml: cannot decode ") {
		if message := taggedScalarError(doc, err.Error()); message != "" {
			return &configError{message, err}
		}
	}
	if errors.Is(err, io.EOF) {
		return err
	}
	return &configError{yamlSyntaxMessage(err.Error()), err}
}

type yamlLocation struct {
	line     int
	tag      string
	expected string
}

type yamlTarget struct {
	node *yaml.Node
	typ  reflect.Type
}

type yamlFieldIndex struct {
	paths   map[yamlLocation]string
	aliases map[yamlTarget]bool
}

// Only direct struct fields have a reliable path. A nil path marks an
// indirect value that can still make another match on the same line ambiguous.
func (idx *yamlFieldIndex) visit(n *yaml.Node, t reflect.Type, path []string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if n.Kind == yaml.AliasNode {
		// yaml.v3 reports the anchor's line. Visit each target once per
		// destination type, including when aliases form a cycle.
		target := yamlTarget{n.Alias, t}
		if n.Alias != nil && !idx.aliases[target] {
			idx.aliases[target] = true
			idx.visit(n.Alias, t, nil)
		}
		return
	}

	location := yamlLocation{n.Line, n.Tag, t.String()}
	if _, exists := idx.paths[location]; exists {
		idx.paths[location] = ""
	} else {
		idx.paths[location] = strings.Join(path, ".")
	}

	switch {
	case n.Kind == yaml.SequenceNode && t.Kind() == reflect.Slice:
		for _, item := range n.Content {
			idx.visit(item, t.Elem(), nil)
		}
	case n.Kind == yaml.MappingNode && (t.Kind() == reflect.Struct || t.Kind() == reflect.Map):
		idx.mapping(n, t, path)
	}
}

func (idx *yamlFieldIndex) mapping(n *yaml.Node, t reflect.Type, path []string) {
	const pair = 2
	for i := 0; i+1 < len(n.Content); i += pair {
		key, value := n.Content[i], n.Content[i+1]
		if key.Tag == "!!merge" {
			if value.Kind == yaml.SequenceNode {
				for _, item := range value.Content {
					idx.visit(item, t, nil)
				}
			} else {
				idx.visit(value, t, nil)
			}
			continue
		}
		if t.Kind() == reflect.Map {
			idx.visit(key, t.Key(), nil)
			idx.visit(value, t.Elem(), nil)
			continue
		}
		if key.Kind == yaml.AliasNode && key.Alias != nil {
			key = key.Alias
		}
		for j := range t.NumField() {
			field := t.Field(j)
			name, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
			if name == "" || key.Value != name {
				continue
			}
			child := path
			if child != nil {
				child = append(child, name)
			}
			idx.visit(value, field.Type, child)
			break
		}
	}
}

func yamlProblem(problem string, fields map[yamlLocation]string) string {
	if match := yamlType.FindStringSubmatch(problem); match != nil {
		line, _ := strconv.Atoi(match[1])
		kind := yamlKinds[match[2]]
		if kind == "" {
			kind = "tagged value"
		}
		return typeMessage(line, fields[yamlLocation{line, match[2], match[3]}], kind, match[3])
	}
	if match := yamlDuplicate.FindStringSubmatch(problem); match != nil {
		return "line " + match[1] + ": mapping key already defined at line " + match[2]
	}
	return yamlSyntaxMessage(problem)
}

func yamlSyntaxMessage(problem string) string {
	if match := yamlLine.FindStringSubmatch(problem); match != nil {
		return "line " + match[1] + ": invalid YAML"
	}
	return "invalid YAML"
}

// Explicit scalar tags fail during resolution, before yaml.v3 adds a line.
// Match the tagged node without following aliases, which can form cycles.
func taggedScalarError(node *yaml.Node, problem string) string {
	if node.Kind == yaml.ScalarNode && node.Style&yaml.TaggedStyle != 0 {
		found, _, _ := strings.Cut(strings.TrimPrefix(problem, "yaml: cannot decode "), " ")
		if want := yamlKinds[node.Tag]; want != "" &&
			problem == "yaml: cannot decode "+found+" `"+node.Value+"` as a "+node.Tag {
			return typeMessage(node.Line, "", yamlKinds[found], want)
		}
	}
	for _, child := range node.Content {
		if msg := taggedScalarError(child, problem); msg != "" {
			return msg
		}
	}
	return ""
}

func jsonConfigError(data []byte, err error, section string) error {
	var mismatch *json.UnmarshalTypeError
	var syntax *json.SyntaxError
	var nested *configError
	switch {
	case errors.As(err, &mismatch):
		offset := mismatch.Offset
		if errors.As(err, &nested) {
			// OIDCConfig decodes its own object, so its offsets are relative.
			section = "api.oidc"
			base, _ := oidcOffset(data, section)
			offset += base
		}
		field := strings.Trim(section+"."+mismatch.Field, ".")
		kind, _, _ := strings.Cut(mismatch.Value, " ")
		expected := mismatch.Type.String()
		if section != "" && mismatch.Field == "" {
			expected = "config.OIDCConfig"
		}
		return &configError{typeMessage(jsonLine(data, offset), field, kind, expected), err}
	case errors.As(err, &syntax):
		return &configError{fmt.Sprintf("line %d: invalid JSON", jsonLine(data, syntax.Offset)), err}
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return fmt.Errorf("line %d: %w", jsonLine(data, int64(len(data))), err)
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return err
	default:
		return &configError{"invalid JSON", err}
	}
}

func jsonLine(data []byte, offset int64) int {
	return 1 + bytes.Count(data[:min(offset, int64(len(data)))], []byte("\n"))
}

// A JSON section can occur more than once. Find the first OIDC object
// that failed to decode, in file order, only on the error path.
func oidcOffset(data []byte, section string) (int64, bool) {
	name, rest, _ := strings.Cut(section, ".")
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return 0, false
	}
	for decoder.More() {
		key, err := decoder.Token()
		var value json.RawMessage
		if err != nil || decoder.Decode(&value) != nil {
			break
		}
		if !strings.EqualFold(key.(string), name) {
			continue
		}
		start := decoder.InputOffset() - int64(len(value))
		if rest == "" {
			if json.Unmarshal(value, &OIDCConfig{}) != nil {
				return start, true
			}
		} else if offset, ok := oidcOffset(value, rest); ok {
			return start + offset, true
		}
	}
	return 0, false
}
