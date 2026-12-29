package identityfixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
)

func TestLoad(t *testing.T) {
	set, err := Load()
	require.NoError(t, err)
	require.NoError(t, set.validate())
	assert.NotEmpty(t, set.Products)
	assert.NotEmpty(t, set.Rules)
	assert.NotEmpty(t, set.Cases)
	assert.NotEmpty(t, set.Requests)
}

// TestProductsMatchTheCatalog keeps the examples in step with the catalog and
// the evidence window that ship.
func TestProductsMatchTheCatalog(t *testing.T) {
	set, err := Load()
	require.NoError(t, err)
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	schedule := lifecycle.Bundled()
	for id, want := range set.Products {
		got, listed := catalog.Product(id)
		if want.Origin == "private" {
			assert.False(t, listed, id)
			continue
		}
		require.True(t, listed, id)
		assert.Equal(t, want.Kind, string(got.Kind), id)
		assert.Equal(t, want.Name, got.Name, id)
		parent := ""
		if want.Parent != nil {
			parent = *want.Parent
		}
		assert.Equal(t, parent, got.Relations.Parent, id)
		if want.Support != nil {
			result := lifecycle.Evaluate(schedule, lifecycle.Input{Product: id}, schedule.FetchedAt, 0)
			assert.Equal(t, *want.Support, result.Status, id)
		}
	}
	assert.Equal(t, evidenceWindow, identity.Policy{}.ObservationWindow())
}

func TestLoadRejectsBrokenFiles(t *testing.T) {
	tests := []struct {
		name, file, old, replacement, want string
	}{
		{"cut short", "decisions.json", "\n  ]\n}\n", "", "unexpected EOF"},
		{"trailing value", "catalog.json", "\n  ]\n}\n", "\n  ]\n} {}", "more than one JSON value"},
		{"another version", "catalog.json", `"version": 1`, `"version": 2`, "version"},
		{"unknown field", "decisions.json", `"rule":`, `"rules":`, "unknown field"},
		{"missing field", "decisions.json", `"suggestion_state": "available",`, "", "suggestion_state is missing"},
		{"null list", "decisions.json", `"choices": []`, `"choices": null`, "choices is null"},
		{"repeated product", "catalog.json", `"id": "debian"`, `"id": "ubuntu"`, "repeated product"},
		{"repeated case", "decisions.json", `"undo-rejection-after-expiry"`,
			`"undo-rejection-restores-original-time"`, "is repeated"},
		{"repeated rule", "rules.json", `"name": "os-reset"`, `"name": "os-pins"`, "is repeated"},
		{"repeated request", "requests.json", `"select-unlisted-label"`, `"answer-unknown"`, "is repeated"},
		{"example of no rule", "rules.json", `"decisions": ["hint-only"]`, `"decisions": []`,
			`rule "hint-is-a-suggestion" has no example`},
		{"example of two rules", "rules.json", `"decisions": ["hint-only"]`,
			`"decisions": ["hint-only", "unlisted-label"]`,
			"listed twice"},
		{"empty rule", "requests.json", `"rule": "Select a catalog product."`, `"rule": ""`, "are required"},
		{"real address", "decisions.json", `"address": "192.0.2.10"`, `"address": "198.18.0.10"`,
			"documentation address"},
		{"unknown product", "decisions.json", `"product_id": "apple-iphone-6"`, `"product_id": "apple-iphone-60"`,
			"apple-iphone-60"},
		{"time nothing was seen", "decisions.json", `{"state": "fresh", "observed_at": "2026-01-12T12:00:00Z"`,
			`{"state": "fresh", "observed_at": "2026-01-12T13:00:00Z"`, "differs from the rules"},
		{"stale called fresh", "decisions.json", `"state": "stale"`, `"state": "fresh"`, "differs from the rules"},
		{"assessed suggestion", "decisions.json", `"support": "not-assessed"`, `"support": "supported"`, "support"},
		{"conflict without a cause", "requests.json", `"current_decision_ids": ["d1"]`,
			`"current_decision_ids": ["d2"]`, "differs from the rules"},
		{"error without its envelope", "requests.json", `"error": "Conflict",`, "", "differs from the rules"},
		{"invented role", "requests.json", `"role": "operator"`, `"role": "owner"`, "only a session has a role"},
		{"role of an API key", "requests.json", `"credential": "api_key"`, `"credential": "api_key", "role": "admin"`,
			"only a session has a role"},
		{"another method", "requests.json", `"method": "POST"`, `"method": "DELETE"`, "is not part of the contract"},
		{"another path", "requests.json", `/identity/decisions"`, `/identities/decisions"`,
			"is not part of the contract"},
		{"port that cannot exist", "requests.json", `"port": 443`, `"port": 65536`, "software belongs to an endpoint"},
		{"address another host has", "decisions.json", `"type": "retire", "host": "media", "address": "192.0.2.10"`,
			`"type": "retire", "host": "media", "address": "192.0.2.11"`, "the host does not have"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := fstest.MapFS{}
			for _, name := range []string{"catalog.json", "rules.json", "decisions.json", "requests.json"} {
				data, err := fs.ReadFile(files, name)
				require.NoError(t, err)
				source[name] = &fstest.MapFile{Data: data}
			}
			before := string(source[test.file].Data)
			after := strings.Replace(before, test.old, test.replacement, 1)
			require.NotEqual(t, before, after, "the text to break is not in %s", test.file)
			source[test.file].Data = []byte(after)
			set, err := load(source)
			if err == nil {
				err = set.validate()
			}
			require.ErrorContains(t, err, test.want)
		})
	}
}

