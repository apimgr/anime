package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/anime/src/anime"
	"github.com/apimgr/anime/src/common/i18n"
	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/database"
	"github.com/apimgr/anime/src/mode"
)

const testQuotes = `[
	{"anime":"Naruto","character":"Naruto Uzumaki","quote":"Believe it!"}
]`

func newTestServer(t *testing.T) *Server {
	t.Helper()
	svc, err := anime.NewService([]byte(testQuotes))
	if err != nil {
		t.Fatalf("anime.NewService returned error: %v", err)
	}
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.Server.Token = "adm_0123456789abcdefghijklmnopqrstuv"
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	db, err := database.Open(config.DatabaseConfig{Driver: "sqlite", URL: ":memory:", Pool: config.DatabasePool{MaxOpen: 1, MaxIdle: 1}}, t.TempDir())
	if err != nil {
		t.Fatalf("database.Open returned error: %v", err)
	}
	t.Cleanup(func() { _ = db.SQL.Close() })
	s, err := NewServer(svc, cfg, "8080", "0.0.0.0", db)
	if err != nil {
		t.Fatalf("NewServer returned error: %v", err)
	}
	return s
}

func TestCLIAutodiscoverAndBinaryRoute(t *testing.T) {
	binary := []byte("cli binary")
	digest := sha256.Sum256(binary)
	s := newTestServer(t)
	s.cfg.DataDir = t.TempDir()
	cliDir := filepath.Join(s.cfg.DataDir, "cli")
	if err := os.MkdirAll(cliDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "anime-cli-linux-amd64"), binary, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "version.txt"), []byte("1.2.3\n"), 0600); err != nil {
		t.Fatal(err)
	}
	checksums := hex.EncodeToString(digest[:]) + "  anime-cli-linux-amd64\n"
	if err := os.WriteFile(filepath.Join(cliDir, "sha256.txt"), []byte(checksums), 0600); err != nil {
		t.Fatal(err)
	}
	s.cfg.Server.Update.CLIMinVersion = "1.0.0"

	req := httptest.NewRequest(http.MethodGet, "/api/autodiscover", nil)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("autodiscover status=%d body=%q", rec.Code, rec.Body.String())
	}
	var autodiscover struct {
		OK   bool `json:"ok"`
		Data struct {
			Name  string `json:"name"`
			Onion string `json:"onion"`
			I2P   string `json:"i2p"`
			API   struct {
				CurrentVersion string `json:"current_version"`
			} `json:"api"`
			CLIMinVersion string                `json:"cli_min_version"`
			CLIVersions   map[string]cliVersion `json:"cli_versions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &autodiscover); err != nil {
		t.Fatalf("decode autodiscover response: %v", err)
	}
	if !autodiscover.OK || autodiscover.Data.Name != "anime" || autodiscover.Data.API.CurrentVersion != "v1" || autodiscover.Data.CLIMinVersion != "1.0.0" {
		t.Fatalf("autodiscover response has invalid envelope or API metadata: %s", rec.Body.String())
	}
	if autodiscover.Data.Onion != "" || autodiscover.Data.I2P != "" {
		t.Fatalf("autodiscover exposed an overlay hostname while exposure is disabled: onion=%q i2p=%q", autodiscover.Data.Onion, autodiscover.Data.I2P)
	}
	if version, ok := autodiscover.Data.CLIVersions["linux-amd64"]; !ok || version.Version != "1.2.3" || version.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("autodiscover response missing update metadata: %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/cli/binaries/anime-cli-linux-amd64", nil)
	rec = httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != string(binary) {
		t.Fatalf("binary response status=%d body=%q", rec.Code, rec.Body.String())
	}
	if err := os.WriteFile(filepath.Join(cliDir, "sha256.txt"), []byte(strings.Repeat("0", sha256.Size*2)+"  anime-cli-linux-amd64\n"), 0600); err != nil {
		t.Fatal(err)
	}
	versions, err := s.getCLIVersions()
	if err != nil {
		t.Fatalf("read invalid checksum metadata: %v", err)
	}
	if _, ok := versions["linux-amd64"]; ok {
		t.Fatal("autodiscover published a CLI binary with an invalid checksum")
	}
	if err := os.WriteFile(filepath.Join(cliDir, "sha256.txt"), []byte(checksums), 0600); err != nil {
		t.Fatal(err)
	}
	s.cfg.CLI.BinaryDownload.RequireAuth = true
	req = httptest.NewRequest(http.MethodGet, "/api/v1/cli/binaries/anime-cli-linux-amd64", nil)
	rec = httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated binary status=%d, want 401", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/cli/binaries/anime-cli-linux-amd64", nil)
	req.Header.Set("Authorization", "Bearer "+s.cfg.Server.Token)
	rec = httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != string(binary) {
		t.Fatalf("authenticated binary status=%d body=%q", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/cli/binaries/not-an-anime-binary", nil)
	req.Header.Set("Authorization", "Bearer "+s.cfg.Server.Token)
	rec = httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unsupported binary status=%d", rec.Code)
	}
}

func TestNewServerRoutes(t *testing.T) {
	s := newTestServer(t)

	tests := []struct {
		method string
		path   string
	}{
		{"GET", "/"},
		{"GET", "/server/healthz"},
		{"GET", "/server/preferences"},
		{"GET", "/server/preferences/sync"},
		{"GET", "/server/security"},
		{"GET", "/server/security/policy"},
		{"GET", "/server/security/thanks"},
		{"GET", "/server/dpo"},
		{"GET", "/robots.txt"},
		{"GET", "/.well-known/security.txt"},
		{"GET", "/sitemap.xml"},
		{"GET", "/feed.xml"},
		{"GET", "/rss.xml"},
		{"GET", "/.well-known/llms.txt"},
		{"GET", "/llms.txt"},
		{"GET", "/manifest.json"},
		{"GET", "/sw.js"},
		{"GET", "/api/v1"},
		{"GET", "/api/v1/random"},
		{"GET", "/api/v1/quotes"},
		{"GET", "/api/v1/server/healthz"},
		{"GET", "/api/v1/server/about"},
		{"GET", "/api/v1/server/preferences"},
		{"GET", "/api/v1/server/preferences/sync"},
		{"GET", "/api/v1/server/preferences/sync/import?theme=light"},
		{"GET", "/api/v1/server/help"},
		{"GET", "/api/v1/server/privacy"},
		{"GET", "/api/v1/server/terms"},
		{"GET", "/api/v1/server/dpo"},
		{"GET", "/api/v1/server/security"},
		{"GET", "/api/v1/server/security/policy"},
		{"GET", "/api/v1/server/security/thanks"},
		{"GET", "/api/v1/stats"},
		{"GET", "/api/v1/random.txt"},
		{"GET", "/api/v1/quotes.txt"},
		{"GET", "/api/v1/server/healthz.txt"},
		{"GET", "/api/healthz"},
		{"GET", "/server/about"},
		{"GET", "/server/help"},
		{"GET", "/server/privacy"},
		{"GET", "/server/terms"},
		{"GET", "/server/security"},
		{"GET", "/server/security/policy"},
		{"GET", "/server/security/thanks"},
		{"GET", "/server/docs/swagger"},
		{"GET", "/api/v1/server/swagger"},
		{"GET", "/server/docs/graphql"},
		{"GET", "/quotes"},
		{"GET", "/api/v1/server/graphql?query=%7BrandomQuote%7Banime%7D%7D"},
		{"GET", "/api/v1/stats.txt"},
	}

	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			rec := httptest.NewRecorder()
			s.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("expected 200, got %d for %s %s", rec.Code, tt.method, tt.path)
			}
		})
	}
}

func TestServerRootRedirectsToAbout(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/server", nil)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/server/about" {
		t.Fatalf("server root redirect status=%d location=%q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRemovedRootAliasesReturnNotFound(t *testing.T) {
	s := newTestServer(t)
	for _, path := range []string{"/api", "/graphql"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status=%d, want %d", path, rec.Code, http.StatusNotFound)
		}
	}
}

func TestErrorResponsesUseThemedHTMLAndNegotiatedJSON(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/missing-page", nil)
	request.Header.Set("Accept", "text/html")
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("HTML error status=%d content-type=%q", recorder.Code, recorder.Header().Get("Content-Type"))
	}
	body := recorder.Body.String()
	if strings.Count(body, "<main") != 1 || strings.Count(body, "<h1") != 1 || !strings.Contains(body, "data-theme=\"dark\"") || !strings.Contains(body, "Made with") {
		t.Fatalf("HTML error did not use the shared themed shell: %s", body)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/missing", nil)
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Header().Get("Content-Type"), "application/json") || !strings.Contains(recorder.Body.String(), `"ok":false`) || !strings.Contains(recorder.Body.String(), `"error":"NOT_FOUND"`) {
		t.Fatalf("API error status=%d content-type=%q body=%s", recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String())
	}
}

func TestRuntimeStylesheetUsesConfigStampAndToastDurations(t *testing.T) {
	s := newTestServer(t)
	s.cfg.Notify.WebUI.Duration = 4
	s.cfg.Notify.WebUI.WarningDuration = 8
	firstStamp := s.runtimeCSSStamp()
	request := httptest.NewRequest(http.MethodGet, s.runtimeCSSURL(), nil)
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Header().Get("Content-Type"), "text/css") || !strings.Contains(recorder.Body.String(), "--toast-duration: 4s") || !strings.Contains(recorder.Body.String(), "--toast-duration-warning: 8s") {
		t.Fatalf("runtime CSS status=%d type=%q body=%q", recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String())
	}
	if recorder.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("runtime CSS cache policy=%q", recorder.Header().Get("Cache-Control"))
	}
	s.cfg.Notify.WebUI.Duration = 5
	if secondStamp := s.runtimeCSSStamp(); secondStamp == firstStamp {
		t.Fatal("runtime stylesheet stamp did not change after config changed")
	}
	s.cfg.WebUI.Accent = "#ff79c6"
	accentCSS := string(s.runtimeCSS())
	for _, expected := range []string{"--color-primary:", "--color-primary-bg:", "html.theme-light", "html.theme-auto"} {
		if !strings.Contains(accentCSS, expected) {
			t.Errorf("runtime stylesheet is missing configured accent rule %q: %s", expected, accentCSS)
		}
	}
	darkRed, darkGreen, darkBlue := contrastAccent(255, 121, 198, 40, 42, 54, true)
	lightRed, lightGreen, lightBlue := contrastAccent(255, 121, 198, 255, 255, 255, false)
	if contrastRatio(darkRed, darkGreen, darkBlue, 40, 42, 54) < 4.5 || contrastRatio(lightRed, lightGreen, lightBlue, 255, 255, 255) < 4.5 {
		t.Fatal("derived accent colors do not meet the required 4.5:1 contrast ratio")
	}
}

func TestGeneratedExplorerThemeStylesheets(t *testing.T) {
	s := newTestServer(t)
	for _, name := range []string{"swagger-theme.css", "graphql-theme.css"} {
		url := s.themeCSSURL(name)
		request := httptest.NewRequest(http.MethodGet, url, nil)
		recorder := httptest.NewRecorder()
		s.router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Header().Get("Content-Type"), "text/css") || !strings.Contains(recorder.Body.String(), "theme-dark") || !strings.Contains(recorder.Body.String(), "theme-light") {
			t.Fatalf("%s status=%d type=%q body=%q", name, recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String())
		}
		if recorder.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Fatalf("%s cache policy=%q", name, recorder.Header().Get("Cache-Control"))
		}
	}
}

func TestRegisteredPagesDrivePreferenceHubAndHelpAPI(t *testing.T) {
	s := newTestServer(t)
	preferences := registeredServerPages("preferences")
	if len(preferences) != 2 || preferences[0].Path != "/server/preferences/tokens" || preferences[1].Path != "/server/preferences/sync" {
		t.Fatalf("registered preferences pages=%+v", preferences)
	}
	help := registeredServerPages("help")
	if len(help) != 1 || help[0].Path != "/server/help/mcp" {
		t.Fatalf("unexpected enabled help pages=%+v", help)
	}
	request := httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if strings.Count(recorder.Body.String(), `href="/server/preferences/sync"`) != 1 {
		t.Fatalf("preference hub does not render the registry exactly once: %s", recorder.Body.String())
	}
	if strings.Count(recorder.Body.String(), `href="/server/preferences/tokens"`) != 1 {
		t.Fatalf("preference hub does not render the token page exactly once: %s", recorder.Body.String())
	}
	request = httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `name="token"`) {
		t.Fatalf("tokens page status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	request = httptest.NewRequest(http.MethodGet, "/api/v1/server/help", nil)
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if !strings.Contains(recorder.Body.String(), `"path":"/server/help/mcp"`) {
		t.Fatalf("help API does not reflect the enabled page registry: %s", recorder.Body.String())
	}
}

func TestSecurityAPIMirrorsPublicSecurityPages(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/security", nil)
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	body := recorder.Body.String()
	for _, expected := range []string{"github.com/apimgr/anime/security/advisories/new", "server/security/policy", "server/security/thanks", `"available":false`} {
		if !strings.Contains(body, expected) {
			t.Errorf("security JSON missing %q: %s", expected, body)
		}
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/server/security/policy", nil)
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	for _, expected := range []string{"Scope", "Out of scope", "allow 90 days", "Safe harbor", "Reporting"} {
		if !strings.Contains(recorder.Body.String(), expected) {
			t.Errorf("policy API missing %q: %s", expected, recorder.Body.String())
		}
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/server/security/thanks", nil)
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if !strings.Contains(recorder.Body.String(), `"entries":[]`) {
		t.Errorf("empty acknowledgment list does not match its page state: %s", recorder.Body.String())
	}
}

func TestServerPagesRenderSharedLayoutAndAccurateContent(t *testing.T) {
	s := newTestServer(t)
	tests := []struct {
		path string
		want string
	}{
		{"/server/about", "A full-stack application"},
		{"/server/help", "Search quotes"},
		{"/server/privacy", "search terms may therefore appear"},
		{"/server/terms", "Governing law"},
		{"/server/dpo", "Data Protection Officer"},
		{"/server/preferences", "Appearance"},
		{"/server/preferences/sync", "Sync preferences"},
		{"/server/security", "GitHub private vulnerability reporting"},
		{"/server/security/policy", "allow 90 days"},
		{"/server/security/thanks", "No researchers have been listed"},
		{"/server/healthz", "Component Status"},
		{"/server/docs/swagger", "OpenAPI 3.1 specification"},
		{"/server/docs/graphql", "GraphQL explorer"},
		{"/quotes", "matching quotes"},
	}
	for _, test := range tests {
		req := httptest.NewRequest(http.MethodGet, test.path, nil)
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s status=%d, want %d", test.path, rec.Code, http.StatusOK)
			continue
		}
		body := rec.Body.String()
		if !strings.Contains(body, test.want) || !strings.Contains(body, "Made with") || !strings.Contains(body, "name=\"description\"") {
			t.Errorf("%s did not render current content and shared layout", test.path)
		}
		if !strings.Contains(body, `<html lang="en" dir="ltr" class="theme-dark" data-theme="dark"`) ||
			!strings.Contains(body, `class="skip-link" href="#main-content"`) ||
			!strings.Contains(body, `class="skip-link" href="#navigation"`) ||
			!strings.Contains(body, `class="nav-links"`) ||
			!strings.Contains(body, `id="nav-toggle" type="checkbox"`) {
			t.Errorf("%s did not render accessible document metadata and navigation", test.path)
		}
	}
}

func TestInteractiveAPIDocsAndTextBrowserFallbacks(t *testing.T) {
	s := newTestServer(t)
	for _, path := range []string{"/server/docs/swagger", "/server/docs/graphql"} {
		recorder := httptest.NewRecorder()
		s.router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		body := recorder.Body.String()
		if recorder.Code != http.StatusOK || !strings.Contains(body, "<noscript>") {
			t.Fatalf("%s did not render its interactive page and no-script card: status=%d", path, recorder.Code)
		}
	}

	swaggerRecorder := httptest.NewRecorder()
	swaggerRequest := httptest.NewRequest(http.MethodGet, "/server/docs/swagger", nil)
	swaggerRequest.Header.Set("User-Agent", "Lynx/2.9.0")
	s.router.ServeHTTP(swaggerRecorder, swaggerRequest)
	swaggerBody := swaggerRecorder.Body.String()
	if swaggerRecorder.Code != http.StatusOK || !strings.Contains(swaggerBody, "<strong>GET</strong>") || !strings.Contains(swaggerBody, "/api/v1/random") || strings.Contains(swaggerBody, "docs-swagger.js") {
		t.Fatalf("Swagger text-browser response did not provide a server-rendered operation list without JavaScript")
	}

	graphqlRecorder := httptest.NewRecorder()
	graphqlRequest := httptest.NewRequest(http.MethodGet, "/server/docs/graphql", nil)
	graphqlRequest.Header.Set("User-Agent", "w3m/0.5.3")
	s.router.ServeHTTP(graphqlRecorder, graphqlRequest)
	graphqlBody := graphqlRecorder.Body.String()
	if graphqlRecorder.Code != http.StatusOK || !strings.Contains(graphqlBody, `action="/api/v1/server/graphql"`) || !strings.Contains(graphqlBody, `name="query"`) || strings.Contains(graphqlBody, "docs-graphql.js") {
		t.Fatalf("GraphQL text-browser response did not provide its canonical GET form without JavaScript")
	}
}

func TestOperatorBrandingContentIsLocalizedAndSanitized(t *testing.T) {
	s := newTestServer(t)
	s.cfg.Server.Branding.Content = map[string]config.BrandingPageContent{
		"header": {Format: "html", Body: config.LocalizedContentBody{"default": `<p>Header <script>alert(1)</script><a href="/server/contact?type=privacy">report</a></p>`}},
		"footer": {Format: "html", Body: config.LocalizedContentBody{"default": `<p>Footer custom</p>`}},
		"about":  {Format: "md", Body: config.LocalizedContentBody{"default": "Operator **about**", "fr": "Bonjour"}},
		"terms":  {Format: "md", Body: config.LocalizedContentBody{"default": "Custom **terms**"}},
	}
	request := httptest.NewRequest(http.MethodGet, "/server/about?lang=fr", nil)
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	for _, expected := range []string{"Bonjour", "Header", "Footer custom"} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Errorf("localized branding content missing %q: %s", expected, response.Body.String())
		}
	}
	for _, forbidden := range []string{"<script>alert(1)", "alert(1)", `href="/server/contact`} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Errorf("unsafe or forbidden branding content remained (%q): %s", forbidden, response.Body.String())
		}
	}

	for _, path := range []string{"/server/terms", "/api/v1/server/terms"} {
		request = httptest.NewRequest(http.MethodGet, path, nil)
		response = httptest.NewRecorder()
		s.router.ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Custom") || strings.Contains(response.Body.String(), "Governing law") {
			t.Errorf("%s did not use the configured terms content: %d %s", path, response.Code, response.Body.String())
		}
	}
}

