package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestOwnerTokenIssueAndLinkedTokenRoutes(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences/tokens/primary", nil)
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("issue status=%d body=%s", response.Code, response.Body.String())
	}
	var issued struct {
		Data struct {
			OwnerToken string `json:"owner_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &issued); err != nil || !validOwnerTokenFormat(issued.Data.OwnerToken) {
		t.Fatalf("issued token response invalid: %v", err)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/tokens", nil)
	request.Header.Set("Authorization", "Bearer "+issued.Data.OwnerToken)
	response = httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"tokens"`) {
		t.Fatalf("token list status=%d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences/tokens", strings.NewReader(`{"name":"test client","expiry":"30d"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+issued.Data.OwnerToken)
	response = httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"name":"test client"`) {
		t.Fatalf("linked token creation status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestOwnerTokenWebIssueUsesOneTimeViewCookie(t *testing.T) {
	s := newTestServer(t)
	issueRequest := httptest.NewRequest(http.MethodPost, "http://example.com/server/preferences/token/create", strings.NewReader(url.Values{"csrf_token": {s.csrfToken(time.Now())}}.Encode()))
	issueRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	issueRequest.Header.Set("Origin", "http://example.com")
	issued := httptest.NewRecorder()
	s.router.ServeHTTP(issued, issueRequest)
	if issued.Code != http.StatusSeeOther || issued.Header().Get("Location") != "/server/preferences/tokens#primary" {
		t.Fatalf("web issue status=%d location=%q", issued.Code, issued.Header().Get("Location"))
	}
	var ownerCookie, viewCookie *http.Cookie
	for _, cookie := range issued.Result().Cookies() {
		switch cookie.Name {
		case ownerTokenCookieName:
			ownerCookie = cookie
		case ownerTokenViewCookieName():
			viewCookie = cookie
		}
	}
	if ownerCookie == nil || !validOwnerTokenFormat(ownerCookie.Value) || !ownerCookie.HttpOnly || !ownerCookie.Secure || ownerCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("owner cookie attributes are incomplete: %+v", ownerCookie)
	}
	if viewCookie == nil || viewCookie.Value != "primary" || !viewCookie.HttpOnly || !viewCookie.Secure || viewCookie.SameSite != http.SameSiteStrictMode || viewCookie.Path != "/server/preferences/tokens" || viewCookie.MaxAge != int(ownerTokenViewCookieLifetime.Seconds()) {
		t.Fatalf("one-time primary view cookie attributes are incomplete: %+v", viewCookie)
	}

	pageRequest := httptest.NewRequest(http.MethodGet, "http://example.com/server/preferences/tokens", nil)
	pageRequest.AddCookie(ownerCookie)
	pageRequest.AddCookie(viewCookie)
	page := httptest.NewRecorder()
	s.router.ServeHTTP(page, pageRequest)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), ownerCookie.Value) {
		t.Fatalf("redirected token page did not show the issued primary token: status=%d", page.Code)
	}
	viewCookieCleared := false
	for _, cookie := range page.Result().Cookies() {
		if cookie.Name == viewCookie.Name && cookie.MaxAge < 0 {
			viewCookieCleared = true
		}
	}
	if !viewCookieCleared {
		t.Fatal("token page did not consume the one-time view cookie")
	}

	maskedRequest := httptest.NewRequest(http.MethodGet, "http://example.com/server/preferences/tokens", nil)
	maskedRequest.AddCookie(ownerCookie)
	masked := httptest.NewRecorder()
	s.router.ServeHTTP(masked, maskedRequest)
	if masked.Code != http.StatusOK || strings.Contains(masked.Body.String(), ownerCookie.Value) {
		t.Fatal("a later token page load showed the primary token again")
	}
}

func TestOwnerTokenCookiesOmitSecureOnI2PRequests(t *testing.T) {
	for _, test := range []struct {
		host       string
		wantSecure bool
	}{
		{host: "service.i2p"},
		{host: "service.i2p:8080"},
		{host: "example.com", wantSecure: true},
	} {
		t.Run(test.host, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "http://"+test.host+"/server/preferences/tokens", nil)
			if got := ownerTokenCookieSecure(request); got != test.wantSecure {
				t.Fatalf("ownerTokenCookieSecure(%q)=%t, want %t", test.host, got, test.wantSecure)
			}
		})
	}
}

