package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

type mockReporter func(services.ContributionRequest) (services.ContributionReport, error)

func (f mockReporter) Report(_ context.Context, r services.ContributionRequest) (services.ContributionReport, error) {
	return f(r)
}

func TestPreviewContribution(t *testing.T) {
	const host = "0f281805-d158-425c-adda-0189b3490252"
	const valid = `{"host_id":"` + host + `","manufacturer":"Acme","product":"Echo","confirmed_public_identity":true}`
	const secret = "kitchen-private"
	var calls int
	var failure error
	service := mockReporter(func(r services.ContributionRequest) (services.ContributionReport, error) {
		calls++
		require.Equal(t, host, r.Target.String())
		require.Equal(t, "Acme", r.Manufacturer)
		require.Equal(t, "Echo", r.Product)
		require.True(t, r.ConfirmedPublicIdentity)
		return services.ContributionReport{Decision: products.ContributionKeepLocal, Reason: "generic",
			MissingEvidence: "title", Privacy: "no files"}, failure
	})
	router := mux.NewRouter()
	router.HandleFunc("/", PreviewContribution(service, true)).Methods(http.MethodPost)
	post := func(body string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		require.Equal(t, status, w.Code)
		require.NotContains(t, w.Body.String(), secret)
		require.NotContains(t, w.Body.String(), host)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		require.NotContains(t, raw, "export")
		return raw
	}
	for _, bad := range []string{"{", valid + "{}", strings.ReplaceAll(valid, host, secret),
		strings.ReplaceAll(valid, "true", "false"), strings.ReplaceAll(valid, `,"confirmed_public_identity":true`, ""),
		strings.ReplaceAll(valid, "Acme", ""), strings.TrimSuffix(valid, "}") + `,"patch":"kitchen-private"}`} {
		post(bad, http.StatusBadRequest)
	}
	require.Zero(t, calls)
	raw := post(valid, http.StatusOK)
	require.Equal(t, "keep-local", raw["decision"])
	require.Equal(t, "generic", raw["reason"])
	require.Equal(t, "title", raw["missing_evidence"])
	require.Equal(t, "no files", raw["privacy"])
	failure = errors.New(secret)
	post(valid, http.StatusInternalServerError)
	require.Equal(t, 2, calls)
}
