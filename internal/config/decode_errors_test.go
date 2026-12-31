package config

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

const configMarker = "ZXQsampleMarker"

func TestConfigSecurity_TypeErrorsOmitValues(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, json, field, want string
	}{
		{"integer", "  port: ZXQsampleMarker", `"port":"ZXQsampleMarker"`, "api.port", "int"},
		{"list", "  api_keys: ZXQsampleMarker", `"api_keys":"ZXQsampleMarker"`, "api.api_keys", "[]string"},
		{"long", "  port: " + strings.Repeat(configMarker, 200),
			`"port":"` + strings.Repeat(configMarker, 200) + `"`, "api.port", "int"},
		{"multiline", "  port: |\n    ZXQ\n    YW\n", `"port":"ZXQ\nYW"`, "api.port", "int"},
		{"nested map", "  oidc: {role_map: ZXQsampleMarker}", `"oidc":{"role_map":"ZXQsampleMarker"}`,
			"api.oidc.role_map", "map[string]string"},
		{"nested bool", "  oidc: {enabled: ZXQsampleMarker}", `"oidc":{"enabled":"ZXQsampleMarker"}`,
			"api.oidc.enabled", "bool"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadFile(t, "config.yaml", "api:\n"+tc.yaml+"\n")
			require.ErrorAs(t, err, new(*yaml.TypeError))
			assert.ErrorContains(t, err, "line 2")
			assert.ErrorContains(t, err, tc.field)
			assert.ErrorContains(t, err, "found string, expected "+tc.want)
			assert.NotContains(t, err.Error(), "ZXQ")
			assert.NotContains(t, err.Error(), "YW")

			_, err = loadFile(t, "config.json", "{\"api\":{\n"+tc.json+"}}")
			require.ErrorAs(t, err, new(*json.UnmarshalTypeError))
			assert.ErrorContains(t, err, "line 2")
			assert.ErrorContains(t, err, tc.field)
			assert.ErrorContains(t, err, "found string, expected "+tc.want)
			assert.NotContains(t, err.Error(), "ZXQ")
			assert.NotContains(t, err.Error(), "YW")
		})
	}
}

func TestConfigSecurity_JSONNumberAfterRemovedKey(t *testing.T) {
	warnings := captureWarnings(t)
	_, err := loadFile(t, "config.json", `{
		"api": {"request_timeout": [
			"ZXQsampleMarker"],
			"port": 9865123456789123456789123456789}
	}`)
	require.ErrorAs(t, err, new(*json.UnmarshalTypeError))
	assert.ErrorContains(t, err, "line 4")
	assert.ErrorContains(t, err, "api.port")
	assert.ErrorContains(t, err, "number")
	assert.ErrorContains(t, err, "int")
	assert.NotContains(t, err.Error(), "9865")
	entries := warnings()
	require.Len(t, entries, 1)
	assert.Equal(t, "api.request_timeout", entries[0]["key"])
}

func TestConfigSecurity_JSONRepeatedSection(t *testing.T) {
	_, err := loadFile(t, "config.json", `{
		"api": {"oidc": {"enabled": false}},
		"API": {"enabled": true, "OIDC": {
			"enabled": "ZXQsampleMarker"
		}}
	}`)
	require.ErrorAs(t, err, new(*json.UnmarshalTypeError))
	assert.ErrorContains(t, err, "line 4")
	assert.ErrorContains(t, err, "api.oidc.enabled")
	assert.NotContains(t, err.Error(), "ZXQ")
}

func TestConfigSecurity_SyntaxAndTagErrorsOmitInput(t *testing.T) {
	_, err := loadFile(t, "config.json", "{\"api\":{\n\"port\":ZXQsampleMarker}}")
	require.ErrorAs(t, err, new(*json.SyntaxError))
	assert.ErrorContains(t, err, "line 2")
	assert.NotContains(t, err.Error(), "Z")

	_, err = loadFile(t, "config.yaml", "api:\n  port: !!int ZXQsampleMarker\n")
	require.ErrorContains(t, err, "line 2")
	assert.ErrorContains(t, err, "string")
	assert.ErrorContains(t, err, "int")
	assert.NotContains(t, err.Error(), "ZXQ")

	_, err = loadFile(t, "config.yaml", "api:\n  port: *ZXQsampleMarker\n")
	require.ErrorContains(t, err, "YAML decode error")
	assert.NotContains(t, err.Error(), "ZXQ")
	require.ErrorIs(t, safeJSONUnmarshal([]byte("{"), &Config{}), io.ErrUnexpectedEOF)
	require.ErrorIs(t, safeYAMLUnmarshal(nil, &Config{}), io.EOF)
}