func TestSEOOutputAndRobotsPolicy(t *testing.T) {
	s := newTestServer(t)
	s.cfg.Server.Branding.Title = "Quote Library"
	s.cfg.Server.SEO.Canonical = "https://quotes.example"
	s.cfg.Server.SEO.Verification.Google = "verify123"
	s.cfg.Server.SEO.Verification.Custom = []config.CustomVerificationMeta{{Property: "fb_app_id", Content: "12345"}}

	request := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	body := response.Body.String()
	for _, expected := range []string{
		`<link rel="canonical" href="https://quotes.example/server/about">`,
		`<meta name="google-site-verification" content="verify123">`,
		`<meta property="fb_app_id" content="12345">`,
		`<script type="application/ld+json">{"@context":"https://schema.org","@type":"WebSite"`,
		`<meta name="robots" content="index,follow">`,
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("public SEO output missing %q: %s", expected, body)
		}
	}
	if response.Header().Get("X-Robots-Tag") != "" {
		t.Errorf("public route unexpectedly has X-Robots-Tag %q", response.Header().Get("X-Robots-Tag"))
	}

	for _, path := range []string{"/server/preferences", "/server/healthz", "/api/v1/quotes", "/not-found"} {
		request = httptest.NewRequest(http.MethodGet, path, nil)
		response = httptest.NewRecorder()
		s.router.ServeHTTP(response, request)
		if response.Header().Get("X-Robots-Tag") != "noindex, nofollow" {
			t.Errorf("private route %s X-Robots-Tag=%q", path, response.Header().Get("X-Robots-Tag"))
		}
		if strings.Contains(response.Header().Get("Content-Type"), "text/html") && !strings.Contains(response.Body.String(), `<meta name="robots" content="noindex,nofollow">`) {
			t.Errorf("private HTML route %s lacks noindex meta tag", path)
		}
	}

	s.cfg.Server.SEO.Noindex = true
	request = httptest.NewRequest(http.MethodGet, "/", nil)
	response = httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Header().Get("X-Robots-Tag") != "noindex, nofollow" || !strings.Contains(response.Body.String(), `<meta name="robots" content="noindex,nofollow">`) {
		t.Fatalf("private instance SEO policy header=%q body=%s", response.Header().Get("X-Robots-Tag"), response.Body.String())
	}
}

