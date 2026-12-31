package gslb

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const statusHealthy = "healthy"
const statusUnhealthy = "unhealthy"

// checkBasicAuth checks HTTP Basic Auth if configured, returns true if authorized, false otherwise.
func (g *GSLB) checkBasicAuth(w http.ResponseWriter, r *http.Request) bool {
	if g.APIBasicUser != "" && g.APIBasicPass != "" {
		user, pass, ok := r.BasicAuth()
		if !ok || user != g.APIBasicUser || pass != g.APIBasicPass {
			w.Header().Set("WWW-Authenticate", `Basic realm="GSLB API"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "Unauthorized"})
			return false
		}
	}
	return true
}

// handleBulkSetBackendEnable returns a handler that enables or disables backends in bulk.
func (g *GSLB) handleBulkSetBackendEnable(enable bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !g.checkBasicAuth(w, r) {
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "Method not allowed. Only POST is supported."})
			return
		}
		var req struct {
			Location      string   `json:"location"`
			AddressPrefix string   `json:"address_prefix"`
			Tags          []string `json:"tags"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "Invalid JSON"})
			return
		}
		if req.Location == "" && req.AddressPrefix == "" && len(req.Tags) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "location, address_prefix, or tags required"})
			return
		}
		g.Mutex.Lock()
		defer g.Mutex.Unlock()

		var allModified []map[string]string
		for _, yamlFile := range g.Zones {
			modified, err := bulkSetBackendEnable(yamlFile, req.Location, req.AddressPrefix, req.Tags, enable)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			allModified = append(allModified, modified...)
		}
		resp := map[string]interface{}{
			"success":  true,
			"backends": allModified,
		}
		if resp["backends"] == nil {
			resp["backends"] = []map[string]string{}
		}
		json.NewEncoder(w).Encode(resp)
	}
}

// handleOverview returns a simplified overview of all records and their backends.
func (g *GSLB) handleOverview() http.HandlerFunc {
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
		g.Mutex.RLock()
		defer g.Mutex.RUnlock()

		zone := ""
		// Support /api/overview/{zone}
		if r.URL.Path != "/api/overview" {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/overview"), "/")
			if len(parts) > 1 && parts[1] != "" {
				zone = parts[1]
				if !strings.HasSuffix(zone, ".") {
					zone += "."
				}
			}
		}

		if zone != "" {
			recs, ok := g.Records[zone]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				json.NewEncoder(w).Encode(map[string]string{"error": "Zone not found"})
				return
			}
			var records []map[string]interface{}
			for _, rec := range recs {
				rec.mutex.RLock()
				atLeastOneBackendHealthy := false
				var backends []map[string]interface{}
				for _, be := range rec.Backends {
					b := be.(*Backend)
					b.mutex.RLock()
					aliveStr := statusUnhealthy
					if (b.Alive || b.AssumeHealthy) && b.Enable {
						aliveStr = statusHealthy
						atLeastOneBackendHealthy = true
					}
					beMap := map[string]interface{}{
						"address":          b.Address,
						"port":             b.Port,
						"alive":            aliveStr,
						"last_healthcheck": b.LastHealthcheck.Format(time.RFC3339),
					}
					b.mutex.RUnlock()
					backends = append(backends, beMap)
				}
				recMap := map[string]interface{}{
					"record": rec.Fqdn,
					"status": func() string {
						if atLeastOneBackendHealthy {
							return statusHealthy
						}
						return statusUnhealthy
					}(),
					"backends": backends,
				}
				records = append(records, recMap)
				rec.mutex.RUnlock()
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(records)
			return
		}

		// Default: return all zones
		resp := make(map[string][]map[string]interface{})
		for zone, recs := range g.Records {
			var records []map[string]interface{}
			for _, rec := range recs {
				rec.mutex.RLock()
				atLeastOneBackendHealthy := false
				var backends []map[string]interface{}
				for _, be := range rec.Backends {
					b := be.(*Backend)
					b.mutex.RLock()
					aliveStr := statusUnhealthy
					if (b.Alive || b.AssumeHealthy) && b.Enable {
						aliveStr = statusHealthy
						atLeastOneBackendHealthy = true
					}
					beMap := map[string]interface{}{
						"address":          b.Address,
						"port":             b.Port,
						"alive":            aliveStr,
						"last_healthcheck": b.LastHealthcheck.Format(time.RFC3339),
					}
					b.mutex.RUnlock()
					backends = append(backends, beMap)
				}
				recMap := map[string]interface{}{
					"record": rec.Fqdn,
					"status": func() string {
						if atLeastOneBackendHealthy {
							return statusHealthy
						}
						return statusUnhealthy
					}(),
					"backends": backends,
				}
				records = append(records, recMap)
				rec.mutex.RUnlock()
			}
			resp[zone] = records
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}
}

