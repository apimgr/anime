package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/anime/src/common/i18n"
)

func TestHandleRandomQuote(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/random", nil)
	rec := httptest.NewRecorder()
	s.handleRandomQuote(rec, req)

	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("expected JSON content type, got %q", rec.Header().Get("Content-Type"))
	}

	var body map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	data, ok := body["data"].(map[string]interface{})
	if !ok || data["anime"] != "Naruto" {
		t.Errorf("expected wrapped Naruto quote, got %#v", body)
	}
}

func TestOverlayHealthUsesConfiguredEnabledStateBeforeManagersStart(t *testing.T) {
	s := newTestServer(t)
	s.cfg.Tor.Enabled = true
	s.cfg.I2P.Enabled = true
	torEnabled, _, _, _, i2pStatus := s.overlayHealth()
	if !torEnabled || !i2pStatus.Enabled {
		t.Fatalf("configured overlays should report enabled before managers start: tor=%t i2p=%t", torEnabled, i2pStatus.Enabled)
	}
	s.cfg.Tor.Enabled = false
	s.cfg.I2P.Enabled = false
	torEnabled, _, _, _, i2pStatus = s.overlayHealth()
	if torEnabled || i2pStatus.Enabled {
		t.Fatalf("disabled overlay configuration should be reflected: tor=%t i2p=%t", torEnabled, i2pStatus.Enabled)
	}
}

