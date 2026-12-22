package mcpserver

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

const previewRoute = "POST /api/v1/products/contributions/preview"

func contributionArgs() map[string]any {
	return map[string]any{"host_id": testHostID, "manufacturer": "Acme", "product": "Echo",
		"confirmed_public_identity": true}
}

func exampleExportPatch() map[string]any {
	fixture := fmt.Sprintf("internal/products/testdata/contributions/acme-echo-http-%x.yaml",
		sha256.Sum256([]byte("Acme Echo")))
	return map[string]any{
		"version": 1, "schema_version": 1, "base_rules_hash": "base", "candidate_rules_hash": "candidate",
		"provenance": "confirmed", "pr_title": "Echo", "pr_body": "fixtures",
		"files": []map[string]string{
			{"path": "internal/products/products/acme-echo.yaml", "content": "example"},
			{"path": fixture, "content": "fixtures"},
		},
	}
}

func exampleContribution(patch map[string]any) map[string]any {
	return map[string]any{
		"decision": "new", "product_id": "acme-echo", "privacy": "checks passed", "reason": "exact title",
		"host_id": testHostID,
		"impact":  map[string]any{"validated": true, "warnings": []string{"other matches"}, "hosts": injection},
		"export": map[string]any{"diff": "+example", "destination": "main", "commit_message": "recognize Echo",
			"instructions": "fork", "patch": patch},
	}
}

func TestIncompleteContributionExport(t *testing.T) {
	for _, field := range []string{"version", "schema_version", "base_rules_hash", "candidate_rules_hash",
		"provenance", "files", "missing fixture", "empty file", "wrong path", "product_id"} {
		t.Run(field, func(t *testing.T) {
			patch := exampleExportPatch()
			files := patch["files"].([]map[string]string)
			report := exampleContribution(patch)
			switch field {
			case "product_id":
				delete(report, field)
			case "missing fixture":
				patch["files"] = files[:1]
			case "empty file":
				files[1]["content"] = ""
			case "wrong path":
				files[0]["path"] = "other.yaml"
			default:
				delete(patch, field)
			}
			api := newFakeAPI(t)
			api.json(previewRoute, func() any { return report })
			res := call(t, connect(t, api, Options{}), contributionTool, contributionArgs())
			require.True(t, res.IsError)
			require.NotContains(t, text(t, res), "+example")
		})
	}
}

func TestContributionTool(t *testing.T) {
	api := newFakeAPI(t)
	api.json(previewRoute, func() any { return exampleContribution(exampleExportPatch()) })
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
	out := withNotice(t, res)
	require.NotContains(t, text(t, res), injection)
	require.NotContains(t, text(t, res), testHostID)
	require.Equal(t, "new", out["decision"])
	require.Contains(t, out["export"], "diff")
	require.Contains(t, text(t, res), "other matches")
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
		out := withNotice(t, call(t, connect(t, stub, Options{}), contributionTool, contributionArgs()))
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
