package gslb

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestAPIOverviewEndpoint(t *testing.T) {
	g := &GSLB{
		Records: make(map[string]map[string]*Record),
	}
	rec := &Record{
		Fqdn:           "test.example.com.",
		Mode:           "failover",
		Owner:          "owner",
		Description:    "desc",
		RecordTTL:      30,
		ScrapeInterval: "10s",
		ScrapeRetries:  2,
		ScrapeTimeout:  "5s",
	}
	backend := &Backend{
		Address:         "1.2.3.4",
		Port:            8080,
		Priority:        1,
		Enable:          true,
		Alive:           true,
		Description:     "backend-desc",
		Location:        "edge-eu",
		LastHealthcheck: time.Date(2025, 7, 21, 13, 3, 29, 0, time.UTC),
	}
	rec.Backends = []BackendInterface{backend}
	g.Records["test."] = map[string]*Record{rec.Fqdn: rec}

	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/overview")
	assert.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	var apiResp map[string][]map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&apiResp)
	assert.NoError(t, err)
	zoneRecords, ok := apiResp["test."]
	assert.True(t, ok, "zone 'test.' should be present in response")
	assert.Len(t, zoneRecords, 1)
	recResp := zoneRecords[0]
	assert.Equal(t, "test.example.com.", recResp["record"])
	assert.Equal(t, "healthy", recResp["status"])
	backends, ok := recResp["backends"].([]interface{})
	assert.True(t, ok)
	assert.Len(t, backends, 1)
	be := backends[0].(map[string]interface{})
	assert.Equal(t, "1.2.3.4", be["address"])
	assert.Equal(t, float64(8080), be["port"])
	assert.Equal(t, "healthy", be["alive"])
	assert.Equal(t, "2025-07-21T13:03:29Z", be["last_healthcheck"])
}

func TestAPIOverviewZoneEndpoint(t *testing.T) {
	g := &GSLB{
		Records: make(map[string]map[string]*Record),
	}
	rec1 := &Record{
		Fqdn: "webapp1.zone1.example.com.",
	}
	rec2 := &Record{
		Fqdn: "webapp2.zone2.example.com.",
	}
	g.Records["zone1.example.com."] = map[string]*Record{rec1.Fqdn: rec1}
	g.Records["zone2.example.com."] = map[string]*Record{rec2.Fqdn: rec2}

	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Test zone1
	resp, err := http.Get(ts.URL + "/api/overview/zone1.example.com.")
	assert.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	var records []map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&records)
	assert.NoError(t, err)
	assert.Len(t, records, 1)
	assert.Equal(t, "webapp1.zone1.example.com.", records[0]["record"])

	// Test zone2
	resp2, err := http.Get(ts.URL + "/api/overview/zone2.example.com.")
	assert.NoError(t, err)
	defer resp2.Body.Close()
	assert.Equal(t, 200, resp2.StatusCode)
	var records2 []map[string]interface{}
	err = json.NewDecoder(resp2.Body).Decode(&records2)
	assert.NoError(t, err)
	assert.Len(t, records2, 1)
	assert.Equal(t, "webapp2.zone2.example.com.", records2[0]["record"])

	// Test zone not found
	resp3, err := http.Get(ts.URL + "/api/overview/unknownzone.com.")
	assert.NoError(t, err)
	defer resp3.Body.Close()
	assert.Equal(t, 404, resp3.StatusCode)
	var errResp map[string]interface{}
	err = json.NewDecoder(resp3.Body).Decode(&errResp)
	assert.NoError(t, err)
	assert.Contains(t, errResp["error"], "Zone not found")
}