func TestHandleAllQuotes(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/quotes", nil)
	rec := httptest.NewRecorder()
	s.handleAllQuotes(rec, req)

	var body struct {
		Data []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if len(body.Data) != 1 {
		t.Fatalf("expected 1 quote, got %d", len(body.Data))
	}
}

func TestHandleHealth(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/server/healthz", nil)
	rec := httptest.NewRecorder()
	s.handleHealth(rec, req)

	var body map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body["status"] != "healthy" && body["status"] != "degraded" && body["status"] != "unhealthy" {
		t.Errorf("expected a valid health status, got %v", body["status"])
	}
	if _, wrapped := body["data"]; wrapped {
		t.Fatalf("health response must be bare JSON, got %#v", body)
	}
	if body["project"].(map[string]interface{})["name"] != s.cfg.Server.Branding.Title {
		t.Errorf("expected project identification, got %#v", body["project"])
	}
	if timestamp, ok := body["timestamp"].(string); !ok {
		t.Fatalf("health timestamp type = %T", body["timestamp"])
	} else if parsed, err := time.Parse(time.RFC3339, timestamp); err != nil || parsed.Nanosecond() != 0 {
		t.Fatalf("health timestamp must be whole-second RFC3339 UTC, got %q (error %v)", timestamp, err)
	}
}

func TestHealthEndpointsUseCachedCoreChecks(t *testing.T) {
	s := newTestServer(t)
	s.cfg.Tor.Expose = true
	s.cfg.I2P.Expose = true
	s.healthMu.Lock()
	s.health = coreHealthChecks{
		database: "error", cache: "error", disk: "ok", scheduler: "ok",
		datasets: map[string]string{"data_quotes": "ok"}, datasetOrder: []string{"data_quotes"}, criticalHealthy: true,
		timestamp: time.Now().UTC(), uptime: "1m", mode: "production",
		torEnabled: true, torRunning: true, torState: "running", torStatus: "healthy", torHostname: "health-test.onion",
		i2pEnabled: true, i2pRunning: true, i2pStatus: "healthy", i2pState: "running", i2pHostname: "health-test.b32.i2p", i2pProvider: "i2pd",
		updated: time.Now(),
	}
	s.healthMu.Unlock()

	apiResponse := httptest.NewRecorder()
	s.handleHealth(apiResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil))
	if apiResponse.Code != http.StatusServiceUnavailable || !strings.Contains(apiResponse.Body.String(), `"database": "error"`) {
		t.Fatalf("API health did not use cached database status: status=%d body=%s", apiResponse.Code, apiResponse.Body.String())
	}

	textResponse := httptest.NewRecorder()
	s.handleHealthText(textResponse, httptest.NewRequest(http.MethodGet, "/server/healthz", nil))
	for _, required := range []string{"checks.database: error", "checks.cache: error", "features.tor: healthy health-test.onion state=running", "features.i2p: healthy health-test.b32.i2p provider=i2pd state=running"} {
		if !strings.Contains(textResponse.Body.String(), required) {
			t.Errorf("text health is missing %q: %s", required, textResponse.Body.String())
		}
	}

	frontendText := httptest.NewRecorder()
	frontendTextRequest := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
	frontendTextRequest.Header.Set("Accept", "text/plain")
	s.handleHealthz(frontendText, frontendTextRequest)
	for _, required := range []string{"Status:", "Features", "Tor:", "healthy - health-test.onion", "I2P:", "Statistics", "Database:"} {
		if !strings.Contains(frontendText.Body.String(), required) {
			t.Errorf("frontend health text is missing %q: %s", required, frontendText.Body.String())
		}
	}
	if frontendText.Header().Get("Content-Type") != "text/plain; charset=utf-8" || strings.Contains(frontendText.Body.String(), "features.tor.status:") {
		t.Errorf("frontend health text used the machine format: headers=%v body=%s", frontendText.Header(), frontendText.Body.String())
	}

	htmlResponse := httptest.NewRecorder()
	s.handleHealthz(htmlResponse, httptest.NewRequest(http.MethodGet, "/server/healthz", nil))
	for _, contract := range []string{"Component Status", "status-banner", "table-wrapper", "data-table", "info-list stats-grid", `id="health-refresh-control"`, "health-test.onion", "health-test.b32.i2p", "Healthy"} {
		if !strings.Contains(htmlResponse.Body.String(), contract) {
			t.Errorf("HTML health response is missing %q: %s", contract, htmlResponse.Body.String())
		}
	}
	if strings.Contains(htmlResponse.Body.String(), `class="auto-refresh"`) {
		t.Fatal("HTML health rendered the JavaScript-only countdown without JavaScript")
	}
	if htmlResponse.Code != http.StatusServiceUnavailable {
		t.Fatalf("HTML health did not use cached core checks: status=%d body=%s", htmlResponse.Code, htmlResponse.Body.String())
	}

	jsonResponse := httptest.NewRecorder()
	jsonRequest := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
	jsonRequest.Header.Set("Accept", "application/json")
	s.handleHealthz(jsonResponse, jsonRequest)
	if jsonResponse.Header().Get("Content-Type") != "application/json; charset=utf-8" || !strings.Contains(jsonResponse.Body.String(), `"data_quotes": "ok"`) || strings.Contains(jsonResponse.Body.String(), `"blocklists"`) || !strings.Contains(jsonResponse.Body.String(), "health-test.onion") {
		t.Fatalf("frontend JSON health did not use the API response contract: status=%d headers=%v body=%s", jsonResponse.Code, jsonResponse.Header(), jsonResponse.Body.String())
	}
	checksStart := strings.Index(jsonResponse.Body.String(), `"checks": {`)
	if checksStart < 0 {
		t.Fatalf("health JSON is missing checks: %s", jsonResponse.Body.String())
	}
	checksBody := jsonResponse.Body.String()[checksStart:]
	databaseIndex := strings.Index(checksBody, `"database"`)
	quotesIndex := strings.Index(checksBody, `"data_quotes"`)
	if databaseIndex < 0 || quotesIndex <= databaseIndex {
		t.Fatalf("health JSON checks do not preserve registry order: %s", jsonResponse.Body.String())
	}
	apiParityResponse := httptest.NewRecorder()
	s.handleHealth(apiParityResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil))
	if jsonResponse.Code != apiParityResponse.Code || jsonResponse.Body.String() != apiParityResponse.Body.String() {
		t.Fatalf("frontend JSON health differs from API snapshot: frontend=%s api=%s", jsonResponse.Body.String(), apiParityResponse.Body.String())
	}
}