func TestPageThemeUsesValidCookieAndConfiguredFallback(t *testing.T) {
	s := newTestServer(t)
	s.cfg.WebUI.Theme = "light"
	request := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	request.AddCookie(&http.Cookie{Name: "theme", Value: "auto"})
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if !strings.Contains(recorder.Body.String(), `<html lang="en" dir="ltr" class="theme-auto" data-theme="auto"`) {
		t.Fatalf("valid theme cookie was not used in server-rendered page: %s", recorder.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/server/about", nil)
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if !strings.Contains(recorder.Body.String(), `<html lang="en" dir="ltr" class="theme-light" data-theme="light"`) {
		t.Fatalf("configured theme was not used when no preference cookie was sent")
	}

	request = httptest.NewRequest(http.MethodGet, "/server/about", nil)
	request.AddCookie(&http.Cookie{Name: "theme", Value: "invalid"})
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if !strings.Contains(recorder.Body.String(), `<html lang="en" dir="ltr" class="theme-light" data-theme="light"`) {
		t.Fatalf("invalid theme cookie was not ignored")
	}
}

func TestPreferencesThemeFormSavesWithoutJavaScript(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `name="theme" value="light"`) {
		t.Fatalf("preferences page status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	for _, required := range []string{`name="lang"`, `name="consent_form" value="1"`, `name="consent_preferences"`, `name="consent_analytics"`, `popovertarget="preferences-reset"`, `name="action" value="reset"`, `>Save</button>`} {
		if !strings.Contains(recorder.Body.String(), required) {
			t.Errorf("preferences form missing %q", required)
		}
	}
	token := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(recorder.Body.String())
	if len(token) != 2 {
		t.Fatal("preferences form did not render a CSRF token")
	}
	form := url.Values{"csrf_token": {token[1]}, "theme": {"light"}, "redirect": {"/server/preferences"}}
	request = httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Referer", "http://example.com/server/about?q=anime")
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther || recorder.Header().Get("Location") != "/server/about?q=anime" {
		t.Fatalf("preference save status=%d location=%q", recorder.Code, recorder.Header().Get("Location"))
	}
	if cookie := recorder.Result().Cookies(); len(cookie) != 1 || cookie[0].Name != "theme" || cookie[0].Value != "light" || cookie[0].Path != "/" || cookie[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("preference save cookie=%v", cookie)
	}
}

func TestPreferencesRejectInvalidCSRFTokensAndRedirects(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader("theme=light"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF token status=%d, want %d", recorder.Code, http.StatusForbidden)
	}
	form := url.Values{"csrf_token": {s.csrfToken(time.Now())}, "theme": {"light"}}
	request = httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", "https://attacker.example")
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("cross-origin preference save status=%d, want %d", recorder.Code, http.StatusForbidden)
	}
	for _, target := range []string{"https://example.invalid/", "//example.invalid/", "/\\example.invalid", "/server/preferences"} {
		if got := safePreferencesRedirect(target); got != "/" {
			t.Errorf("safePreferencesRedirect(%q)=%q, want /", target, got)
		}
	}
}

func TestPreferencesConsentAndReset(t *testing.T) {
	s := newTestServer(t)
	form := url.Values{"csrf_token": {s.csrfToken(time.Now())}, "consent_form": {"1"}, "consent_preferences": {"on"}, "theme": {"dark"}}
	request := httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("consent save status=%d", recorder.Code)
	}
	var foundConsent bool
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name != "cookie_consent" {
			continue
		}
		foundConsent = true
		value, decodeErr := url.QueryUnescape(cookie.Value)
		var consent preferenceConsentState
		jsonErr := json.Unmarshal([]byte(value), &consent)
		if decodeErr != nil || jsonErr != nil || !consent.Essential || !consent.Preferences || consent.Analytics || consent.Timestamp == 0 {
			t.Fatalf("unexpected consent cookie %q: %+v (%v, %v)", cookie.Value, consent, decodeErr, jsonErr)
		}
	}
	if !foundConsent {
		t.Fatal("consent cookie was not written")
	}
	form = url.Values{"csrf_token": {s.csrfToken(time.Now())}, "action": {"reset"}}
	request = httptest.NewRequest(http.MethodPost, "/server/preferences", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
	request.AddCookie(&http.Cookie{Name: "cookie_consent", Value: `{"essential":true}`})
	request.AddCookie(&http.Cookie{Name: "anime_pref_sort", Value: "name"})
	request.AddCookie(&http.Cookie{Name: "owner_token", Value: "credential"})
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther || recorder.Header().Get("Location") != "/" || recorder.Header().Get("Clear-Site-Data") != `"storage"` {
		t.Fatalf("reset response status=%d location=%q clear-site-data=%q", recorder.Code, recorder.Header().Get("Location"), recorder.Header().Get("Clear-Site-Data"))
	}
	cleared := map[string]bool{}
	for _, cookie := range recorder.Result().Cookies() {
		cleared[cookie.Name] = cookie.MaxAge < 0
	}
	if !cleared["theme"] || !cleared["cookie_consent"] || !cleared["anime_pref_sort"] || cleared["owner_token"] {
		t.Fatalf("reset did not selectively clear cookies: %#v", cleared)
	}
}