func TestAPIOverviewEndpoint_AssumeHealthy(t *testing.T) {
	g := &GSLB{
		Records: make(map[string]map[string]*Record),
	}
	rec := &Record{
		Fqdn: "assume.example.com.",
		Mode: "failover",
	}
	// Backend is not alive, but assume_healthy is true
	backend := &Backend{
		Address:         "4.3.2.1",
		Port:            443,
		Priority:        1,
		Enable:          true,
		Alive:           false,
		AssumeHealthy:   true,
		LastHealthcheck: time.Date(2026, 6, 17, 11, 0, 0, 0, time.UTC),
	}
	rec.Backends = []BackendInterface{backend}
	g.Records["example.com."] = map[string]*Record{rec.Fqdn: rec}

	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/overview/example.com.")
	assert.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	var records []map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&records)
	assert.NoError(t, err)
	assert.Len(t, records, 1)

	recResp := records[0]
	assert.Equal(t, "assume.example.com.", recResp["record"])
	assert.Equal(t, "healthy", recResp["status"])

	backends, ok := recResp["backends"].([]interface{})
	assert.True(t, ok)
	assert.Len(t, backends, 1)
	be := backends[0].(map[string]interface{})
	assert.Equal(t, "4.3.2.1", be["address"])
	assert.Equal(t, float64(443), be["port"])
	assert.Equal(t, "healthy", be["alive"])
}

func TestAPIDisableBackendsEndpoint(t *testing.T) {
	tempYaml := `records:
  test.example.com.:
    backends:
      - address: "1.2.3.4"
        enable: true
        location: "dc-eu"
      - address: "1.2.3.5"
        enable: true
        location: "dc-us"
      - address: "10.0.0.1"
        enable: true
        location: "dc-eu"
      - address: "172.16.0.99"
        enable: true
        location: "dc-eu"
`
	f, err := os.CreateTemp("", "gslb_test_*.yml")
	assert.NoError(t, err)
	defer os.Remove(f.Name())
	_, err = f.Write([]byte(tempYaml))
	assert.NoError(t, err)
	f.Close()

	g := &GSLB{
		Zones: map[string]string{"test": f.Name()},
	}
	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Désactivation par location
	resp, err := http.Post(ts.URL+"/api/backends/disable", "application/json", strings.NewReader(`{"location":"dc-eu"}`))
	assert.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	var body map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&body)
	assert.NoError(t, err)
	assert.True(t, body["success"].(bool))
	backends, ok := body["backends"]
	assert.True(t, ok, "backends field should be present")
	beList, isList := backends.([]interface{})
	assert.True(t, isList, "backends should be a list (even if empty)")
	assert.Len(t, beList, 3)
	expectedBackends := []map[string]string{
		{"record": "test.example.com.", "address": "1.2.3.4"},
		{"record": "test.example.com.", "address": "10.0.0.1"},
		{"record": "test.example.com.", "address": "172.16.0.99"},
	}
	for _, expected := range expectedBackends {
		found := false
		for _, actual := range beList {
			be := actual.(map[string]interface{})
			if be["record"] == expected["record"] && be["address"] == expected["address"] {
				found = true
				break
			}
		}
		assert.True(t, found, "Expected backend %+v not found in response", expected)
	}

	// Désactivation par préfixe d'IP
	_ = os.WriteFile(f.Name(), []byte(tempYaml), 0644) // reset file
	resp2, err := http.Post(ts.URL+"/api/backends/disable", "application/json", strings.NewReader(`{"address_prefix":"1.2.3."}`))
	assert.NoError(t, err)
	defer resp2.Body.Close()
	var body3 map[string]interface{}
	err = json.NewDecoder(resp2.Body).Decode(&body3)
	assert.NoError(t, err)
	assert.True(t, body3["success"].(bool))
	backends2, ok2 := body3["backends"]
	assert.True(t, ok2, "backends field should be present")
	beList2, isList2 := backends2.([]interface{})
	assert.True(t, isList2, "backends should be a list (even if empty)")
	assert.Len(t, beList2, 2)
	expectedBackends2 := []map[string]string{
		{"record": "test.example.com.", "address": "1.2.3.4"},
		{"record": "test.example.com.", "address": "1.2.3.5"},
	}
	for _, expected := range expectedBackends2 {
		found := false
		for _, actual := range beList2 {
			be := actual.(map[string]interface{})
			if be["record"] == expected["record"] && be["address"] == expected["address"] {
				found = true
				break
			}
		}
		assert.True(t, found, "Expected backend %+v not found in response", expected)
	}

	// Cas d'erreur : mauvais body
	resp3, err := http.Post(ts.URL+"/api/backends/disable", "application/json", strings.NewReader(`{}`))
	assert.NoError(t, err)
	defer resp3.Body.Close()
	assert.Equal(t, 400, resp3.StatusCode)

	// Cas d'erreur : mauvaise méthode
	req, _ := http.NewRequest("GET", ts.URL+"/api/backends/disable", nil)
	resp4, err := http.DefaultClient.Do(req)
	assert.NoError(t, err)
	defer resp4.Body.Close()
	assert.Equal(t, 405, resp4.StatusCode)
}

