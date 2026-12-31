package gslb

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleUI(t *testing.T) {
	g := &GSLB{
		APIUIEnable:  true,
		APIBasicUser: "admin",
		APIBasicPass: "secret",
	}
	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)

	t.Run("unauthorized", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ui", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("method-not-allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/ui", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})

	t.Run("serves-html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ui", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
		assert.Contains(t, w.Header().Get("Content-Security-Policy"), "default-src 'self'")
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
		assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
		assert.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
		assert.Contains(t, w.Body.String(), "CoreDNS-GSLB")
		assert.Contains(t, w.Body.String(), "/api/explain")
		assert.Contains(t, w.Body.String(), "/api/events")
	})

	t.Run("disabled-returns-404", func(t *testing.T) {
		gOff := &GSLB{APIUIEnable: false}
		muxOff := http.NewServeMux()
		gOff.RegisterAPIHandlers(muxOff)

		req := httptest.NewRequest(http.MethodGet, "/ui", nil)
		w := httptest.NewRecorder()
		muxOff.ServeHTTP(w, req)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}