// RegisterAPIHandlers registers all API endpoints to the provided mux.
func (g *GSLB) RegisterAPIHandlers(mux *http.ServeMux) {
	// Handler for /api/overview
	mux.HandleFunc("/api/overview", g.handleOverview())
	mux.HandleFunc("/api/overview/", g.handleOverview())

	// Handler for dry-run routing explanation (GET /api/explain)
	mux.HandleFunc("/api/explain", g.handleExplain())
	// Handler for state transition events (GET /api/events)
	mux.HandleFunc("/api/events", g.handleEvents())
	// Handler for embedded operations UI (GET /ui)
	if g.APIUIEnable {
		mux.HandleFunc("/ui", g.handleUI())
		mux.HandleFunc("/ui/", g.handleUI())
	}

	// Handler for bulk disable (POST /api/backends/disable)
	mux.HandleFunc("/api/backends/disable", g.handleBulkSetBackendEnable(false))
	// Handler for bulk enable (POST /api/backends/enable)
	mux.HandleFunc("/api/backends/enable", g.handleBulkSetBackendEnable(true))
}

// handleExplain serves GET /api/explain?fqdn=...&client_ip=...&type=A&at=...
func (g *GSLB) handleExplain() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !g.checkBasicAuth(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "Method not allowed. Only GET is supported."})
			return
		}

		fqdn := strings.TrimSpace(r.URL.Query().Get("fqdn"))
		if fqdn == "" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "missing required query parameter: fqdn"})
			return
		}

		recordType, _, err := parseExplainRecordType(r.URL.Query().Get("type"))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}

		var clientIP net.IP
		if rawIP := strings.TrimSpace(r.URL.Query().Get("client_ip")); rawIP != "" {
			clientIP = net.ParseIP(rawIP)
			if clientIP == nil {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("invalid client_ip: %q", rawIP)})
				return
			}
		} else if host, _, splitErr := net.SplitHostPort(r.RemoteAddr); splitErr == nil {
			clientIP = net.ParseIP(host)
		} else {
			clientIP = net.ParseIP(r.RemoteAddr)
		}

		var at time.Time
		if rawAt := strings.TrimSpace(r.URL.Query().Get("at")); rawAt != "" {
			parsedAt, parseErr := parseExplainTime(rawAt, time.Now())
			if parseErr != nil {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": parseErr.Error()})
				return
			}
			at = parsedAt
		}

		result, err := g.ExplainAt(fqdn, recordType, clientIP, at)
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}

		json.NewEncoder(w).Encode(result)
	}
}

// handleEvents serves GET /api/events?record=...&since=1h&limit=100.
func (g *GSLB) handleEvents() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !g.checkBasicAuth(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "Method not allowed. Only GET is supported."})
			return
		}

		recordFilter := r.URL.Query().Get("record")
		var since time.Time
		if rawSince := strings.TrimSpace(r.URL.Query().Get("since")); rawSince != "" {
			ts, err := parseExplainTime(rawSince, time.Now())
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			since = ts
		}

		limit := 100
		if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
			n, err := strconv.Atoi(rawLimit)
			if err != nil || n < 0 {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("invalid limit: %q", rawLimit)})
				return
			}
			limit = n
		}

		events := g.GetEvents(recordFilter, since, limit)
		json.NewEncoder(w).Encode(map[string]any{
			"count":  len(events),
			"events": events,
		})
	}
}

// bulkSetBackendEnable sets enable=true or false for all backends matching location or addressPrefix in the YAML config file.
// Returns the number of backends modified and any error.
func bulkSetBackendEnable(yamlFile, location, addressPrefix string, tags []string, enable bool) ([]map[string]string, error) {
	data, err := os.ReadFile(yamlFile)
	if err != nil {
		return nil, err
	}
	var raw map[string]interface{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	records, ok := raw["records"].(map[string]interface{})
	if !ok {
		return nil, err
	}
	var modified []map[string]string
	for fqdn, rec := range records {
		recMap, ok := rec.(map[string]interface{})
		if !ok {
			continue
		}
		backends, ok := recMap["backends"].([]interface{})
		if !ok {
			continue
		}
		for _, be := range backends {
			beMap, ok := be.(map[string]interface{})
			if !ok {
				continue
			}
			addr, _ := beMap["address"].(string)
			loc, _ := beMap["location"].(string)
			tagsIface := beMap["tags"]
			var beTags []string
			if tagsIface != nil {
				switch v := tagsIface.(type) {
				case []interface{}:
					for _, tag := range v {
						if s, ok := tag.(string); ok {
							beTags = append(beTags, s)
						}
					}
				case []string:
					beTags = v
				}
			}
			match := false
			if location != "" && loc == location {
				match = true
			}
			if addressPrefix != "" && strings.HasPrefix(addr, addressPrefix) {
				match = true
			}
			if len(tags) > 0 && len(beTags) > 0 {
				for _, t := range tags {
					for _, btag := range beTags {
						if t == btag {
							match = true
							break
						}
					}
					if match {
						break
					}
				}
			}
			if match {
				beMap["enable"] = enable
				modified = append(modified, map[string]string{
					"record":  fqdn,
					"address": addr,
				})
			}
		}
		recMap["backends"] = backends
	}

	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)

	if err := encoder.Encode(raw); err != nil {
		return nil, err
	}
	encoder.Close()

	if err := os.WriteFile(yamlFile, buf.Bytes(), 0644); err != nil {
		return nil, err
	}
	return modified, nil
}