func TestAPIEnableBackendsEndpoint(t *testing.T) {
	// Prepare a temporary YAML file with various backends
	tempYaml := `records:
  test.example.com.:
    backends:
      - address: "1.2.3.4"
        enable: false
        location: "dc-eu"
      - address: "1.2.3.5"
        enable: false
        location: "dc-us"
      - address: "10.0.0.1"
        enable: false
        location: "dc-eu"
      - address: "172.16.0.99"
        enable: false
        location: "dc-eu"
`
	f, err := os.CreateTemp("", "gslb_test_*.yml")
	assert.NoError(t, err)
	defer os.Remove(f.Name())
	_, err = f.Write([]byte(tempYaml))
	assert.NoError(t, err)
	f.Close()

	g := &GSLB{
		Zones: map[string]string{"test": f.Name()},
	}
	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Enable by location
	resp, err := http.Post(ts.URL+"/api/backends/enable", "application/json", strings.NewReader(`{"location":"dc-eu"}`))
	assert.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	var body map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&body)
	assert.NoError(t, err)
	assert.True(t, body["success"].(bool))
	backends, ok := body["backends"]
	assert.True(t, ok, "backends field should be present")
	beList, isList := backends.([]interface{})
	assert.True(t, isList, "backends should be a list (even if empty)")
	assert.Len(t, beList, 3)
	expectedBackends := []map[string]string{
		{"record": "test.example.com.", "address": "1.2.3.4"},
		{"record": "test.example.com.", "address": "10.0.0.1"},
		{"record": "test.example.com.", "address": "172.16.0.99"},
	}
	for _, expected := range expectedBackends {
		found := false
		for _, actual := range beList {
			be := actual.(map[string]interface{})
			if be["record"] == expected["record"] && be["address"] == expected["address"] {
				found = true
				break
			}
		}
		assert.True(t, found, "Expected backend %+v not found in response", expected)
	}

	// Enable by IP prefix
	_ = os.WriteFile(f.Name(), []byte(tempYaml), 0644) // reset file
	resp2, err := http.Post(ts.URL+"/api/backends/enable", "application/json", strings.NewReader(`{"address_prefix":"1.2.3."}`))
	assert.NoError(t, err)
	defer resp2.Body.Close()
	var body3 map[string]interface{}
	err = json.NewDecoder(resp2.Body).Decode(&body3)
	assert.NoError(t, err)
	assert.True(t, body3["success"].(bool))
	backends2, ok2 := body3["backends"]
	assert.True(t, ok2, "backends field should be present")
	beList2, isList2 := backends2.([]interface{})
	assert.True(t, isList2, "backends should be a list (even if empty)")
	assert.Len(t, beList2, 2)
	expectedBackends2 := []map[string]string{
		{"record": "test.example.com.", "address": "1.2.3.4"},
		{"record": "test.example.com.", "address": "1.2.3.5"},
	}
	for _, expected := range expectedBackends2 {
		found := false
		for _, actual := range beList2 {
			be := actual.(map[string]interface{})
			if be["record"] == expected["record"] && be["address"] == expected["address"] {
				found = true
				break
			}
		}
		assert.True(t, found, "Expected backend %+v not found in response", expected)
	}

	// Error case: missing body
	resp3, err := http.Post(ts.URL+"/api/backends/enable", "application/json", strings.NewReader(`{}`))
	assert.NoError(t, err)
	defer resp3.Body.Close()
	assert.Equal(t, 400, resp3.StatusCode)

	// Error case: wrong method
	req, _ := http.NewRequest("GET", ts.URL+"/api/backends/enable", nil)
	resp4, err := http.DefaultClient.Do(req)
	assert.NoError(t, err)
	defer resp4.Body.Close()
	assert.Equal(t, 405, resp4.StatusCode)
}