func TestConsentBannerAndNoJavaScriptActions(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if !strings.Contains(recorder.Body.String(), `class="cookie-banner"`) || !strings.Contains(recorder.Body.String(), `action="/server/consent"`) || !strings.Contains(recorder.Body.String(), "I Agree") || !strings.Contains(recorder.Body.String(), "Decline") {
		t.Fatal("first visit did not render the no-JavaScript consent banner")
	}
	s.cfg.Server.Privacy.Data.Sold = true
	soldRequest := httptest.NewRequest(http.MethodGet, "/server/about?lang=es", nil)
	soldResponse := httptest.NewRecorder()
	s.router.ServeHTTP(soldResponse, soldRequest)
	if !strings.Contains(soldResponse.Body.String(), "Sus datos pueden compartirse o venderse") {
		t.Errorf("sold-data consent banner was not translated and updated: %s", soldResponse.Body.String())
	}
	s.cfg.Server.Privacy.Data.Sold = false
	form := url.Values{"csrf_token": {s.csrfToken(time.Now())}, "choice": {"decline"}, "redirect": {"/server/about"}}
	request = httptest.NewRequest(http.MethodPost, "/server/consent", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther || recorder.Header().Get("Location") != "/server/about" || recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("consent response status=%d location=%q cache=%q", recorder.Code, recorder.Header().Get("Location"), recorder.Header().Get("Cache-Control"))
	}
	var consentCookie *http.Cookie
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == "cookie_consent" {
			consentCookie = cookie
		}
	}
	if consentCookie == nil {
		t.Fatal("decline did not persist essential-only consent")
	}
	value, decodeErr := url.QueryUnescape(consentCookie.Value)
	var consent preferenceConsentState
	jsonErr := json.Unmarshal([]byte(value), &consent)
	if decodeErr != nil || jsonErr != nil || !consent.Essential || consent.Preferences || consent.Analytics {
		t.Fatalf("decline persisted invalid consent: %+v (%v, %v)", consent, decodeErr, jsonErr)
	}
	request = httptest.NewRequest(http.MethodGet, "/server/about", nil)
	request.AddCookie(consentCookie)
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if strings.Contains(recorder.Body.String(), `class="consent-banner"`) {
		t.Fatal("consent banner was rendered after a valid choice")
	}
}

func TestPreferencesAPIStoresOnlySupportedValues(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences", strings.NewReader(`{"theme":"light","lang":"fr"}`))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"theme":"light"`) || !strings.Contains(recorder.Body.String(), `"lang":"fr"`) {
		t.Fatalf("preference API status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	cookies := recorder.Result().Cookies()
	values := make(map[string]string, len(cookies))
	for _, cookie := range cookies {
		values[cookie.Name] = cookie.Value
	}
	if len(values) != 2 || values["theme"] != "light" || values["lang"] != "fr" {
		t.Fatalf("preference API cookie=%v", cookies)
	}
}

func TestPreferencesSyncExportAndImport(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/server/preferences/sync", nil)
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "http://example.com/server/preferences/sync/import?lang=en&amp;theme=dark") {
		t.Fatalf("sync export status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if strings.Count(recorder.Body.String(), `data-action="copy-text"`) != 2 {
		t.Fatal("preferences export is missing its two copy controls")
	}
	if !strings.Contains(recorder.Body.String(), `name="code"`) || !strings.Contains(recorder.Body.String(), `name="csrf_token"`) {
		t.Fatal("sync page did not render its import form and CSRF token")
	}
	token := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(recorder.Body.String())
	if len(token) != 2 {
		t.Fatal("sync import form did not render a CSRF token")
	}
	form := url.Values{"csrf_token": {token[1]}, "code": {"theme=light&lang=en"}, "redirect": {"/server/preferences/sync"}}
	request = httptest.NewRequest(http.MethodPost, "/server/preferences/sync", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther || recorder.Header().Get("Location") != "/server/preferences/sync" || recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("sync form import status=%d location=%q cache=%q", recorder.Code, recorder.Header().Get("Location"), recorder.Header().Get("Cache-Control"))
	}
	cookies := recorder.Result().Cookies()
	cookiesByName := make(map[string]string, len(cookies))
	for _, cookie := range cookies {
		cookiesByName[cookie.Name] = cookie.Value
	}
	if len(cookiesByName) != 2 || cookiesByName["theme"] != "light" || cookiesByName["lang"] != "en" {
		t.Fatalf("sync form import applied unexpected cookies: %v", cookies)
	}

	request = httptest.NewRequest(http.MethodGet, "/server/preferences/sync/import?theme=light&lang=en&cookie_consent=forged", nil)
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusSeeOther || recorder.Header().Get("Location") != "/" || recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("sync import status=%d location=%q cache=%q", recorder.Code, recorder.Header().Get("Location"), recorder.Header().Get("Cache-Control"))
	}
	cookies = recorder.Result().Cookies()
	cookiesByName = make(map[string]string, len(cookies))
	for _, cookie := range cookies {
		cookiesByName[cookie.Name] = cookie.Value
	}
	if len(cookiesByName) != 2 || cookiesByName["theme"] != "light" || cookiesByName["lang"] != "en" {
		t.Fatalf("sync import applied unexpected cookies: %v", cookies)
	}
}

