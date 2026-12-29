package mcpserver

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

const previewRoute = "POST /api/v1/catalog/contributions/preview"

func contributionArgs() map[string]any {
	return map[string]any{"target": testHostID, "kind": "hardware", "vendor": "Example Labs", "product": "Orbit R9",
		"confirmed_public_identity": true}
}

func exampleContribution(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile("../../test/fixtures/localrules/contribution.json")
	require.NoError(t, err)
	var report map[string]any
	require.NoError(t, json.Unmarshal(data, &report))
	report["host_id"] = testHostID
	report["impact"].(map[string]any)["hosts"] = injection
	report["export"].(map[string]any)["notes"] = injection
	report["export"].(map[string]any)["private_rule"] = injection
	return report
}

func TestIncompleteContributionExport(t *testing.T) {
	for _, field := range []string{"version", "base_rules_hash", "candidate_rules_hash",
		"provenance", "files", "missing fixture", "empty file", "wrong path", "product_id"} {
		t.Run(field, func(t *testing.T) {
			report := exampleContribution(t)
			patch := report["export"].(map[string]any)["patch"].(map[string]any)
			files := patch["files"].([]any)
			switch field {
			case "product_id":
				delete(report, field)
			case "missing fixture":
				patch["files"] = files[:1]
			case "empty file":
				files[1].(map[string]any)["content"] = ""
			case "wrong path":
				files[0].(map[string]any)["path"] = "other.yaml"
			default:
				delete(patch, field)
			}
			api := newFakeAPI(t)
			api.json(previewRoute, func() any { return report })
			res := call(t, connect(t, api, Options{}), contributionTool, contributionArgs())
			require.True(t, res.IsError)
			require.NotContains(t, text(t, res), "diff --git")
		})
	}
}

func TestContributionTool(t *testing.T) {
	api := newFakeAPI(t)
	report := exampleContribution(t)
	api.json(previewRoute, func() any { return report })
	cs := connect(t, api, Options{})
	tools, err := cs.ListTools(t.Context(), nil)
	require.NoError(t, err)
	for _, tool := range tools.Tools {
		if tool.Name == contributionTool {
			require.True(t, tool.Annotations.ReadOnlyHint)
			require.NotNil(t, tool.Annotations.OpenWorldHint)
			require.False(t, *tool.Annotations.OpenWorldHint)
			require.Contains(t, tool.Description, "Never auto-confirm")
		}
	}
	args := contributionArgs()
	res := call(t, cs, contributionTool, args)
	out := withNotice(t, res)["user_supplied"].(map[string]any)
	require.NotContains(t, text(t, res), injection)
	require.NotContains(t, text(t, res), testHostID)
	require.Equal(t, "new", out["decision"])
	require.Contains(t, out["export"], "diff")
	require.Equal(t, float64(7), out["impact"].(map[string]any)["evaluated"])
	requests := api.writes()
	require.Len(t, requests, 1)
	expected, err := json.Marshal(args)
	require.NoError(t, err)
	require.JSONEq(t, string(expected), requests[0].Body)
}

func TestContributionToolRefusal(t *testing.T) {
	api := newFakeAPI(t)
	args := contributionArgs()
	args["confirmed_public_identity"] = false
	res := call(t, connect(t, api, Options{}), contributionTool, args)
	require.True(t, res.IsError)
	require.Empty(t, api.writes())
	for _, decision := range []string{"keep-local", "already-covered"} {
		stub := newFakeAPI(t)
		stub.json(previewRoute, func() any {
			return map[string]any{"decision": decision, "reason": "no change", "privacy": "no files"}
		})
		cs := connect(t, stub, Options{})
		out := withNotice(t, call(t, cs, contributionTool, contributionArgs()))["user_supplied"].(map[string]any)
		require.Equal(t, decision, out["decision"])
		require.NotContains(t, out, "export")
	}
}

func TestContributionToolErrors(t *testing.T) {
	for status, message := range map[int]string{
		http.StatusOK: "preview unavailable", http.StatusInternalServerError: "preview unavailable",
		http.StatusBadRequest: "host UUID", http.StatusForbidden: "api.auth_enabled",
		http.StatusUnauthorized: "authenticate",
	} {
		api := newFakeAPI(t)
		if status == http.StatusOK {
			api.json(previewRoute, func() any {
				return map[string]any{"decision": "new", "reason": "title", "privacy": "checked",
					"export": map[string]any{"diff": injection}}
			})
		} else {
			api.status(previewRoute, status, injection)
		}
		res := call(t, connect(t, api, Options{}), contributionTool, contributionArgs())
		require.True(t, res.IsError)
		require.NotContains(t, text(t, res), injection)
		require.Contains(t, text(t, res), message)
		require.NotContains(t, text(t, res), "export")
	}
}

func TestContributionAcknowledgment(t *testing.T) {
	api := newFakeAPI(t)
	api.json(previewRoute, func() any {
		return map[string]any{"decision": "keep-local", "reason": "also a host name", "privacy": "no files",
			"local_names": []string{"Orbit R9"}}
	})
	cs := connect(t, api, Options{})
	args := contributionArgs()
	out := withNotice(t, call(t, cs, contributionTool, args))["user_supplied"].(map[string]any)
	require.NotContains(t, out, "export")
	require.Len(t, api.writes(), 1)
	args["acknowledged_names"] = out["local_names"]
	withNotice(t, call(t, cs, contributionTool, args))
	require.Contains(t, api.writes()[1].Body, "acknowledged_names")
}