func TestAPIBackendsAuthRequired(t *testing.T) {
	// Test that /api/backends/disable and /api/backends/enable require HTTP Basic Auth if configured
	tempYaml := `records:
  test.example.com.:
    backends:
      - address: "1.2.3.4"
        enable: true
        location: "dc-eu"
`
	f, err := os.CreateTemp("", "gslb_test_*.yml")
	assert.NoError(t, err)
	defer os.Remove(f.Name())
	_, err = f.Write([]byte(tempYaml))
	assert.NoError(t, err)
	f.Close()

	g := &GSLB{
		Zones:        map[string]string{"test": f.Name()},
		APIBasicUser: "admin",
		APIBasicPass: "secret",
	}
	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// No auth
	resp, err := http.Post(ts.URL+"/api/backends/disable", "application/json", strings.NewReader(`{"location":"dc-eu"}`))
	assert.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 401, resp.StatusCode)

	resp2, err := http.Post(ts.URL+"/api/backends/enable", "application/json", strings.NewReader(`{"location":"dc-eu"}`))
	assert.NoError(t, err)
	defer resp2.Body.Close()
	assert.Equal(t, 401, resp2.StatusCode)

	// Wrong auth
	req, _ := http.NewRequest("POST", ts.URL+"/api/backends/disable", strings.NewReader(`{"location":"dc-eu"}`))
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("bad:creds")))
	resp3, err := http.DefaultClient.Do(req)
	assert.NoError(t, err)
	defer resp3.Body.Close()
	assert.Equal(t, 401, resp3.StatusCode)

	req2, _ := http.NewRequest("POST", ts.URL+"/api/backends/enable", strings.NewReader(`{"location":"dc-eu"}`))
	req2.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("bad:creds")))
	resp4, err := http.DefaultClient.Do(req2)
	assert.NoError(t, err)
	defer resp4.Body.Close()
	assert.Equal(t, 401, resp4.StatusCode)

	// Correct auth
	req3, _ := http.NewRequest("POST", ts.URL+"/api/backends/disable", strings.NewReader(`{"location":"dc-eu"}`))
	req3.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("admin:secret")))
	resp5, err := http.DefaultClient.Do(req3)
	assert.NoError(t, err)
	defer resp5.Body.Close()
	assert.Equal(t, 200, resp5.StatusCode)

	req4, _ := http.NewRequest("POST", ts.URL+"/api/backends/enable", strings.NewReader(`{"location":"dc-eu"}`))
	req4.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("admin:secret")))
	resp6, err := http.DefaultClient.Do(req4)
	assert.NoError(t, err)
	defer resp6.Body.Close()
	assert.Equal(t, 200, resp6.StatusCode)
}

func TestAPIDisableBackendsByTags(t *testing.T) {
	tempYaml := `records:
  test.example.com.:
    backends:
      - address: "1.2.3.4"
        enable: true
        tags: ["prod", "ssd"]
      - address: "1.2.3.5"
        enable: true
        tags: ["test", "hdd"]
      - address: "10.0.0.1"
        enable: true
        tags: ["prod", "hdd"]
      - address: "172.16.0.99"
        enable: true
        tags: ["dev"]
`
	f, err := os.CreateTemp("", "gslb_test_tags_*.yml")
	assert.NoError(t, err)
	defer os.Remove(f.Name())
	_, err = f.Write([]byte(tempYaml))
	assert.NoError(t, err)
	f.Close()

	g := &GSLB{
		Zones: map[string]string{"test": f.Name()},
	}
	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Désactivation par tags
	resp, err := http.Post(ts.URL+"/api/backends/disable", "application/json", strings.NewReader(`{"tags":["prod","ssd"]}`))
	assert.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	var body map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&body)
	assert.NoError(t, err)
	assert.True(t, body["success"].(bool))
	backends, ok := body["backends"]
	assert.True(t, ok, "backends field should be present")
	beList, isList := backends.([]interface{})
	assert.True(t, isList, "backends should be a list (even if empty)")
	assert.Len(t, beList, 2)
	expectedBackends := []map[string]string{
		{"record": "test.example.com.", "address": "1.2.3.4"},
		{"record": "test.example.com.", "address": "10.0.0.1"},
	}
	for _, expected := range expectedBackends {
		found := false
		for _, actual := range beList {
			be := actual.(map[string]interface{})
			if be["record"] == expected["record"] && be["address"] == expected["address"] {
				found = true
				break
			}
		}
		assert.True(t, found, "Expected backend %+v not found in response", expected)
	}
}

