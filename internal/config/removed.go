package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

const noScanSetting = "scan options come from the scan's profile"

// removedKeys holds the settings that older versions accepted and never used,
// by dotted key, with what to do instead. A file that still sets one loads,
// with a warning.
var removedKeys = map[string]string{
	"scanning.default_interval":         "create a schedule in the web UI or with the CLI",
	"scanning.max_scan_timeout":         "scans get their timeout when they are created",
	"scanning.default_ports":            noScanSetting,
	"scanning.enable_service_detection": noScanSetting,
	"scanning.enable_os_detection":      noScanSetting,
	"scanning.retry":                    "failed scans are not retried",
	"scanning.rate_limit":               noScanSetting,
	"scanning.snmp_community":           "store the community with PUT /api/v1/admin/snmp/credentials",
	"api.request_timeout":               "use api.read_timeout and api.write_timeout",
	"logging.rotation":                  "rotate the log file with logrotate and copytruncate, or log to stdout",
	"logging.structured":                "use logging.format: json",
	"logging.request_logging":           "requests are always logged",
}

// removedGroups holds the settings of the removed keys that were sections. Each
// had an environment variable of its own.
var removedGroups = map[string][]string{
	"scanning.retry":      {"max_retries", "retry_delay", "backoff_multiplier"},
	"scanning.rate_limit": {"enabled", "requests_per_second", "burst_size"},
	"logging.rotation":    {"enabled", "max_size_mb", "max_backups", "max_age_days", "compress"},
}

// removedKey is a removed setting found in a config file; line is 0 when it is
// not known.
type removedKey struct {
	key  string
	line int
}

// warnRemovedKeys logs what each removed key in the file at path is replaced
// by.
func warnRemovedKeys(path string, found []removedKey) {
	for _, r := range found {
		attrs := []any{"file", path, "key", r.key, "instead", removedKeys[r.key]}
		if r.line > 0 {
			attrs = append(attrs, "line", r.line)
		}
		slog.Warn("Config key has no effect and was removed; delete it from the file", attrs...)
	}
}

// warnedRemovedEnv records the variables already reported per config file: the
// CLI loads the same file more than once per command.
var warnedRemovedEnv sync.Map

// warnRemovedEnv logs each environment variable that is set for a removed
// setting, the first time the file at path is loaded. An empty variable counts
// as not set. It names the variable only: a value can be a secret.
func warnRemovedEnv(path string) {
	for _, key := range slices.Sorted(maps.Keys(removedKeys)) {
		for _, name := range removedEnvNames(key) {
			if os.Getenv(name) == "" {
				continue
			}
			if _, seen := warnedRemovedEnv.LoadOrStore(path+":"+name, struct{}{}); !seen {
				slog.Warn("Environment variable has no effect: its setting was removed; unset it",
					"variable", name, "key", key, "instead", removedKeys[key])
			}
		}
	}
}

// removedEnvNames returns the environment variables a removed key had.
func removedEnvNames(key string) []string {
	settings, isGroup := removedGroups[key]
	if !isGroup {
		return []string{envName(key)}
	}
	names := make([]string, 0, len(settings))
	for _, setting := range settings {
		names = append(names, envName(key+"."+setting))
	}
	return names
}

// reportedAsRemoved reports whether msg, from unknownYAMLKeys, is about one of
// the keys in found.
func reportedAsRemoved(found []removedKey, msg string) bool {
	for _, r := range found {
		name := r.key[strings.LastIndexByte(r.key, '.')+1:]
		if strings.HasPrefix(msg, fmt.Sprintf("line %d: field %s not found", r.line, name)) {
			return true
		}
	}
	return false
}

// removedYAMLKeys returns the removed keys data sets, in file order. data must
// have been decoded before: that rejects an alias that contains itself in any
// section read here.
func removedYAMLKeys(data []byte) []removedKey {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 {
		return nil
	}
	var found []removedKey
	eachYAMLKey(doc.Content[0], func(section string, value *yaml.Node, _ int) {
		if !hasRemovedKeys(section) {
			return
		}
		eachYAMLKey(value, func(name string, _ *yaml.Node, line int) {
			key := section + "." + name
			if _, ok := removedKeys[key]; ok {
				found = append(found, removedKey{key: key, line: line})
			}
		})
	})
	return found
}