// TestValidateRejectsWrongAnswers changes one expected answer at a time to a
// plausible mistake.
func TestValidateRejectsWrongAnswers(t *testing.T) {
	text := func(s string) *string { return &s }
	tests := []struct {
		name, example string
		check         int
		change        func(*Check)
	}{
		{"another product than the choice", "operator-choice-over-fresh-hint", 0, func(c *Check) {
			c.Identity.Hardware.ProductID, c.Identity.Hardware.Label = text("apple-iphone-13"), text("iPhone 13")
		}},
		{"choice called observed", "operator-choice-over-fresh-hint", 0, func(c *Check) {
			c.Identity.Hardware.Source = text("observed")
		}},
		{"accepted hint", "hint-only", 0, func(c *Check) {
			hw := &c.Identity.Hardware
			hint := hw.Suggestions[0]
			hw.State, hw.Source, hw.ProductID, hw.Label = accepted, text("observed"), hint.ProductID, &hint.Label
			hw.Evidence, hw.Support = &hint.Evidence, "supported"
			hw.Suggestions, hw.SuggestionState = []Suggestion{}, "empty"
		}},
		{"rejection of another product", "rejection-hides-one-target", 0, func(c *Check) {
			c.Identity.Hardware.Rejected[0] = Rejection{text("apple-iphone-14"), "iPhone 14", "d1"}
		}},
		{"label of a choice", "merge-disputes-choices-forward", 0, func(c *Check) {
			c.Identity.Hardware.Choices[0].Label = text("iPhone 6")
		}},
		{"detection over a pin", "pinned-os-over-later-detection", 0, func(c *Check) {
			c.Identity.OS.ProductID, c.Identity.OS.Label = text("debian"), text("Debian")
		}},
		{"one of two conflicting signals", "conflicting-hardware-signals", 0, func(c *Check) {
			c.Identity.Hardware.SuggestionState = "empty"
		}},
		{"pin of the surviving host wins", "merge-disputes-os-pins-forward", 0, func(c *Check) {
			system := &c.Identity.OS
			system.State, system.Source, system.Choices = accepted, text(operator), []Choice{}
			system.ProductID, system.Label = text("ubuntu"), text("Ubuntu")
		}},
		{"assessed despite another version", "observation-contradicts-a-stated-version", 1, func(c *Check) {
			c.Identity.Software[0].Support = unknown
		}},
		{"observed version over a stated one", "observation-contradicts-a-stated-version", 1, func(c *Check) {
			c.Identity.Software[0].Version = text("1.41")
		}},
		{"version of a hint", "observation-completes-a-choice", 0, func(c *Check) {
			c.Identity.Software[0].Version = text("1.99")
		}},
		{"decision about a closed port", "software-decisions-follow-their-port", 1, func(c *Check) {
			c.Identity.Software = append(c.Identity.Software, SoftwareAnswer{Answer: Answer{
				State: "unidentified", Scope: Scope{endpointScope, "192.0.2.10", "tcp", 443, ""},
			}})
		}},
		{"choice on a closed port applies", "choice-on-a-closed-port", 0, func(c *Check) {
			c.Decisions[0].State = text(live)
		}},
		{"late older report opens a port", "choice-on-a-closed-port", 1, func(c *Check) {
			c.Decisions[0].State = text(live)
		}},
		{"unscanned port counts as closed", "software-decision-follows-its-host", 2, func(c *Check) {
			c.Decisions[0].State, c.Identity.Software = text(inactive), []SoftwareAnswer{}
		}},
		{"build of another version", "contradicting-observation-fills-nothing", 0, func(c *Check) {
			c.Identity.Software[0].Build = text("8100")
		}},
		{"review for an earlier observation", "contradicting-observation-fills-nothing", 0, func(c *Check) {
			c.Identity.Software[0].Support = needsReview
		}},
		{"details of a newer version", "contradicting-observation-fills-nothing", 2, func(c *Check) {
			c.Identity.Software[0].Edition, c.Identity.Software[0].Build = text("Pass"), text("9000")
		}},
		{"version of another OS family", "pinned-os-release-details", 1, func(c *Check) {
			c.Identity.OS.Version = text("20.04")
		}},
		{"assessed despite another OS version", "pinned-os-release-details", 2, func(c *Check) {
			c.Identity.OS.Support = unknown
		}},
		{"decision moved with its address", "address-reuse-then-merge-disputes-versions", 0, func(c *Check) {
			c.Decisions[0].State = text(live)
		}},
		{"suggestion during a hidden dispute", "merge-unknown-with-choice", 0, func(c *Check) {
			c.Identity.Hardware.SuggestionState = available
		}},
		{"evidence from a vacancy", "vacancy-reports-never-count", 1, func(c *Check) {
			c.Identity.Hardware.State = suggested
		}},
		{"closing during a vacancy", "vacancy-reports-never-count", 1, func(c *Check) {
			c.Decisions[0].State = text(inactive)
		}},
		{"evidence renewed by a private rule", "private-match-renews-nothing", 0, func(c *Check) {
			c.Identity.Hardware.Support = "supported"
		}},
		{"name of a private rule", "private-rule-only", 0, func(c *Check) {
			c.Identity.Hardware.Suggestions[0].Evidence.Source = "private-lab-rule-42"
		}},
		{"role of a saved product", "saved-product-is-no-role-evidence", 1, func(c *Check) { c.Role.Type = "phone" }},
		{"observed detail called stated", "merge-joins-partial-details", 0, func(c *Check) {
			c.Identity.Software[0].Stated = []string{"version"}
		}},
		{"undone decision called superseded", "merge-unknown-answers", 2, func(c *Check) {
			c.Decisions[2].State = text(superseded)
		}},
		{"floating address made ordinary", "merge-keeps-a-floating-address", 0, func(c *Check) {
			c.Identity.Hardware.State = suggested
		}},
		{"port state of an earlier period", "reacquired-address-starts-a-period", 0, func(c *Check) {
			c.Decisions[0].State = text(inactive)
		}},
		{"version of the higher observation ID", "same-os-with-two-versions", 0, func(c *Check) {
			c.Identity.OS.Version = text("22.04")
		}},
		{"role kept by another match", "unrelated-match-is-no-role-evidence", 0, func(c *Check) {
			c.Role.Type = "phone"
		}},
		{"return of a replaced report", "unmapped-report-replaces-a-mapped-one", 1, func(c *Check) {
			c.Identity.Hardware.State = suggested
		}},
		{"family over the name of an OS", "os-family-without-a-name", 1, func(c *Check) {
			c.Identity.OS.ProductID, c.Identity.OS.Label = nil, nil
		}},
		{"suggested OS family", "os-family-without-a-name", 2, func(c *Check) {
			c.Identity.OS.SuggestionState = available
		}},
		{"bare vendor", "reviewed-vendor-hint", 0, func(c *Check) { c.Host = "bare" }},
		{"missing service", "shared-printer-is-a-service", 0, func(c *Check) { c.MDNSServices = nil }},
		{"another role", "inferred-role-expires-with-its-signal", 0, func(c *Check) { c.Role.Type = "printer" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			set, err := Load()
			require.NoError(t, err)
			i := slices.IndexFunc(set.Cases, func(c Case) bool { return c.Name == test.example })
			require.GreaterOrEqual(t, i, 0)
			test.change(&set.Cases[i].Checks[test.check])
			assert.ErrorContains(t, set.validate(), test.example)
		})
	}
}