func TestPreferencesSyncContentNegotiation(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/server/preferences/sync", nil)
	request.Header.Set("Accept", "text/plain")
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !strings.HasPrefix(recorder.Body.String(), "URL: http://example.com/server/preferences/sync/import?") || !strings.Contains(recorder.Body.String(), "\nCode: ") {
		t.Fatalf("text export status=%d type=%q body=%q", recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String())
	}
	request = httptest.NewRequest(http.MethodGet, "/server/preferences/sync", nil)
	request.Header.Set("Accept", "application/json")
	recorder = httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"url":"http://example.com/server/preferences/sync/import?`) || !strings.Contains(recorder.Body.String(), `"code":"`) {
		t.Fatalf("JSON export status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestPreferencesSyncAPIImportDirectValuesOverrideCode(t *testing.T) {
	s := newTestServer(t)
	code := base64.RawURLEncoding.EncodeToString([]byte("lang=en&theme=dark"))
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/sync/import?code="+url.QueryEscape(code)+"&theme=light", nil)
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"theme":"light"`) || !strings.Contains(recorder.Body.String(), `"ignored":[]`) {
		t.Fatalf("sync API import status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestURLNormalizeMiddlewarePreservesQuery(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/server/about/?q=anime", nil)
	recorder := httptest.NewRecorder()
	urlNormalizeMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("normalized request should redirect")
	})).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusMovedPermanently || recorder.Header().Get("Location") != "/server/about?q=anime" {
		t.Fatalf("redirect status=%d location=%q", recorder.Code, recorder.Header().Get("Location"))
	}
}

func TestDebugRoutesRequireDebugMode(t *testing.T) {
	if err := mode.SetAppMode("production"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mode.SetAppMode("production") })
	production := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil)
	response := httptest.NewRecorder()
	production.router.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("production pprof status=%d, want %d", response.Code, http.StatusNotFound)
	}

	if err := mode.SetAppMode("debug"); err != nil {
		t.Fatal(err)
	}
	debug := newTestServer(t)
	apiDebugResponse := httptest.NewRecorder()
	debug.router.ServeHTTP(apiDebugResponse, httptest.NewRequest(http.MethodGet, "/api/v1/debug/memory", nil))
	if apiDebugResponse.Code != http.StatusNotFound {
		t.Fatalf("versioned debug route status=%d, want %d", apiDebugResponse.Code, http.StatusNotFound)
	}
	response = httptest.NewRecorder()
	debug.router.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated debug pprof status=%d, want %d", response.Code, http.StatusUnauthorized)
	}
	ownerToken, _, _, err := debug.createOwnerPrimary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ownerRequest := httptest.NewRequest(http.MethodGet, "/debug/memory", nil)
	ownerRequest.Header.Set("Authorization", "Bearer "+ownerToken)
	ownerResponse := httptest.NewRecorder()
	debug.router.ServeHTTP(ownerResponse, ownerRequest)
	if ownerResponse.Code != http.StatusForbidden {
		t.Fatalf("owner token debug status=%d, want %d", ownerResponse.Code, http.StatusForbidden)
	}
	queryRequest := httptest.NewRequest(http.MethodGet, "/debug/memory?token="+url.QueryEscape(debug.cfg.Server.Token), nil)
	queryResponse := httptest.NewRecorder()
	debug.router.ServeHTTP(queryResponse, queryRequest)
	if queryResponse.Code != http.StatusUnauthorized {
		t.Fatalf("query-string operator token status=%d, want %d", queryResponse.Code, http.StatusUnauthorized)
	}
	request.Header.Set("Authorization", "Bearer "+debug.cfg.Server.Token)
	response = httptest.NewRecorder()
	debug.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("debug pprof status=%d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	for _, path := range []string{
		"/debug/vars", "/debug/config", "/debug/routes", "/debug/cache", "/debug/error500",
		"/debug/db", "/debug/scheduler", "/debug/memory", "/debug/goroutines",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+debug.cfg.Server.Token)
		rec := httptest.NewRecorder()
		debug.router.ServeHTTP(rec, req)
		wantStatus := http.StatusOK
		if path == "/debug/error500" {
			wantStatus = http.StatusInternalServerError
		}
		if rec.Code != wantStatus {
			t.Errorf("debug route %s status=%d, want %d: %s", path, rec.Code, wantStatus, rec.Body.String())
		}
		if path == "/debug/error500" && (!strings.Contains(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(rec.Body.String(), "500 Internal Server Error")) {
			t.Errorf("debug error route did not render the themed error page: %s", rec.Body.String())
		}
		if path == "/debug/config" && strings.Contains(rec.Body.String(), debug.cfg.Server.Token) {
			t.Error("debug config response leaked the operator token")
		}
	}
}

func TestHandleHealthz(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/server/healthz", nil)
	rec := httptest.NewRecorder()
	s.handleHealthz(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Component Status") || !strings.Contains(rec.Body.String(), "<title>anime - Health Status</title>") {
		t.Errorf("expected health page, got %q", rec.Body.String())
	}
}

func TestOptionalRootHealthzAliasUsesCanonicalHandler(t *testing.T) {
	svc, err := anime.NewService([]byte(testQuotes))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.Server.Token = "adm_0123456789abcdefghijklmnopqrstuv"
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	cfg.Server.Healthz.Root.Enabled = true
	db, err := database.Open(config.DatabaseConfig{Driver: "sqlite", URL: ":memory:", Pool: config.DatabasePool{MaxOpen: 1, MaxIdle: 1}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.SQL.Close() })
	s, err := NewServer(svc, cfg, "8080", "0.0.0.0", db)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/server/healthz", "/healthz"} {
		recorder := httptest.NewRecorder()
		s.router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Header().Get("Content-Type"), "text/html") || !strings.Contains(recorder.Body.String(), "Component Status") {
			t.Errorf("%s returned status=%d type=%q body=%q", path, recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String())
		}
		if path == "/healthz" && recorder.Header().Get("Location") != "" {
			t.Errorf("root health alias redirected to %q", recorder.Header().Get("Location"))
		}
	}
}