func TestConfigSecurity_MultipleYAMLTypeErrors(t *testing.T) {
	_, err := loadFile(t, "config.yaml", "api:\n  port: 'ZXQ`'\n  enabled: [ZXQsampleMarker]\n  api_keys: {x: ZXQ}\n")
	require.ErrorAs(t, err, new(*yaml.TypeError))
	for _, want := range []string{
		"line 2", "line 3", "line 4", "string", "int", "sequence", "bool", "map", "[]string",
	} {
		assert.ErrorContains(t, err, want)
	}
	assert.NotContains(t, err.Error(), "ZXQ")
}

func TestConfigSecurity_YAMLCollectionElementOnSharedLine(t *testing.T) {
	for _, input := range []string{
		"api: {cors_origins: [[ZXQsampleMarker]], host: h}",
		"api: {host: h, oidc: {role_map: {role: [ZXQsampleMarker]}}}",
		"api: {host: [ZXQsampleMarker], cors_origins: [[ZXQsampleMarker]]}",
	} {
		_, err := loadFile(t, "config.yaml", input)
		require.ErrorAs(t, err, new(*yaml.TypeError))
		assert.ErrorContains(t, err, "line 1: found sequence, expected string")
		assert.NotContains(t, err.Error(), "api.host")
		assert.NotContains(t, err.Error(), "ZXQ")
	}

	_, err := loadFile(t, "config.yaml", "api: {cors_origins: [x], host: [ZXQsampleMarker]}")
	require.ErrorContains(t, err, "line 1: api.host: found sequence, expected string")
	assert.NotContains(t, err.Error(), "ZXQ")
}

func TestConfigSecurity_AmbiguousYAMLPaths(t *testing.T) {
	for _, input := range []string{
		"discovery: {networks: [{enabled: ZXQ}], auto_seed: yes}",
		"{discovery: {networks: [{enabled: ZXQ}]}, api: {enabled: on}}",
		"api: {<<: {host: h, enabled: ZXQ}, auth_enabled: yes}",
		"{flags: &flags {enabled: ZXQ}, api: {<<: [*flags], auth_enabled: yes}}",
		"{flag: &flag ZXQ, api: {enabled: *flag, auth_enabled: on}}",
		// The explicit tls field overrides a recursive merge in the defaults.
		"api: {<<: {enabled: ZXQ, tls: &tls {<<: *tls}}, tls: {}, auth_enabled: on}",
	} {
		_, err := loadFile(t, "config.yaml", input)
		require.ErrorAs(t, err, new(*yaml.TypeError))
		assert.ErrorContains(t, err, "line 1: found string, expected bool")
		assert.NotContains(t, err.Error(), "ZXQ")
	}

	_, err := loadFile(t, "config.yaml",
		"discovery: {networks: [{name: [ZXQ]}], defaults: {method: [ZXQ]}}")
	require.ErrorAs(t, err, new(*yaml.TypeError))
	assert.Equal(t, 2, strings.Count(err.Error(), "line 1: found sequence, expected string"))
	assert.NotContains(t, err.Error(), "ZXQ")

	_, err = loadFile(t, "config.yaml", "api: {<<: {enabled: yes}, port: ZXQ}")
	require.ErrorContains(t, err, "line 1: api.port: found string, expected int")
	assert.NotContains(t, err.Error(), "ZXQ")
}

func TestConfigSecurity_YAMLKeyDiagnostics(t *testing.T) {
	_, err := loadFile(t, "config.yaml", "api:\n  port: 1\n  port: ZXQsampleMarker\n")
	require.ErrorContains(t, err, "line 3")
	assert.ErrorContains(t, err, "already defined at line 2")
	assert.NotContains(t, err.Error(), "ZXQ")

	_, err = loadFile(t, "config.yaml", "api:\n  port: !ZXQtag ZXQsampleMarker\n")
	require.ErrorContains(t, err, "line 2")
	assert.ErrorContains(t, err, "expected int")
	assert.NotContains(t, err.Error(), "ZXQ")

	_, err = loadFile(t, "config.yaml", "api:\n  port: \"ZXQsampleMarker\\q\"\n")
	require.ErrorContains(t, err, "line 2")
	assert.NotContains(t, err.Error(), "ZXQ")
}

func TestConfigSecurity_UnknownKeysNameOnlyTheKey(t *testing.T) {
	warnings := captureWarnings(t)
	_, err := loadFile(t, "config.yaml", databaseYAML+"api:\n  typo: ZXQsampleMarker\n")
	require.NoError(t, err)
	entries := warnings()
	require.Len(t, entries, 1)
	assert.Equal(t, "Ignoring unknown config key", entries[0]["msg"])
	assert.Equal(t, "line 3: field typo not found in type config.APIConfig", entries[0]["detail"])

	_, err = loadFile(t, "config.json", `{"api":{"typo":"ZXQsampleMarker"}}`)
	require.ErrorContains(t, err, `json: unknown field "typo"`)
	assert.NotContains(t, err.Error(), "ZXQ")
}