// TestValidateRejectsWrongRequests changes one request or response at a time.
func TestValidateRejectsWrongRequests(t *testing.T) {
	status := func(status int) func(*Request) { return func(r *Request) { r.Response.Status = status } }
	tests := []struct {
		name, example string
		change        func(*Request)
		want          string
	}{
		{"write of a reader", "readonly-write", status(http.StatusOK), "status is 200, want 403"},
		{"failure of a selection", "select-product", status(http.StatusInternalServerError), "status is 500, want 200"},
		{"conflict on a missing host", "missing-host", status(http.StatusConflict), "status is 409, want 404"},
		{"confirmed after a change", "confirm-changed-os", status(http.StatusOK), "status is 200, want 409"},
		{"confirmed in a conflict", "confirm-conflicting-os-newest", status(http.StatusOK), "status is 200, want 409"},
		{"missing decision ID as a failure", "select-product", func(r *Request) {
			r.NewDecisionID, r.Response.Status = "", http.StatusInternalServerError
		}, "needs an ID of its own"},
		{"refused method", "select-product", func(r *Request) {
			r.Method, r.Response.Status = http.MethodDelete, http.StatusMethodNotAllowed
		}, "is not part of the contract"},
		{"missing path", "select-product", func(r *Request) {
			r.Path, r.Response.Status = "/api/v1/hosts/{id}/decisions", http.StatusNotFound
		}, "is not part of the contract"},
		{"another text of the middleware", "no-credentials", func(r *Request) {
			r.Response.Body = bytes.Replace(r.Response.Body, []byte("Authentication required"),
				[]byte("Unauthorized"), 1)
		}, "differs from the rules"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r, set := findRequest(t, test.example)
			test.change(r)
			err := set.validateRequest(r)
			assert.ErrorContains(t, err, test.want)
		})
	}
}

