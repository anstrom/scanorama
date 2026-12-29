package mcpserver

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/identity"
	identityfixture "github.com/anstrom/scanorama/test/fixtures/identity"
)

// Replay the same wire objects as the host API, including the empty answers,
// conflicting choices and independent virtual hosts.
func TestServerIdentityInHostViews(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	for _, example := range set.Cases {
		t.Run(example.Name, func(t *testing.T) {
			for _, check := range example.Checks {
				want, err := json.Marshal(check.Identity)
				require.NoError(t, err)
				var host handlers.HostResponse
				require.NoError(t, json.Unmarshal(want, &host.Identity))
				if check.Role != nil {
					host.DeviceType = check.Role.Type
				}
				for _, view := range []any{summarize(&host), compact(&host), detail(&host, nil)} {
					data, err := json.Marshal(view)
					require.NoError(t, err)
					var row struct {
						Role      string `json:"device_type"`
						Untrusted struct {
							Identity json.RawMessage `json:"identity"`
						} `json:"untrusted"`
					}
					require.NoError(t, json.Unmarshal(data, &row))
					require.JSONEq(t, string(want), string(row.Untrusted.Identity))
					require.Equal(t, host.DeviceType, row.Role)
				}
			}
		})
	}
}

func TestSoftwareSupportAndLimits(t *testing.T) {
	label := "App\n" + injection
	version := strings.Repeat("1", maxUntrustedRunes+1)
	host := handlers.HostResponse{}
	for i := 0; i <= summarySoftwareLimit; i++ {
		host.Identity.Software = append(host.Identity.Software, identity.SoftwareAnswer{
			Answer:  identity.Answer{Label: &label, State: identity.AnswerAccepted, Support: identity.SupportEnded},
			Version: &version,
		})
	}
	short := summarize(&host).Untrusted
	require.Equal(t, 1, short.SoftwareOmitted)
	require.Len(t, short.Identity.Software, summarySoftwareLimit)
	full := detail(&host, nil).Untrusted
	require.Zero(t, full.SoftwareOmitted)
	require.Len(t, full.Identity.Software, summarySoftwareLimit+1)
	first := full.Identity.Software[0]
	require.Equal(t, "App "+injection, *first.Label)
	require.Contains(t, *first.Version, truncatedMark)
	require.Equal(t, identity.SupportEnded, first.Support)
}

func TestIdentityCleansScopeAndSuggestions(t *testing.T) {
	host := handlers.HostResponse{}
	host.Identity.Software = []identity.SoftwareAnswer{{Answer: identity.Answer{
		Scope: identity.Scope{Type: identity.ScopeEndpoint, Endpoint: identity.Endpoint{
			VirtualHost: "app\u202e.example\n.test",
		}},
		Suggestions: []identity.Suggestion{{
			Label:    "App\n\u202e" + injection,
			Evidence: identity.AnswerEvidence{Source: "Source\t\u200b" + injection},
		}},
	}}}
	answer := summarize(&host).Untrusted.Identity.Software[0]
	require.Equal(t, "app.example .test", answer.Scope.VirtualHost)
	require.Equal(t, "App "+injection, answer.Suggestions[0].Label)
	require.Equal(t, "Source "+injection, answer.Suggestions[0].Evidence.Source)
}

const decisionRoute = "/api/v1/hosts/" + testHostID + decisionPath

func TestDecisionRequiresSupersedes(t *testing.T) {
	// Exercise the handler independently of the SDK's required-field check.
	var in decisionInput
	in.HostID = testHostID
	in.Decision.Action = identity.ActionUnknown
	in.Decision.Kind = "hardware"
	in.Decision.Scope = &identity.Scope{Type: identity.ScopeHost}
	_, _, err := (&tools{}).decideIdentity(t.Context(), nil, in)
	require.ErrorContains(t, err, "supersedes")
}

func TestDecisionToolRequests(t *testing.T) {
	set, err := identityfixture.Load()
	require.NoError(t, err)
	for _, r := range set.Requests {
		if r.Method != http.MethodPost || r.Response.Status != http.StatusOK ||
			!strings.HasSuffix(r.Path, decisionPath) {
			continue
		}
		t.Run(r.Name, func(t *testing.T) {
			api := newFakeAPI(t)
			api.json("POST "+decisionRoute, func() any { return r.Response.Body })
			cs := connect(t, api, Options{AllowWrites: true})
			args := map[string]any{"host_id": testHostID, "decision": r.Body}
			out := withNotice(t, call(t, cs, "decide_host_identity", args))
			var expected map[string]any
			require.NoError(t, json.Unmarshal(r.Body, &expected))
			if reason, ok := expected["reason"].(string); ok {
				expected["reason"] = reasonPrefix + reason
			}
			data, err := json.Marshal(expected)
			require.NoError(t, err)
			require.Len(t, api.writes(), 1)
			require.JSONEq(t, string(data), api.writes()[0].Body)
			var response map[string]any
			require.NoError(t, json.Unmarshal(r.Response.Body, &response))
			u := out["host"].(map[string]any)["untrusted"].(map[string]any)
			require.Equal(t, response["identity"], u["identity"])
		})
	}
}

