package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAuthCheckValidatesBearerTokensWithoutTouchingOwnerUsage(t *testing.T) {
	s := newTestServer(t)
	ownerToken, _, _, err := s.createOwnerPrimary(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	cookieOnly := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
	cookieOnly.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: ownerToken})
	cookieResponse := httptest.NewRecorder()
	s.router.ServeHTTP(cookieResponse, cookieOnly)
	if cookieResponse.Code != http.StatusUnauthorized {
		t.Fatalf("cookie-only status=%d body=%s", cookieResponse.Code, cookieResponse.Body.String())
	}

	ownerRequest := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
	ownerRequest.Header.Set("Authorization", "Bearer "+ownerToken)
	ownerResponse := httptest.NewRecorder()
	s.router.ServeHTTP(ownerResponse, ownerRequest)
	if ownerResponse.Code != http.StatusOK {
		t.Fatalf("owner check status=%d body=%s", ownerResponse.Code, ownerResponse.Body.String())
	}
	var ownerResult map[string]string
	if err := json.Unmarshal(ownerResponse.Body.Bytes(), &ownerResult); err != nil || ownerResult["kind"] != "owner" {
		t.Fatalf("owner check response=%q err=%v", ownerResponse.Body.String(), err)
	}
	var lastUsed sql.NullInt64
	if err := s.database.SQL.QueryRow(`SELECT last_used_at FROM api_tokens WHERE token_prefix = ?`, ownerToken[:12]).Scan(&lastUsed); err != nil {
		t.Fatal(err)
	}
	if lastUsed.Valid {
		t.Fatalf("auth check changed last_used_at: %d", lastUsed.Int64)
	}

	operatorToken := "test-operator-token"
	s.cfg.Server.Token = operatorToken
	operatorRequest := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
	operatorRequest.Header.Set("Authorization", "Bearer "+operatorToken)
	operatorResponse := httptest.NewRecorder()
	s.router.ServeHTTP(operatorResponse, operatorRequest)
	if operatorResponse.Code != http.StatusOK || !strings.Contains(operatorResponse.Body.String(), `"kind":"operator"`) || strings.Contains(operatorResponse.Body.String(), operatorToken) {
		t.Fatalf("operator check status=%d body=%s", operatorResponse.Code, operatorResponse.Body.String())
	}

	invalidRequest := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
	invalidRequest.Header.Set("Authorization", "Bearer invalid")
	invalidResponse := httptest.NewRecorder()
	s.router.ServeHTTP(invalidResponse, invalidRequest)
	if invalidResponse.Code != http.StatusUnauthorized {
		t.Fatalf("invalid token status=%d body=%s", invalidResponse.Code, invalidResponse.Body.String())
	}
}