func TestPrimaryTokenRevocationRequiresLastFourAndDeletesOwner(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/preferences/tokens/primary", nil)
	issued := httptest.NewRecorder()
	s.router.ServeHTTP(issued, request)
	if issued.Code != http.StatusCreated {
		t.Fatalf("issue status=%d body=%s", issued.Code, issued.Body.String())
	}
	var result struct {
		Data struct {
			OwnerToken string `json:"owner_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(issued.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	token := result.Data.OwnerToken
	if !validOwnerTokenFormat(token) {
		t.Fatal("primary token has invalid format")
	}
	identity, ok := s.resolveOwnerToken(t.Context(), token)
	if !ok {
		t.Fatal("issued primary token could not be resolved")
	}

	for _, confirmation := range []string{"bad!", token[len(token)-4:]} {
		body, _ := json.Marshal(map[string]string{"confirm": confirmation})
		request := httptest.NewRequest(http.MethodDelete, "/api/v1/server/preferences/tokens/primary", strings.NewReader(string(body)))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		s.router.ServeHTTP(response, request)
		if confirmation == "bad!" {
			if response.Code != http.StatusBadRequest {
				t.Fatalf("wrong confirmation status=%d body=%s", response.Code, response.Body.String())
			}
			if _, stillValid := s.resolveOwnerToken(t.Context(), token); !stillValid {
				t.Fatal("wrong confirmation deleted the owner")
			}
			continue
		}
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"tokens":1`) || !strings.Contains(response.Body.String(), `"resources":0`) {
			t.Fatalf("revoke status=%d body=%s", response.Code, response.Body.String())
		}
	}
	if _, ok := s.resolveOwnerToken(t.Context(), token); ok {
		t.Fatal("revoked owner token remained valid")
	}
	var events int
	if err := s.database.SQL.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE category='token' AND action='token.revoked' AND target_id=? AND details LIKE '%"scope":"owner"%' AND details LIKE '%"source":"api"%'`, identity.OwnerID).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 1 {
		t.Fatalf("owner revocation audit event count=%d, want 1", events)
	}
}

func TestPrimaryTokenRevocationWebClearsBrowserCredential(t *testing.T) {
	s := newTestServer(t)
	token, ownerID, _, err := s.createOwnerPrimary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pageRequest := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	pageRequest.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: token})
	page := httptest.NewRecorder()
	s.router.ServeHTTP(page, pageRequest)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `action="/server/preferences/token/revoke"`) {
		t.Fatalf("token page status=%d body=%s", page.Code, page.Body.String())
	}

	form := url.Values{"csrf_token": {s.csrfToken(time.Now())}, "confirm": {token[len(token)-4:]}}
	request := httptest.NewRequest(http.MethodPost, "/server/preferences/token/revoke", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", "http://example.com")
	request.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: token})
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/server/preferences/tokens" || response.Header().Get("Clear-Site-Data") != `"storage"` {
		t.Fatalf("web revoke status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
	cleared := false
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == ownerTokenCookieName && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("web revoke did not clear the primary owner cookie")
	}
	var owners int
	if err := s.database.SQL.QueryRow(`SELECT COUNT(*) FROM owners WHERE id=?`, ownerID).Scan(&owners); err != nil {
		t.Fatal(err)
	}
	if owners != 0 {
		t.Fatal("web revoke did not delete the owner")
	}
}

func TestOwnerTokenRoutesAreNotMCPTools(t *testing.T) {
	for _, tool := range mcpToolRegistry() {
		if strings.Contains(strings.ToLower(tool.Name), "token") {
			t.Errorf("token management exposed as MCP tool %q", tool.Name)
		}
	}
	paths := openAPIDocument()["paths"].(map[string]interface{})
	for path, raw := range paths {
		if !strings.Contains(path, "/preferences/tokens") {
			continue
		}
		for _, operation := range raw.(map[string]interface{}) {
			if operation.(map[string]interface{})["x-mcp-enabled"] == true {
				t.Errorf("token management operation %s exposed as MCP tool", path)
			}
		}
	}
}

func TestMCPRequiresBearerAuthenticationBeforeProtocolChecks(t *testing.T) {
	s := newTestServer(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" || !strings.Contains(response.Body.String(), `"error"`) {
		t.Fatalf("unauthenticated MCP response status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
}

func TestOwnerTokenCookieMaxAgeUsesConfiguredDuration(t *testing.T) {
	for value, want := range map[string]time.Duration{"1y": 365 * 24 * time.Hour, "30d": 30 * 24 * time.Hour, "2h": 2 * time.Hour, "invalid": 365 * 24 * time.Hour} {
		if got := ownerTokenCookieMaxAge(value); got != want {
			t.Errorf("ownerTokenCookieMaxAge(%q)=%s, want %s", value, got, want)
		}
	}
}

func TestLegacyOwnerCookieMigratesAndExpiresAfterConfiguredWindow(t *testing.T) {
	s := newTestServer(t)
	var migrationStartedAt string
	if err := s.database.SQL.QueryRow(`SELECT value FROM config WHERE key = ?`, ownerTokenLegacyMigrationStartedKey).Scan(&migrationStartedAt); err != nil {
		t.Fatalf("migration window was not initialized at server startup: %v", err)
	}
	if _, err := strconv.ParseInt(migrationStartedAt, 10, 64); err != nil {
		t.Fatalf("migration window start %q is not a Unix timestamp: %v", migrationStartedAt, err)
	}
	token, _, _, err := s.createOwnerPrimary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	request.AddCookie(&http.Cookie{Name: ownerTokenLegacyCookieName, Value: token})
	response := httptest.NewRecorder()
	if identity, ok := s.ownerCookieIdentity(response, request); !ok || identity.Kind != "primary" {
		t.Fatal("valid legacy owner cookie was not accepted during its migration window")
	}
	var migrated, clearedLegacy bool
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == ownerTokenCookieName && cookie.Value == token && cookie.MaxAge > 0 {
			migrated = true
		}
		if cookie.Name == ownerTokenLegacyCookieName && cookie.MaxAge < 0 {
			clearedLegacy = true
		}
	}
	if !migrated || !clearedLegacy {
		t.Fatalf("legacy cookie migration cookies = %#v", response.Result().Cookies())
	}
	startedAt := time.Now().Add(-ownerTokenCookieMaxAge(s.cfg.Server.Tokens.CookieMaxAge)).Unix() - 1
	if _, err := s.database.SQL.Exec(`INSERT OR REPLACE INTO config (key, value, type, updated_at) VALUES (?, ?, 'integer', ?)`, ownerTokenLegacyMigrationStartedKey, strconv.FormatInt(startedAt, 10), startedAt); err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	request.AddCookie(&http.Cookie{Name: ownerTokenLegacyCookieName, Value: token})
	response = httptest.NewRecorder()
	if _, ok := s.ownerCookieIdentity(response, request); ok {
		t.Fatal("legacy owner cookie remained accepted after the migration window")
	}
	if got := response.Result().Cookies(); len(got) != 1 || got[0].Name != ownerTokenLegacyCookieName || got[0].MaxAge >= 0 {
		t.Fatalf("expired legacy owner cookie was not cleared: %#v", got)
	}

	request = httptest.NewRequest(http.MethodGet, "/server/preferences/tokens", nil)
	request.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: "invalid"})
	response = httptest.NewRecorder()
	if _, ok := s.ownerCookieIdentity(response, request); ok {
		t.Fatal("invalid canonical owner cookie was accepted")
	}
	if got := response.Result().Cookies(); len(got) != 1 || got[0].Name != ownerTokenCookieName || got[0].MaxAge >= 0 {
		t.Fatalf("invalid canonical owner cookie was not cleared: %#v", got)
	}
}

func TestOwnerTokenAPIRejectsCookieAuthentication(t *testing.T) {
	s := newTestServer(t)
	token, _, _, err := s.createOwnerPrimary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/tokens", nil)
	request.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: token})
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("API accepted owner cookie without bearer token: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestOwnerTokenAPIManagementLifecycle(t *testing.T) {
	s := newTestServer(t)
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		s.router.ServeHTTP(response, req)
		return response
	}
	var primaryResponse struct {
		Data struct {
			OwnerToken string `json:"owner_token"`
		} `json:"data"`
	}
	response := request(http.MethodPost, "/api/v1/server/preferences/tokens/primary", "", "")
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &primaryResponse) != nil || !validOwnerTokenFormat(primaryResponse.Data.OwnerToken) {
		t.Fatalf("primary issuance status=%d", response.Code)
	}
	primary := primaryResponse.Data.OwnerToken
	if response = request(http.MethodPost, "/api/v1/server/preferences/tokens/primary", primary, ""); response.Code != http.StatusConflict {
		t.Fatalf("duplicate primary issuance status=%d, want %d", response.Code, http.StatusConflict)
	}

	var linkedResponse struct {
		Data struct {
			Token    string `json:"token"`
			Metadata struct {
				ID int64 `json:"id"`
			} `json:"metadata"`
		} `json:"data"`
	}
	response = request(http.MethodPost, "/api/v1/server/preferences/tokens", primary, `{"name":"test client","expiry":"never"}`)
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &linkedResponse) != nil || linkedResponse.Data.Metadata.ID < 1 || !validOwnerTokenFormat(linkedResponse.Data.Token) {
		t.Fatalf("linked token creation status=%d", response.Code)
	}
	linked := linkedResponse.Data.Token
	id := strconv.FormatInt(linkedResponse.Data.Metadata.ID, 10)

	response = request(http.MethodPost, "/api/v1/server/preferences/tokens/primary/reveal", primary, "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"token":"`+primary+`"`) {
		t.Fatalf("primary reveal status=%d", response.Code)
	}
	response = request(http.MethodPost, "/api/v1/server/preferences/tokens/primary/rotate", primary, "")
	var rotatedPrimary struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &rotatedPrimary) != nil || !validOwnerTokenFormat(rotatedPrimary.Data.Token) || rotatedPrimary.Data.Token == primary {
		t.Fatalf("primary rotation status=%d", response.Code)
	}
	primary = rotatedPrimary.Data.Token
	if response = request(http.MethodGet, "/api/v1/server/preferences/tokens", linked, ""); response.Code != http.StatusForbidden {
		t.Fatalf("linked token management status=%d, want %d", response.Code, http.StatusForbidden)
	}

	response = request(http.MethodPost, "/api/v1/server/preferences/tokens/"+id+"/reveal", primary, "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"token":"`+linked+`"`) {
		t.Fatalf("linked token reveal status=%d", response.Code)
	}
	response = request(http.MethodPost, "/api/v1/server/preferences/tokens/"+id+"/rotate", primary, "")
	var rotatedLinked struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &rotatedLinked) != nil || !validOwnerTokenFormat(rotatedLinked.Data.Token) || rotatedLinked.Data.Token == linked {
		t.Fatalf("linked token rotation status=%d", response.Code)
	}

	response = request(http.MethodPatch, "/api/v1/server/preferences/tokens/"+id, primary, `{"name":"renamed client","expiry":"7d"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("linked token update status=%d", response.Code)
	}
	response = request(http.MethodPatch, "/api/v1/server/preferences/tokens/"+id, primary, `{"expiry":"yesterday"}`)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid linked token expiry status=%d, want %d", response.Code, http.StatusBadRequest)
	}
	response = request(http.MethodDelete, "/api/v1/server/preferences/tokens/"+id, primary, "")
	if response.Code != http.StatusOK {
		t.Fatalf("linked token revoke status=%d", response.Code)
	}
	response = request(http.MethodDelete, "/api/v1/server/preferences/tokens/"+id, primary, "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("repeated linked token revoke status=%d, want %d", response.Code, http.StatusNotFound)
	}
}
