package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLimitRequestBody(t *testing.T) {
	type body struct {
		Name string `json:"name"`
	}
	const jsonOverhead = len(`{"name":""}`)

	tests := []struct {
		name    string
		limit   int64
		size    int
		wantErr string
	}{
		{"at the limit", 100, 100, ""},
		{"over the limit", 100, 101, "request body too large (max 100 bytes)"},
		{"limit above the default", DefaultMaxRequestBodySize + 1024, int(DefaultMaxRequestBodySize) + 1024, ""},
		{"0 is the default", 0, int(DefaultMaxRequestBodySize) + 1, "request body too large (max 10MB)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := `{"name":"` + strings.Repeat("a", tt.size-jsonOverhead) + `"}`
			parsers := map[string]func(*http.Request) error{
				"parseJSON": func(r *http.Request) error {
					var dest body
					return parseJSON(r, &dest)
				},
				"parseJSONWithFields": func(r *http.Request) error {
					var dest body
					_, err := parseJSONWithFields(r, &dest)
					return err
				},
			}
			for name, parse := range parsers {
				var err error
				handler := LimitRequestBody(tt.limit)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					err = parse(r)
				}))
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				handler.ServeHTTP(httptest.NewRecorder(), req)

				if tt.wantErr == "" {
					assert.NoError(t, err, name)
					continue
				}
				assert.ErrorIs(t, err, errRequestBodyTooLarge, name)
				assert.EqualError(t, err, tt.wantErr, name)
			}
		})
	}
}