func TestHealthMaintenanceDegradedReasonsCurlAndLocales(t *testing.T) {
	s := newTestServer(t)
	s.SetDegradedReasons([]string{"server_token_invalid"})

	jsonResponse := httptest.NewRecorder()
	s.handleHealth(jsonResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil))
	var jsonBody map[string]interface{}
	if err := json.Unmarshal(jsonResponse.Body.Bytes(), &jsonBody); err != nil {
		t.Fatal(err)
	}
	if jsonBody["status"] != "degraded" || !reflect.DeepEqual(jsonBody["degraded_reasons"], []interface{}{"server_token_invalid"}) {
		t.Fatalf("JSON degraded state = %#v", jsonBody)
	}

	textResponse := httptest.NewRecorder()
	s.handleHealthText(textResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz.txt", nil))
	if !strings.Contains(textResponse.Body.String(), "degraded_reasons: server_token_invalid") {
		t.Fatalf("API text omitted degraded reasons: %s", textResponse.Body.String())
	}

	s.SetDegradedReasons(nil)
	s.SetRestartRequired([]string{"server.port"})
	restartResponse := httptest.NewRecorder()
	s.handleHealth(restartResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil))
	if restartResponse.Code != http.StatusOK || !strings.Contains(restartResponse.Body.String(), `"status": "degraded"`) || !strings.Contains(restartResponse.Body.String(), `"pending_restart": true`) || !strings.Contains(restartResponse.Body.String(), `"restart_reason"`) || !strings.Contains(restartResponse.Body.String(), `"server.port"`) {
		t.Fatalf("pending restart response status=%d body=%s", restartResponse.Code, restartResponse.Body.String())
	}
	restartPage := httptest.NewRecorder()
	s.handleHealthz(restartPage, httptest.NewRequest(http.MethodGet, "/server/healthz", nil))
	if restartPage.Code != http.StatusOK || !strings.Contains(restartPage.Body.String(), "server.port") {
		t.Fatalf("pending restart page status=%d body=%s", restartPage.Code, restartPage.Body.String())
	}
	s.SetRestartRequired(nil)
	s.SetDegradedReasons([]string{"server_token_invalid"})

	for _, language := range []string{"ar", "de", "en", "es", "fr", "it"} {
		request := httptest.NewRequest(http.MethodGet, "/server/healthz?lang="+language, nil)
		response := httptest.NewRecorder()
		s.handleHealthz(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), i18n.Translate(language, "health.degraded_reasons_title")) {
			t.Errorf("%s health page status=%d omitted localized degraded section", language, response.Code)
		}
	}

	s.SetMaintenanceDetails("database_connection", time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC), healthSelfHealing{Enabled: true, Attempts: 3})
	maintenanceResponse := httptest.NewRecorder()
	s.handleHealth(maintenanceResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil))
	if maintenanceResponse.Code != http.StatusServiceUnavailable || !strings.Contains(maintenanceResponse.Body.String(), `"reason": "database_connection"`) || !strings.Contains(maintenanceResponse.Body.String(), `"last_attempt": null`) || !strings.Contains(maintenanceResponse.Body.String(), `"next_attempt": null`) {
		t.Fatalf("maintenance health response status=%d body=%s", maintenanceResponse.Code, maintenanceResponse.Body.String())
	}
	writeResponse := httptest.NewRecorder()
	writeRequest := httptest.NewRequest(http.MethodPost, "/api/v1/quotes", nil)
	writeRequest.Header.Set("Accept", "application/json")
	s.maintenanceMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("maintenance allowed a write request") })).ServeHTTP(writeResponse, writeRequest)
	if writeResponse.Code != http.StatusServiceUnavailable || writeResponse.Header().Get("Retry-After") == "" || writeResponse.Header().Get("X-Maintenance-Reason") != "database_connection" || !strings.Contains(writeResponse.Body.String(), `"error":"MAINTENANCE"`) {
		t.Fatalf("maintenance write response status=%d headers=%v body=%s", writeResponse.Code, writeResponse.Header(), writeResponse.Body.String())
	}

	curlRequest := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
	curlRequest.Header.Set("User-Agent", "curl/8.0")
	curlResponse := httptest.NewRecorder()
	s.handleHealthz(curlResponse, curlRequest)
	if curlResponse.Code != http.StatusServiceUnavailable || !strings.Contains(curlResponse.Body.String(), "Attempts: 3") {
		t.Fatalf("curl maintenance response status=%d body=%s", curlResponse.Code, curlResponse.Body.String())
	}

	s.SetShuttingDown()
	shutdownResponse := httptest.NewRecorder()
	s.handleHealth(shutdownResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil))
	if shutdownResponse.Code != http.StatusServiceUnavailable || !strings.Contains(shutdownResponse.Body.String(), `"status": "shutting_down"`) {
		t.Fatalf("shutdown response status=%d body=%s", shutdownResponse.Code, shutdownResponse.Body.String())
	}
}