func TestRateLimitFallsBackWhenExternalCacheIsUnavailable(t *testing.T) {
	settings := config.CacheConfig{Type: "redis", Host: "127.0.0.1", Port: 1, PoolSize: 1, Timeout: "25ms", Prefix: "test:"}
	client, err := newCacheClient(settings, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	s := &Server{
		cfg:             &config.Config{Server: config.ServerSettings{Cache: settings}},
		cacheClient:     client,
		rateLimitMemory: make(map[string][]int64),
	}
	limit := config.RateLimitWindow{Requests: 1, Window: 60}
	first, err := s.consumeRateLimit(t.Context(), "ip:203.0.113.1:read", limit)
	if err != nil || !first.Allowed {
		t.Fatalf("first fallback request = %+v, err=%v", first, err)
	}
	second, err := s.consumeRateLimit(t.Context(), "ip:203.0.113.1:read", limit)
	if err != nil || second.Allowed {
		t.Fatalf("second fallback request = %+v, err=%v", second, err)
	}
	if !s.cacheDegraded.Load() {
		t.Fatal("cache outage was not reflected in health state")
	}
}

func TestHandleRobotsTxt(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/robots.txt", nil)
	rec := httptest.NewRecorder()
	s.handleRobotsTxt(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "Allow: /") {
		t.Errorf("expected robots.txt to contain allow rules, got %q", body)
	}
	if !strings.Contains(body, "Disallow: /debug") {
		t.Errorf("expected robots.txt to contain deny rules, got %q", body)
	}
}

func TestDiscoveryDocumentsUsePublicRoutesAndConditionalCaching(t *testing.T) {
	s := newTestServer(t)
	s.cfg.WebRobots.Deny = []string{"/server/privacy"}

	request := httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
	request.Host = "example.com"
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("sitemap status=%d body=%q", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, required := range []string{BuildURL(request, "/"), BuildURL(request, "/server/docs/swagger"), BuildURL(request, "/server/help/mcp")} {
		if !strings.Contains(body, required) {
			t.Errorf("sitemap missing %q: %s", required, body)
		}
	}
	for _, forbidden := range []string{"/server/privacy", "/server/healthz", "/server/contact", "/api/", "/feed.xml"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("sitemap contains forbidden %q: %s", forbidden, body)
		}
	}
	if response.Header().Get("ETag") == "" || response.Header().Get("Last-Modified") == "" || response.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Errorf("sitemap cache headers incomplete: %v", response.Header())
	}

	conditional := httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
	conditional.Host = request.Host
	conditional.Header.Set("If-None-Match", response.Header().Get("ETag"))
	conditionalResponse := httptest.NewRecorder()
	s.router.ServeHTTP(conditionalResponse, conditional)
	if conditionalResponse.Code != http.StatusNotModified || conditionalResponse.Body.Len() != 0 {
		t.Errorf("conditional sitemap status=%d body=%q", conditionalResponse.Code, conditionalResponse.Body.String())
	}
}

func TestDiscoveryFeedsIncludeStableQuotePermalinksAndSupportHEAD(t *testing.T) {
	s := newTestServer(t)
	for _, route := range []struct {
		path        string
		contentType string
	}{{"/feed.xml", "application/atom+xml; charset=utf-8"}, {"/rss.xml", "application/rss+xml; charset=utf-8"}} {
		request := httptest.NewRequest(http.MethodGet, route.path, nil)
		request.Host = "example.com"
		response := httptest.NewRecorder()
		s.router.ServeHTTP(response, request)
		permalink := BuildURL(request, "/quotes") + "#quote-" + stableQuoteID("Naruto", "Naruto Uzumaki", "Believe it!")
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != route.contentType {
			t.Errorf("%s status=%d content-type=%q", route.path, response.Code, response.Header().Get("Content-Type"))
		}
		if response.Header().Get("ETag") == "" || response.Header().Get("Last-Modified") == "" || response.Header().Get("Cache-Control") != "public, max-age=300" {
			t.Errorf("%s cache headers incomplete: %v", route.path, response.Header())
		}
		if strings.Contains(route.path, "feed") && !strings.Contains(response.Body.String(), permalink) {
			t.Errorf("Atom feed lacks absolute quote permalink: %s", response.Body.String())
		}
		if strings.Contains(route.path, "rss") && !strings.Contains(response.Body.String(), permalink) {
			t.Errorf("RSS feed lacks absolute quote permalink: %s", response.Body.String())
		}
		head := httptest.NewRequest(http.MethodHead, route.path, nil)
		head.Host = "example.com"
		headResponse := httptest.NewRecorder()
		s.router.ServeHTTP(headResponse, head)
		if headResponse.Code != http.StatusOK || headResponse.Body.Len() != 0 {
			t.Errorf("HEAD %s status=%d body=%q", route.path, headResponse.Code, headResponse.Body.String())
		}
	}
}

func TestHandleSecurityTxt(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/.well-known/security.txt", nil)
	rec := httptest.NewRecorder()
	s.handleSecurityTxt(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "Contact: https://github.com/apimgr/anime/security/advisories/new") || !strings.Contains(body, "Policy: http://example.com/server/security") {
		t.Errorf("expected current private reporting and policy URLs, got %q", body)
	}
}

func TestSecurityIDRotatesEveryTwoDaysAndAcceptsPreviousWindow(t *testing.T) {
	s := newTestServer(t)
	now := time.Date(2026, time.January, 4, 12, 0, 0, 0, time.UTC)
	current := s.securityID(now)
	previous := s.securityID(now.Add(-48 * time.Hour))
	if current == previous {
		t.Fatal("security ID did not rotate across a 48-hour boundary")
	}
	if !s.validSecurityID(current, now) || !s.validSecurityID(previous, now) {
		t.Fatal("current and previous security IDs should be valid")
	}
	if s.validSecurityID("0123456789abcdef", now) {
		t.Fatal("unissued security ID was accepted")
	}
}

func TestHandleSecurityTxtIgnoresAdminEmail(t *testing.T) {
	s := newTestServer(t)
	s.cfg.WebSecurity.Admin = "admin@example.com"

	req := httptest.NewRequest("GET", "/.well-known/security.txt", nil)
	rec := httptest.NewRecorder()
	s.handleSecurityTxt(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "Contact: https://github.com/apimgr/anime/security/advisories/new") || strings.Contains(body, "admin@example.com") {
		t.Errorf("admin email must not replace the private reporting channel, got %q", body)
	}
}