func TestSelectOSDecision(t *testing.T) {
	api := newFakeAPI(t)
	api.json("POST "+decisionRoute, updatedHost(map[string]any{"identity": map[string]any{
		"os": map[string]any{"state": "accepted", "family": "Linux", "version": "22.04", "source": "operator"},
	}}))
	cs := connect(t, api, Options{AllowWrites: true})
	const pin = `{"action":"select","kind":"os","scope":{"type":"host"},"family":"Linux",
		"product_id":"ubuntu","version":"22.04","supersedes":["d1"]}`
	args := map[string]any{"host_id": testHostID, "decision": json.RawMessage(pin)}
	out := withNotice(t, call(t, cs, "decide_host_identity", args))
	require.Len(t, api.writes(), 1)
	require.JSONEq(t, pin, api.writes()[0].Body)
	u := out["host"].(map[string]any)["untrusted"].(map[string]any)
	os := u["identity"].(map[string]any)["os"].(map[string]any)
	require.Equal(t, "Linux", os["family"])
	require.Equal(t, "operator", os["source"])
}

func TestDecisionHistoryAndConflict(t *testing.T) {
	api := newFakeAPI(t)
	api.json("GET "+decisionRoute, func() any {
		return map[string]any{"data": []any{
			map[string]any{"id": "d1", "state": "inactive",
				"scope": map[string]any{"type": "endpoint", "virtual_host": "app\u202e.example\n.test"},
				"label": "Device\n" + injection, "reason": "Operator\n" + injection, "notes": "unrelated"},
			map[string]any{"id": "d2", "action": "select", "kind": nil, "scope": nil, "product_id": nil},
		}}
	})
	api.routes["POST "+decisionRoute] = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"message":"changed","current_decision_ids":["d1"]}`)
	}
	cs := connect(t, api, Options{AllowWrites: true})
	res := call(t, cs, "list_identity_decisions", map[string]any{"host_id": testHostID, "page": 2, "page_size": 5})
	page := withNotice(t, res)["user_supplied"].(map[string]any)
	require.Equal(t, "page=2&page_size=5", api.find(http.MethodGet, decisionRoute).Query)
	row := page["data"].([]any)[0].(map[string]any)
	require.Equal(t, "inactive", row["state"])
	require.Equal(t, "Device "+injection, row["label"])
	require.Equal(t, "app.example .test", row["scope"].(map[string]any)["virtual_host"])
	require.Equal(t, "Operator "+injection, row["reason"])
	require.NotContains(t, row, "notes")
	hidden := page["data"].([]any)[1].(map[string]any)
	require.Equal(t, "d2", hidden["id"])
	for _, key := range []string{"kind", "scope", "product_id"} {
		require.Contains(t, hidden, key)
		require.Nil(t, hidden[key])
	}
	args := map[string]any{"host_id": testHostID, "decision": map[string]any{
		"action": "revoke", "supersedes": []string{"d2"},
	}}
	res = call(t, cs, "decide_host_identity", args)
	require.True(t, res.IsError)
	require.Contains(t, text(t, res), "d1")
	require.Len(t, api.writes(), 1)
}

func TestDeviceDescriptionsRemainUntrusted(t *testing.T) {
	for _, answer := range []identity.Answer{
		{State: identity.AnswerReported, Label: new("Example Reader")},
		{State: identity.AnswerUnidentified, Description: new("Example · Printer")},
	} {
		host := handlers.HostResponse{}
		host.Identity.Hardware = answer
		if answer.Description != nil {
			host.Identity.Hardware.Description = new("Example\n· Printer")
		}
		for _, id := range []*identity.HostIdentity{
			compact(&host).Untrusted.Identity, summarize(&host).Untrusted.Identity,
			detail(&host, nil).Untrusted.Identity,
		} {
			require.Equal(t, answer, id.Hardware)
		}
	}
}