func findRequest(t *testing.T, name string) (*Request, *Set) {
	t.Helper()
	set, err := Load()
	require.NoError(t, err)
	i := slices.IndexFunc(set.Requests, func(r Request) bool { return r.Name == name })
	require.GreaterOrEqual(t, i, 0)
	return &set.Requests[i], set
}

func TestHistoryPageBeyondTheEnd(t *testing.T) {
	r, set := findRequest(t, "decision-history-page")
	for _, page := range []int{4, math.MaxInt} {
		r.Query = fmt.Sprintf("page=%d&page_size=2", page)
		body, err := json.Marshal(HistoryBody{[]HistoryEntry{}, Pagination{page, 2, 5, 3}})
		require.NoError(t, err)
		r.Response.Body = body
		assert.NoError(t, set.validateRequest(r), page)
	}
}

// TestEveryExampleIsRequired removes one example or rule at a time.
func TestEveryExampleIsRequired(t *testing.T) {
	set, err := Load()
	require.NoError(t, err)
	require.NoError(t, set.validateNames())
	for i := range set.Cases {
		less := *set
		less.Cases = slices.Delete(slices.Clone(set.Cases), i, i+1)
		assert.ErrorContains(t, less.validateNames(), set.Cases[i].Name)
	}
	for i := range set.Requests {
		less := *set
		less.Requests = slices.Delete(slices.Clone(set.Requests), i, i+1)
		assert.ErrorContains(t, less.validateNames(), set.Requests[i].Name)
	}
	for i := range set.Rules {
		less := *set
		less.Rules = slices.Delete(slices.Clone(set.Rules), i, i+1)
		assert.ErrorContains(t, less.validateNames(), "belongs to no rule")
	}
}