func TestDPOContactFallbackAndJSON(t *testing.T) {
	s := newTestServer(t)
	s.cfg.Server.Contact.DPO.Name = "Privacy Officer"
	s.cfg.Server.Contact.General.Email = "privacy@example.test"
	s.cfg.WebSecurity.Admin = "admin@example.test"
	name, email := s.dpoContact()
	if name != "Privacy Officer" || email != "privacy@example.test" {
		t.Fatalf("DPO contact = (%q, %q), want configured name and general email", name, email)
	}
	s.cfg.Server.Contact.DPO.Email = "dpo@example.test"
	_, email = s.dpoContact()
	if email != "dpo@example.test" {
		t.Fatalf("DPO email = %q, want configured DPO email", email)
	}
	s.cfg.Server.Contact.DPO.Email = ""
	pageRequest := httptest.NewRequest(http.MethodGet, "/server/dpo", nil)
	pageResponse := httptest.NewRecorder()
	s.router.ServeHTTP(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK || !strings.Contains(pageResponse.Body.String(), `mailto:privacy@example.test`) || strings.Contains(pageResponse.Body.String(), "admin@example.test") || strings.Contains(pageResponse.Body.String(), `href="/server/contact"`) {
		t.Fatalf("DPO page exposed an invalid contact or admin address: %d %s", pageResponse.Code, pageResponse.Body.String())
	}
	s.cfg.Server.Contact.DPO.Email = "dpo@example.test"
	req := httptest.NewRequest(http.MethodGet, "/api/v1/server/dpo", nil)
	req.Host = "example.test"
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"privacy_url":"http://example.test/server/privacy"`) || !strings.Contains(rec.Body.String(), `"email":"dpo@example.test"`) {
		t.Fatalf("unexpected DPO JSON: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTermsHTMLAndJSONUseTheSameBuiltInContent(t *testing.T) {
	s := newTestServer(t)
	for _, path := range []string{"/server/terms", "/api/v1/server/terms"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := httptest.NewRecorder()
		s.router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status=%d: %s", path, recorder.Code, recorder.Body.String())
		}
		for _, expected := range []string{"stop using the service if you do not agree", "bypass rate limits", "provided as is", "current text on this page", "Governing law"} {
			if !strings.Contains(recorder.Body.String(), expected) {
				t.Errorf("%s missing built-in terms text %q: %s", path, expected, recorder.Body.String())
			}
		}
	}
}

func TestPrivacyPageAndAPIReflectBrowserDataHandling(t *testing.T) {
	s := newTestServer(t)
	page := httptest.NewRecorder()
	s.router.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/server/privacy", nil))
	for _, expected := range []string{"Search terms are sent as URL query parameters", "theme and language", "cookie-consent", "not configured"} {
		if !strings.Contains(page.Body.String(), expected) {
			t.Errorf("privacy page missing %q", expected)
		}
	}
	api := httptest.NewRecorder()
	s.router.ServeHTTP(api, httptest.NewRequest(http.MethodGet, "/api/v1/server/privacy", nil))
	for _, expected := range []string{`"data_stored_on_server":true`, `"data_sold":false`, `"preferences"`, `"tracking":{"enabled":false`, `"user_opted_out":false`} {
		if !strings.Contains(api.Body.String(), expected) {
			t.Errorf("privacy API missing %q: %s", expected, api.Body.String())
		}
	}
	s.cfg.Server.Privacy.Data.Sold = true
	s.cfg.Server.Privacy.Retention.Period = "Configured retention details."
	s.cfg.Server.Privacy.ThirdParty.Services = []config.PrivacyThirdPartyService{{Name: "Example Analytics", Purpose: "Aggregate page usage", DataSent: "Page views", PolicyURL: "https://analytics.example/privacy"}}
	soldPage := httptest.NewRecorder()
	s.router.ServeHTTP(soldPage, httptest.NewRequest(http.MethodGet, "/server/privacy", nil))
	if !strings.Contains(soldPage.Body.String(), "Visitor data may be shared with or sold") || !strings.Contains(soldPage.Body.String(), "id=\"ccpa-opt-out\"") || !strings.Contains(soldPage.Body.String(), "Configured retention details.") || !strings.Contains(soldPage.Body.String(), "Example Analytics") {
		t.Errorf("privacy page did not render the configured sale notice and opt-out section: %s", soldPage.Body.String())
	}
	soldAPI := httptest.NewRecorder()
	s.router.ServeHTTP(soldAPI, httptest.NewRequest(http.MethodGet, "/api/v1/server/privacy", nil))
	for _, expected := range []string{`"data_sold":true`, `"applicable":true`, `may be shared with or sold`, `Configured retention details.`, `Example Analytics`} {
		if !strings.Contains(soldAPI.Body.String(), expected) {
			t.Errorf("sold-data privacy API missing %q: %s", expected, soldAPI.Body.String())
		}
	}
}

func TestHandleManifest(t *testing.T) {
	s := newTestServer(t)

	req := httptest.NewRequest("GET", "/manifest.json", nil)
	rec := httptest.NewRecorder()
	s.handleManifest(rec, req)
	var manifest struct {
		StartURL        string   `json:"start_url"`
		Scope           string   `json:"scope"`
		Display         string   `json:"display"`
		Orientation     string   `json:"orientation"`
		BackgroundColor string   `json:"background_color"`
		ThemeColor      string   `json:"theme_color"`
		Categories      []string `json:"categories"`
		Icons           []struct {
			Src     string `json:"src"`
			Sizes   string `json:"sizes"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
		Shortcuts []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"shortcuts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if manifest.StartURL != "/?source=pwa" || manifest.Scope != "/" || manifest.Display != "standalone" || manifest.Orientation != "any" || manifest.BackgroundColor != "#ffffff" || manifest.ThemeColor != "#000000" || len(manifest.Categories) != 1 || manifest.Categories[0] != "utilities" {
		t.Errorf("manifest is missing required PWA fields: %+v", manifest)
	}
	wantIcons := map[string]bool{"72x72": false, "96x96": false, "128x128": false, "144x144": false, "152x152": false, "180x180": false, "192x192": false, "384x384": false, "512x512": false}
	maskable := map[string]bool{"192x192": false, "512x512": false}
	for _, icon := range manifest.Icons {
		if icon.Purpose == "maskable" {
			maskable[icon.Sizes] = true
		} else {
			wantIcons[icon.Sizes] = true
		}
		assetPath := strings.SplitN(icon.Src, "?", 2)[0]
		assetResponse := httptest.NewRecorder()
		s.handleStatic(assetResponse, httptest.NewRequest(http.MethodGet, assetPath, nil))
		if assetResponse.Code != http.StatusOK || !strings.HasPrefix(assetResponse.Header().Get("Content-Type"), "image/png") {
			t.Errorf("manifest icon %q is not served as PNG: status=%d type=%q", assetPath, assetResponse.Code, assetResponse.Header().Get("Content-Type"))
		}
	}
	for size, found := range wantIcons {
		if !found {
			t.Errorf("manifest lacks regular icon size %s", size)
		}
	}
	for size, found := range maskable {
		if !found {
			t.Errorf("manifest lacks maskable icon size %s", size)
		}
	}
	if len(manifest.Shortcuts) != 1 || manifest.Shortcuts[0].Name != "Preferences" || manifest.Shortcuts[0].URL != "/server/preferences?source=shortcut" {
		t.Errorf("manifest has invalid app shortcuts: %+v", manifest.Shortcuts)
	}

	localizedRequest := httptest.NewRequest("GET", "/manifest.json?lang=es", nil)
	localizedResponse := httptest.NewRecorder()
	s.handleManifest(localizedResponse, localizedRequest)
	var localizedManifest struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(localizedResponse.Body.Bytes(), &localizedManifest); err != nil {
		t.Fatalf("decode localized manifest: %v", err)
	}
	if localizedManifest.Name != s.cfg.Server.Branding.Title || localizedManifest.Description != i18n.Translate("es", "home.hero_description") {
		t.Errorf("localized manifest name=%q description=%q", localizedManifest.Name, localizedManifest.Description)
	}
}

func TestHandleServiceWorker(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/sw.js", nil)
	rec := httptest.NewRecorder()
	s.handleServiceWorker(rec, req)

	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/javascript") {
		t.Errorf("expected javascript content type, got %q", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "CACHE_NAME") {
		t.Error("expected service worker script body")
	}
	for _, expected := range []string{"PROFILE_CACHE", "__offline_key", "readProfile(event.clientId)", "offline-strings.json?lang="} {
		if !strings.Contains(rec.Body.String(), expected) {
			t.Errorf("service worker script missing preference isolation rule %q", expected)
		}
	}
}

func TestGetServerURL(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "example.com"

	url := s.getServerURL(req)
	if url == "" {
		t.Error("expected non-empty server URL")
	}
}

func TestStartTimeIsSet(t *testing.T) {
	s := newTestServer(t)
	if time.Since(s.startTime) < 0 {
		t.Error("expected startTime to be in the past")
	}
}

func TestServerStart(t *testing.T) {
	svc, err := anime.NewService([]byte(testQuotes))
	if err != nil {
		t.Fatalf("anime.NewService returned error: %v", err)
	}
	cfg := config.DefaultConfig()
	s, err := NewServer(svc, cfg, "0", "127.0.0.1")
	if err != nil {
		t.Fatalf("NewServer returned error: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.Start()
	}()

	select {
	case err := <-errCh:
		t.Fatalf("Start returned early: %v", err)
	case <-time.After(200 * time.Millisecond):
		// Server is listening; leave it running for the test process lifetime.
	}
}

func TestServerPortUsesTLS(t *testing.T) {
	tests := []struct {
		name       string
		ports      []string
		port       string
		sslEnabled bool
		want       bool
	}{
		{name: "TLS disabled", ports: []string{"80", "443"}, port: "443", want: false},
		{name: "single port HTTPS", ports: []string{"8443"}, port: "8443", sslEnabled: true, want: true},
		{name: "dual port HTTP", ports: []string{"8090", "8443"}, port: "8090", sslEnabled: true, want: false},
		{name: "dual port custom HTTPS", ports: []string{"8090", "8443"}, port: "8443", sslEnabled: true, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := serverPortUsesTLS(test.ports, test.port, test.sslEnabled); got != test.want {
				t.Fatalf("serverPortUsesTLS(%v, %q, %t) = %t, want %t", test.ports, test.port, test.sslEnabled, got, test.want)
			}
		})
	}
}

func TestGraphQLSearchAndOpenAPISpec(t *testing.T) {
	s := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/graphql?query=%7Bquotes%28q%3A%22believe%22%29%7Banime+quote%7D%7D", nil)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Believe it!") {
		t.Fatalf("unexpected GraphQL response: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/server/swagger", nil)
	rec = httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"openapi":"3.1.0"`) {
		t.Fatalf("unexpected OpenAPI response: %d %s", rec.Code, rec.Body.String())
	}
}

func TestLocaleRoutesAndLanguagePreference(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/locales/ar.json", nil)
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Type"), "application/json") || !strings.Contains(response.Body.String(), `"direction": "rtl"`) {
		t.Fatalf("Arabic locale response status=%d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/server/preferences?lang=fr", nil)
	response = httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `<html lang="fr" dir="ltr"`) {
		t.Fatalf("French preference page status=%d body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "Préférences") || !strings.Contains(response.Body.String(), `<option value="fr" selected lang="fr">Français</option>`) {
		t.Fatalf("French language selection was not rendered: %s", response.Body.String())
	}
	cookie := response.Result().Cookies()
	languageCookieFound := false
	for _, item := range cookie {
		if item.Name == "lang" && item.Value == "fr" {
			languageCookieFound = true
		}
	}
	if !languageCookieFound {
		t.Fatalf("explicit lang query did not persist preference: %v", cookie)
	}

	request = httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
	request.Header.Set("Accept-Language", "fr-CA, en;q=0.8")
	response = httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `Automatique (Français)</option>`) || !strings.Contains(response.Body.String(), `<option value="automatic" selected>`) {
		t.Fatalf("automatic language selection status=%d body=%s", response.Code, response.Body.String())
	}
	for _, item := range response.Result().Cookies() {
		if item.Name == "lang" {
			t.Fatalf("automatic language detection wrote a language cookie: %v", response.Result().Cookies())
		}
	}

	s.cfg.Server.I18n.DefaultLanguage = "fr"
	request = httptest.NewRequest(http.MethodGet, "/server/preferences", nil)
	response = httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `<html lang="fr" dir="ltr"`) {
		t.Fatalf("configured default language status=%d body=%s", response.Code, response.Body.String())
	}
	request = httptest.NewRequest(http.MethodGet, "/?lang=fr", nil)
	response = httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	for _, expected := range []string{"Aller au contenu principal", "Accueil", "Toutes les citations", "Informations juridiques et sur le projet", "Confidentialité", "Accepter"} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Errorf("French shared shell is missing %q", expected)
		}
	}
}

func TestSitemapAndLLMSDiscoveryUseRequestOriginAndRouteRegistry(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
	request.Host = "example.com"
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	body := response.Body.String()
	for _, expected := range []string{"<loc>http://example.com/</loc>", "http://example.com/server/help/mcp", "http://example.com/server/docs/swagger"} {
		if !strings.Contains(body, expected) {
			t.Errorf("sitemap missing %q: %s", expected, body)
		}
	}
	for _, forbidden := range []string{"/server/contact", "/server/preferences/tokens", "/api/v1/"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("sitemap contains forbidden route %q", forbidden)
		}
	}

	request = httptest.NewRequest(http.MethodGet, "/.well-known/llms.txt", nil)
	request.Host = "example.com"
	response = httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "MCP: http://example.com/mcp") || !strings.Contains(response.Body.String(), "GET /api/v1/quotes") || strings.Contains(response.Body.String(), "/server/metrics") {
		t.Fatalf("llms response status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestSecurityTxtLegacyAliasIsNotServed(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/security.txt", nil)
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("legacy security.txt alias status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestPublicFeedsRemainFixedXMLAndCanBeEmpty(t *testing.T) {
	s := newTestServer(t)
	for _, test := range []struct {
		path        string
		contentType string
		root        string
	}{
		{path: "/feed.xml", contentType: "application/atom+xml", root: "<feed"},
		{path: "/rss.xml", contentType: "application/rss+xml", root: "<rss"},
	} {
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		request.Header.Set("Accept", "text/plain")
		response := httptest.NewRecorder()
		s.router.ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Type"), test.contentType) || !strings.Contains(response.Body.String(), test.root) {
			t.Errorf("%s status=%d type=%q body=%s", test.path, response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
	}
}

func TestOfflinePageCachePreferencesAreIsolated(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(&http.Cookie{Name: "theme", Value: "dark"})
	request.AddCookie(&http.Cookie{Name: "lang", Value: "en"})
	request.AddCookie(&http.Cookie{Name: "cookie_consent", Value: "accepted"})
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("X-Offline-Cache") != "public" {
		t.Fatalf("public page status=%d cache=%q", response.Code, response.Header().Get("X-Offline-Cache"))
	}
	cacheKey := response.Header().Get("X-Offline-Cache-Key")
	if cacheKey == "" || !strings.Contains(response.Body.String(), `data-offline-cache-key="`+cacheKey+`"`) {
		t.Fatalf("offline key missing or not rendered: header=%q", cacheKey)
	}
	variants := []struct {
		name   string
		cookie *http.Cookie
		header string
	}{
		{name: "theme", cookie: &http.Cookie{Name: "theme", Value: "light"}},
		{name: "language", cookie: &http.Cookie{Name: "lang", Value: "fr"}},
		{name: "consent", cookie: &http.Cookie{Name: "cookie_consent", Value: "declined"}},
		{name: "ccpa-consent", cookie: &http.Cookie{Name: "ccpa_opt_out", Value: "true"}},
		{name: "accept-language", header: "fr"},
	}
	for _, variant := range variants {
		t.Run(variant.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			for name, value := range map[string]string{"theme": "dark", "lang": "en", "cookie_consent": "accepted", "ccpa_opt_out": "false"} {
				if variant.cookie == nil || variant.cookie.Name != name {
					req.AddCookie(&http.Cookie{Name: name, Value: value})
				}
			}
			if variant.cookie != nil {
				req.AddCookie(variant.cookie)
			}
			if variant.header != "" {
				req.Header.Set("Accept-Language", variant.header)
			}
			if got := offlineCachePreferenceKey(req, resolvedTheme(req, s.cfg.WebUI.Theme), s.resolvedLanguage(req)); got == cacheKey {
				t.Fatalf("variant reused preference cache key %q", got)
			}
		})
	}
	private := httptest.NewRequest(http.MethodGet, "/", nil)
	private.AddCookie(&http.Cookie{Name: "session", Value: "user-session"})
	privateResponse := httptest.NewRecorder()
	s.router.ServeHTTP(privateResponse, private)
	if privateResponse.Header().Get("X-Offline-Cache") != "" || privateResponse.Header().Get("X-Offline-Cache-Key") != "" {
		t.Fatalf("session page marked public: headers=%v", privateResponse.Header())
	}
	mainJS, err := staticFS.ReadFile("static/js/main.js")
	if err != nil {
		t.Fatalf("read embedded main.js: %v", err)
	}
	for _, expected := range []string{"SET_OFFLINE_PROFILE", "offline-strings.json?lang=", "encodeURIComponent(strings.dir)"} {
		if !strings.Contains(string(mainJS), expected) {
			t.Errorf("main.js missing offline language profile rule %q", expected)
		}
	}
}