func TestCachedHealthHidesOverlayHostnamesWhenNotExposed(t *testing.T) {
	s := newTestServer(t)
	s.healthMu.Lock()
	s.health = coreHealthChecks{
		torEnabled: true, torRunning: true, torState: "running", torStatus: "healthy", torHostname: "hidden-test.onion",
		i2pEnabled: true, i2pRunning: true, i2pState: "running", i2pStatus: "healthy", i2pHostname: "hidden-test.b32.i2p",
		updated: time.Now(),
	}
	s.healthMu.Unlock()
	checks := s.cachedCoreHealth()
	if checks.torHostname != "" || checks.i2pHostname != "" {
		t.Fatalf("cached health exposed overlay hostnames while exposure is off: Tor=%q I2P=%q", checks.torHostname, checks.i2pHostname)
	}
}

func TestPublicGeoIPIPExcludesInternalAddresses(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "::1", "fe80::1"} {
		if publicGeoIPIP(net.ParseIP(address)) {
			t.Errorf("internal address %q was eligible for GeoIP policy", address)
		}
	}
	if !publicGeoIPIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("public IPv4 address was not eligible for GeoIP policy")
	}
}

func TestTorBehaviorIsIndependentFromGeoIPLookupIP(t *testing.T) {
	if !shouldBlockTorRequest(true, "block") {
		t.Fatal("explicit Tor block policy was skipped for a Tor request")
	}
	if shouldBlockTorRequest(false, "block") {
		t.Fatal("Tor block policy affected a clearnet request")
	}
	if publicGeoIPIP(net.ParseIP("192.168.1.2")) {
		t.Fatal("private address unexpectedly became eligible for GeoIP lookup")
	}
}

