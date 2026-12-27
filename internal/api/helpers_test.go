package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServerHelperMethods(t *testing.T) {
	cfg := createTestConfig()
	server, err := New(cfg, nil)
	require.NoError(t, err)

	t.Run("WriteJSON writes correct JSON response", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/test", http.NoBody)
		rec := httptest.NewRecorder()

		data := map[string]interface{}{
			"message": "test",
			"value":   42,
		}

		server.WriteJSON(rec, req, http.StatusOK, data)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

		var response map[string]interface{}
		err := json.Unmarshal(rec.Body.Bytes(), &response)
		require.NoError(t, err)
		assert.Equal(t, "test", response["message"])
		assert.Equal(t, float64(42), response["value"]) // JSON numbers are float64
	})

	t.Run("WriteJSON answers 500 when the data cannot be encoded", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/test", http.NoBody)
		rec := httptest.NewRecorder()

		server.WriteJSON(rec, req, http.StatusOK, make(chan int))

		assert.Equal(t, http.StatusInternalServerError, rec.Code)

		var raw map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
		assert.Equal(t, "Internal Server Error", raw["error"])
		assert.Equal(t, "the response could not be encoded", raw["message"])
	})
}

func TestErrorHandling(t *testing.T) {
	cfg := createTestConfig()
	server, err := New(cfg, nil)
	require.NoError(t, err)

	t.Run("writeError creates proper error response", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/test", http.NoBody)
		rec := httptest.NewRecorder()

		testErr := fmt.Errorf("test error message")
		server.writeError(rec, req, http.StatusBadRequest, testErr)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

		var raw map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))

		assert.Equal(t, "Bad Request", raw["error"])
		assert.Equal(t, "test error message", raw["message"])
		assert.NotEmpty(t, raw["timestamp"])
	})
}

func BenchmarkServerOperations(b *testing.B) {
	cfg := createTestConfig()
	server, err := New(cfg, nil)
	require.NoError(b, err)

	b.Run("WriteJSON", func(b *testing.B) {
		data := map[string]interface{}{
			"message": "benchmark test",
			"value":   42,
			"items":   []string{"a", "b", "c"},
		}

		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest("GET", "/test", http.NoBody)
			rec := httptest.NewRecorder()
			server.WriteJSON(rec, req, http.StatusOK, data)
		}
	})
}
