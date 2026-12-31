package gslb

import (
	_ "embed"
	"encoding/json"
	"net/http"
)

//go:embed ui.html
var embeddedUIHTML []byte

// handleUI serves the embedded single-file operations dashboard at GET /ui.
func (g *GSLB) handleUI() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !g.checkBasicAuth(w, r) {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "Method not allowed. Only GET is supported."})
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(embeddedUIHTML)
	}
}
