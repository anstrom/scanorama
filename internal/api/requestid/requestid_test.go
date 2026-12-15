package requestid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestFromContext(t *testing.T) {
	assert.Equal(t, Unknown, FromContext(context.Background()))
	assert.Equal(t, Unknown, FromContext(NewContext(context.Background(), "")))
	assert.Equal(t, "abc-123", FromContext(NewContext(context.Background(), "abc-123")))
}

// serve runs Middleware with the given X-Request-ID header (none when empty)
// and returns the ID the handler saw and the response header.
func serve(t *testing.T, header string) (seen, echoed string) {
	t.Helper()
	h := Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = FromContext(r.Context())
	}))
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	if header != "" {
		req.Header.Set(Header, header)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return seen, w.Header().Get(Header)
}

func TestMiddleware_KeepsWellFormedClientID(t *testing.T) {
	for _, id := range []string{"abc", "req-42_x.y:z", strings.Repeat("a", maxLength)} {
		seen, echoed := serve(t, id)
		assert.Equal(t, id, seen)
		assert.Equal(t, id, echoed)
	}
}

func TestMiddleware_GeneratesIDWhenMissingOrMalformed(t *testing.T) {
	for _, header := range []string{"", "has space", "line\nbreak", "<script>", strings.Repeat("a", maxLength+1)} {
		seen, echoed := serve(t, header)
		_, err := uuid.Parse(seen)
		assert.NoError(t, err, "header %q: want a generated UUID, got %q", header, seen)
		assert.Equal(t, seen, echoed)
	}
}

func TestMiddleware_GeneratesDistinctIDs(t *testing.T) {
	first, _ := serve(t, "")
	second, _ := serve(t, "")
	assert.NotEqual(t, first, second)
}