// MockHealthCheckAPI always returns true and type "mock"
type MockHealthCheckAPI struct{}

func (m *MockHealthCheckAPI) PerformCheck(backend *Backend, fqdn string, maxRetries int) bool {
	return true
}
func (m *MockHealthCheckAPI) GetType() string                      { return "mock" }
func (m *MockHealthCheckAPI) Equals(other GenericHealthCheck) bool { return true }

func TestAPI_RemainingEdgeCases(t *testing.T) {
	g := &GSLB{
		Zones: map[string]string{
			"test": "/path/to/nonexistent/file.yml",
		},
	}
	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// 1. handleOverview with invalid method (POST instead of GET)
	resp, err := http.Post(ts.URL+"/api/overview", "application/json", nil)
	assert.NoError(t, err)
	assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
	resp.Body.Close()

	// 2. handleBulkSetBackendEnable with invalid JSON
	resp, err = http.Post(ts.URL+"/api/backends/enable", "application/json", strings.NewReader("invalid-json"))
	assert.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	var errResp map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&errResp)
	assert.Equal(t, "Invalid JSON", errResp["error"])
	resp.Body.Close()

	// 3. handleBulkSetBackendEnable with file error (nonexistent file path in Zones)
	resp, err = http.Post(ts.URL+"/api/backends/enable", "application/json", strings.NewReader(`{"location":"dc-eu"}`))
	assert.NoError(t, err)
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	resp.Body.Close()

	// 4. bulkSetBackendEnable with invalid YAML (file contains bad content)
	f, err := os.CreateTemp("", "bad_yaml_*.yml")
	assert.NoError(t, err)
	defer os.Remove(f.Name())
	_, _ = f.Write([]byte("{invalid-yaml"))
	f.Close()

	_, err = bulkSetBackendEnable(f.Name(), "dc-eu", "", nil, true)
	assert.Error(t, err)

	// 5. bulkSetBackendEnable with non-existent file
	_, err = bulkSetBackendEnable("/nonexistent/file.yml", "dc-eu", "", nil, true)
	assert.Error(t, err)

	// 6. bulkSetBackendEnable with missing/invalid records type
	f2, err := os.CreateTemp("", "missing_records_*.yml")
	assert.NoError(t, err)
	defer os.Remove(f2.Name())
	_, _ = f2.Write([]byte("records: 'not a map'"))
	f2.Close()

	modified, err := bulkSetBackendEnable(f2.Name(), "dc-eu", "", nil, true)
	assert.NoError(t, err)
	assert.Nil(t, modified)
}

func TestAPI_BulkSetBackendEnable_RaceCondition(t *testing.T) {
	tempYaml := `records:
  test.example.com.:
    backends:
      - address: "1.2.3.4"
        enable: false
        location: "dc-eu"
      - address: "1.2.3.5"
        enable: false
        location: "dc-us"
`
	f, err := os.CreateTemp("", "gslb_race_*.yml")
	assert.NoError(t, err)
	defer os.Remove(f.Name())
	_, _ = f.Write([]byte(tempYaml))
	f.Close()

	g := &GSLB{
		Zones: map[string]string{"test": f.Name()},
	}
	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	var wg sync.WaitGroup
	startChan := make(chan struct{})
	numReqs := 20
	wg.Add(numReqs)
	for i := 0; i < numReqs; i++ {
		location := "dc-eu"
		if i%2 == 0 {
			location = "dc-us"
		}
		go func(loc string) {
			defer wg.Done()
			<-startChan
			resp, err := http.Post(ts.URL+"/api/backends/enable", "application/json", strings.NewReader(`{"location":"`+loc+`"}`))
			if err == nil {
				resp.Body.Close()
			}
		}(location)
	}
	close(startChan)
	wg.Wait()

	data, err := os.ReadFile(f.Name())
	assert.NoError(t, err)
	var raw map[string]interface{}
	err = yaml.Unmarshal(data, &raw)
	assert.NoError(t, err)
	records := raw["records"].(map[string]interface{})
	rec := records["test.example.com."].(map[string]interface{})
	backends := rec["backends"].([]interface{})

	var euEnabled, usEnabled bool
	for _, be := range backends {
		beMap := be.(map[string]interface{})
		addr := beMap["address"].(string)
		enable := beMap["enable"].(bool)
		if addr == "1.2.3.4" {
			euEnabled = enable
		}
		if addr == "1.2.3.5" {
			usEnabled = enable
		}
	}

	assert.True(t, euEnabled, "dc-eu backend should be enabled")
	assert.True(t, usEnabled, "dc-us backend should be enabled")
}