// hasRemovedKeys reports whether settings of section were removed.
func hasRemovedKeys(section string) bool {
	for key := range removedKeys {
		if strings.HasPrefix(key, section+".") {
			return true
		}
	}
	return false
}

// eachYAMLKey calls visit for every key of a YAML mapping, including those it
// gets through an alias or a merge key (<<). Any other node has none.
func eachYAMLKey(node *yaml.Node, visit func(name string, value *yaml.Node, line int)) {
	switch node.Kind {
	case yaml.AliasNode:
		eachYAMLKey(node.Alias, visit)
	case yaml.MappingNode:
		const pair = 2
		for i := 0; i+1 < len(node.Content); i += pair {
			key, value := node.Content[i], node.Content[i+1]
			if key.Tag != "!!merge" {
				visit(key.Value, value, key.Line)
				continue
			}
			merged := []*yaml.Node{value}
			if value.Kind == yaml.SequenceNode {
				merged = value.Content
			}
			for _, m := range merged {
				eachYAMLKey(m, visit)
			}
		}
	}
}

// dropRemovedJSONKeys returns data without removed keys, with a warning the
// first time a given file is read: the JSON decoder rejects unknown keys.
func dropRemovedJSONKeys(path string, data []byte) []byte {
	stripped, found := stripRemovedJSONKeys(data)
	if len(found) > 0 && firstWarning(path, data) {
		warnRemovedKeys(path, found)
	}
	return stripped
}

// stripRemovedJSONKeys returns data without removed keys, and those it had, in
// file order. Like the decoder it ignores the case of keys, and it keeps
// everything else as it is, also a section listed twice. Data without removed
// keys, or that is not a JSON object, is returned unchanged.
func stripRemovedJSONKeys(data []byte) ([]byte, []removedKey) {
	var found []removedKey
	stripped, ok := filterJSONObject(data, func(section string, value json.RawMessage) (json.RawMessage, bool) {
		kept, ok := filterJSONObject(value, func(name string, value json.RawMessage) (json.RawMessage, bool) {
			key, removed := removedJSONKey(section, name)
			if removed {
				found = append(found, removedKey{key: key})
			}
			return value, !removed
		})
		if !ok {
			return value, true
		}
		return kept, true
	})
	if !ok || len(found) == 0 {
		return data, nil
	}
	return stripped, found
}

// removedJSONKey returns the removed key that name in section stands for.
func removedJSONKey(section, name string) (string, bool) {
	for key := range removedKeys {
		if strings.EqualFold(key, section+"."+name) {
			return key, true
		}
	}
	return "", false
}

// filterJSONObject rebuilds the object data from what keep returns for each
// member, in order, leaving out those it reports false for. It returns false
// when data is not a valid object.
func filterJSONObject(
	data []byte, keep func(name string, value json.RawMessage) (json.RawMessage, bool),
) (json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	var out bytes.Buffer
	out.Write(data[:decoder.InputOffset()])
	haveMember := false
	prev := decoder.InputOffset()
	for decoder.More() {
		start := prev
		token, err := decoder.Token()
		name, isName := token.(string)
		if err != nil || !isName {
			return nil, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		// Preserve line numbers for errors from the config decoder. A
		// removed member can itself span several lines.
		end := decoder.InputOffset()
		prev = end
		valueStart := end - int64(len(value))
		value, keepIt := keep(name, value)
		if !keepIt {
			out.WriteString(strings.Repeat("\n", bytes.Count(data[start:end], []byte("\n"))))
			continue
		}
		if haveMember {
			out.WriteByte(',')
		}
		haveMember = true
		out.WriteString(strings.Repeat("\n", bytes.Count(data[start:valueStart], []byte("\n"))))
		quoted, err := json.Marshal(name)
		if err != nil {
			return nil, false
		}
		out.Write(quoted)
		out.WriteByte(':')
		out.Write(value)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, false
	}
	out.Write(data[prev:decoder.InputOffset()])
	return out.Bytes(), true
}