func TestNormalizedTorHealthStatus(t *testing.T) {
	for _, test := range []struct {
		name    string
		enabled bool
		running bool
		state   string
		want    string
	}{
		{"disabled", false, false, "disabled", "disabled"},
		{"missing provider", false, false, "no_provider", "disabled"},
		{"starting", true, false, "starting", "starting"},
		{"building", true, false, "building", "starting"},
		{"running", true, true, "running", "healthy"},
		{"failed", true, false, "error", "unavailable"},
	} {
		if got := normalizedTorStatus(test.enabled, test.running, test.state); got != test.want {
			t.Errorf("normalizedTorStatus(%s) = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestNormalizedTorHealthState(t *testing.T) {
	for raw, want := range map[string]string{
		"disabled": "disabled", "starting": "starting", "healthy": "running",
		"unavailable": "error", "unexpected": "error",
	} {
		if got := normalizedTorState(raw); got != want {
			t.Errorf("normalizedTorState(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestEnrichmentHealthStatusFailsOpen(t *testing.T) {
	for input, expected := range map[string]string{"healthy": "ok", "ok": "ok", "degraded": "degraded", "error": "degraded", "missing": "degraded"} {
		if actual := enrichmentHealthStatus(input); actual != expected {
			t.Errorf("enrichmentHealthStatus(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestHandleStats(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/stats", nil)
	rec := httptest.NewRecorder()
	s.handleStats(rec, req)

	var body map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	data, ok := body["data"].(map[string]interface{})
	if !ok || data["theme"] != "dark" {
		t.Errorf("expected wrapped dark theme data, got %#v", body)
	}
}

func TestHandleHome(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("expected 200, got %d, body: %s", rec.Code, rec.Body.String())
	}
	for _, required := range []string{`class="site-main page-home"`, `class="page-title">Discover anime quotes`, `homepage-section-explore`, `homepage-item-explore-random`, `class="code-lang">bash`, `curl ` + requestOrigin(req) + `/api/v1/random`} {
		if !strings.Contains(rec.Body.String(), required) {
			t.Errorf("homepage HTML is missing %q", required)
		}
	}
}

func TestHomepageAPIContract(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/homepage", nil)
	req.Header.Set("Accept-Language", "es")
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200, got %d, body: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		OK   bool                   `json:"ok"`
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode homepage response: %v", err)
	}
	if !body.OK || len(body.Data) != 7 {
		t.Fatalf("expected success envelope with exactly seven fields, got %#v", body)
	}
	if body.Data["title"] != "Descubre citas de anime" {
		t.Errorf("homepage title did not use the request locale: %#v", body.Data["title"])
	}
	if _, exists := body.Data["badge"]; !exists {
		t.Error("homepage response omitted the badge field")
	}
	if _, exists := body.Data["lead_component"]; !exists {
		t.Error("homepage response omitted the lead_component field")
	}
}

func TestHomepageJSONNegotiationMatchesAPIContract(t *testing.T) {
	s := newTestServer(t)
	rootRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	rootRequest.Header.Set("Accept", "application/json")
	rootResponse := httptest.NewRecorder()
	s.router.ServeHTTP(rootResponse, rootRequest)
	if rootResponse.Code != http.StatusOK || !strings.HasPrefix(rootResponse.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("homepage JSON negotiation returned status=%d content-type=%q", rootResponse.Code, rootResponse.Header().Get("Content-Type"))
	}
	apiRequest := httptest.NewRequest(http.MethodGet, "/api/v1/homepage", nil)
	apiResponse := httptest.NewRecorder()
	s.router.ServeHTTP(apiResponse, apiRequest)
	var rootBody, apiBody struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rootResponse.Body.Bytes(), &rootBody); err != nil {
		t.Fatalf("decode homepage JSON response: %v", err)
	}
	if err := json.Unmarshal(apiResponse.Body.Bytes(), &apiBody); err != nil {
		t.Fatalf("decode homepage API response: %v", err)
	}
	if !rootBody.OK || !apiBody.OK || string(rootBody.Data) != string(apiBody.Data) {
		t.Fatalf("homepage JSON data did not match its API route: root=%s api=%s", rootBody.Data, apiBody.Data)
	}
}

func TestHomepageURLValidation(t *testing.T) {
	for _, test := range []struct {
		value string
		valid bool
	}{
		{value: "/quotes", valid: true},
		{value: "https://quotes.example/guide", valid: true},
		{value: "http://quotes.example/guide"},
		{value: "//quotes.example/guide"},
		{value: "/\\quotes.example/guide"},
		{value: "javascript:alert(1)"},
		{value: "https://user:password@quotes.example/guide"},
	} {
		_, err := validateHomepageURL(test.value)
		if got := err == nil; got != test.valid {
			t.Errorf("validateHomepageURL(%q) valid = %t, want %t", test.value, got, test.valid)
		}
	}
}

func TestHomepageBaseURLUsesRequestOriginAndConfiguredPath(t *testing.T) {
	request := httptest.NewRequest("GET", "https://quotes.example/", nil)
	if got, want := homepageBaseURL(request, "/anime/"), "https://quotes.example/anime"; got != want {
		t.Fatalf("homepageBaseURL() = %q, want %q", got, want)
	}
	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("X-Forwarded-Prefix", "/proxy")
	request.Header.Set("X-Forwarded-Path", "/ignored")
	if got, want := homepageBaseURL(request, "/anime/"), "https://quotes.example/proxy"; got != want {
		t.Fatalf("trusted proxy homepageBaseURL() = %q, want %q", got, want)
	}
	request.RemoteAddr = "203.0.113.9:1234"
	if got, want := homepageBaseURL(request, "/anime/"), "https://quotes.example/anime"; got != want {
		t.Fatalf("untrusted proxy homepageBaseURL() = %q, want %q", got, want)
	}
}

func TestBuildHomepagePrefixesInternalLinksAndCommands(t *testing.T) {
	homepage, err := buildHomepage("en", 12, "https://quotes.example/anime")
	if err != nil {
		t.Fatalf("buildHomepage() error = %v", err)
	}
	if homepage.Actions[0].URL != "/anime/quotes" || *homepage.Sections[0].Items[0].URL != "/anime/api/v1/random" {
		t.Fatalf("homepage internal links omitted the path prefix: %#v", homepage)
	}
	if got, want := homepage.Sections[1].Commands[0].Command, "curl https://quotes.example/anime/api/v1/random"; got != want {
		t.Fatalf("Quick Start command = %q, want %q", got, want)
	}
}

func TestHandleRandomQuoteText(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/random.txt", nil)
	rec := httptest.NewRecorder()
	s.handleRandomQuoteText(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "Anime: Naruto") {
		t.Errorf("expected anime name in text response, got %q", body)
	}
}

func TestHandleAllQuotesText(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/quotes.txt", nil)
	rec := httptest.NewRecorder()
	s.handleAllQuotesText(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "Total Quotes: 1") {
		t.Errorf("expected total quotes count, got %q", body)
	}
	if !strings.Contains(body, "Naruto") {
		t.Errorf("expected quote content, got %q", body)
	}
}

func TestHandleHealthText(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/server/healthz.txt", nil)
	rec := httptest.NewRecorder()
	s.handleHealthText(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "status: healthy") && !strings.Contains(body, "status: degraded") && !strings.Contains(body, "status: unhealthy") {
		t.Errorf("expected a valid status line, got %q", body)
	}
}

func TestHandleStatsText(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/stats.txt", nil)
	rec := httptest.NewRecorder()
	s.handleStatsText(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "Theme: dark") {
		t.Errorf("expected theme line, got %q", body)
	}
}

func TestRespondJSONEncodeError(t *testing.T) {
	rec := httptest.NewRecorder()
	// A channel value cannot be marshaled to JSON, forcing the encode-error branch.
	respondJSON(rec, 200, map[string]interface{}{"bad": make(chan int)})

	if rec.Code != 200 {
		t.Errorf("expected status header to still be written, got %d", rec.Code)
	}
}

func TestHandleAllQuotesSearchAndValidation(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/api/v1/quotes?q=believe&character=naruto", nil)
	rec := httptest.NewRecorder()
	s.handleAllQuotes(rec, req)
	var body struct {
		Data []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Data) != 1 {
		t.Fatalf("expected one match, got %d", len(body.Data))
	}
	req = httptest.NewRequest("GET", "/api/v1/quotes?q="+strings.Repeat("x", 257), nil)
	rec = httptest.NewRecorder()
	s.handleAllQuotes(rec, req)
	if rec.Code != 400 {
		t.Fatalf("expected 400 for oversized query, got %d", rec.Code)
	}
}

func TestSanitizeRequestURI(t *testing.T) {
	got := sanitizeRequestURI("/api/v1/items?Q=hello&token=secret&API_KEY=another-secret&limit=10")
	if strings.Contains(got, "secret") || strings.Contains(got, "another-secret") {
		t.Fatalf("sanitized request URI leaked a credential: %q", got)
	}
	if !strings.Contains(got, "Q=hello") || !strings.Contains(got, "limit=10") {
		t.Fatalf("sanitized request URI dropped safe query values: %q", got)
	}
}
