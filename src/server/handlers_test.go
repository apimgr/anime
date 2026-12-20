package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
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
	if body["status"] != "healthy" && body["status"] != "degraded" {
		t.Errorf("expected a serving health status, got %v", body["status"])
	}
	if _, wrapped := body["data"]; wrapped {
		t.Fatalf("health response must be bare JSON, got %#v", body)
	}
	if body["project"].(map[string]interface{})["name"] != "Anime Quotes API" {
		t.Errorf("expected project identification, got %#v", body["project"])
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
	if !strings.Contains(body, "status: healthy") && !strings.Contains(body, "status: degraded") {
		t.Errorf("expected a serving status line, got %q", body)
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