func TestHandleExplain_HTTP(t *testing.T) {
	b1 := &Backend{Address: "10.0.0.1", Enable: true, Alive: true}
	rec := &Record{
		Fqdn:      "api.example.org.",
		Mode:      "ip-hash",
		RecordTTL: 30,
		Backends:  []BackendInterface{b1},
	}
	g := &GSLB{
		APIBasicUser: "admin",
		APIBasicPass: "secret",
		Records: map[string]map[string]*Record{
			"example.org.": {"api.example.org.": rec},
		},
	}
	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)

	t.Run("unauthorized", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/explain?fqdn=api.example.org.", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("method-not-allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/explain?fqdn=api.example.org.", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})

	t.Run("missing-fqdn", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/explain", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("invalid-ip", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/explain?fqdn=api.example.org.&client_ip=notanip", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("invalid-type", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/explain?fqdn=api.example.org.&type=MX", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("not-found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/explain?fqdn=missing.example.org.&client_ip=192.0.2.1", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("success", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/explain?fqdn=api.example.org.&client_ip=192.0.2.1&type=A", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)

		var out ExplainResult
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		assert.Equal(t, "api.example.org.", out.Query.Fqdn)
		assert.Equal(t, []string{"10.0.0.1"}, out.Result.Answers)
	})
}

func TestHandleEvents_AndExplainAt_HTTP(t *testing.T) {
	b1 := &Backend{Fqdn: "app.example.org.", Address: "10.0.0.1", Priority: 1, Enable: true, Alive: true}
	rec := &Record{Fqdn: "app.example.org.", Mode: "failover", RecordTTL: 30, Backends: []BackendInterface{b1}}
	g := &GSLB{
		APIBasicUser: "admin",
		APIBasicPass: "secret",
		Records:      map[string]map[string]*Record{"example.org.": {"app.example.org.": rec}},
	}
	g.RecordEvent(StateEvent{
		Timestamp: time.Now().UTC().Add(-2 * time.Minute),
		Type:      "health_change",
		Record:    "app.example.org.",
		Backend:   "10.0.0.1",
		From:      "unhealthy",
		To:        "healthy",
	})

	mux := http.NewServeMux()
	g.RegisterAPIHandlers(mux)

	t.Run("events-list", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/events?record=app.example.org.&since=10m&limit=10", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)

		var payload struct {
			Count  int          `json:"count"`
			Events []StateEvent `json:"events"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
		assert.Equal(t, 1, payload.Count)
		assert.Equal(t, "10.0.0.1", payload.Events[0].Backend)
	})

	t.Run("events-bad-limit", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/events?limit=-5", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("explain-relative-at", func(t *testing.T) {
		// 5m ago, 10.0.0.1 was unhealthy -> fail-open triggers
		req := httptest.NewRequest(http.MethodGet, "/api/explain?fqdn=app.example.org.&client_ip=192.0.2.1&at=-5m", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)

		var out ExplainResult
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		assert.True(t, out.Fallback.Triggered)
		assert.NotNil(t, out.Query.AsOf)
	})

	t.Run("explain-invalid-at", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/explain?fqdn=app.example.org.&at=notadate", nil)
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}
