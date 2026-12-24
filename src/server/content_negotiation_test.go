package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrefersPlainText(t *testing.T) {
	tests := []struct {
		accept string
		want   bool
	}{
		{"text/plain", true},
		{"text/plain;q=0.9, text/html;q=0.2", false},
		{"text/html,application/xhtml+xml,*/*;q=0.8", false},
		{"text/plain;q=0, text/html", false},
		{"application/json, text/plain", false},
		{"application/jsonp", false},
		{"*/*", false},
	}
	for _, test := range tests {
		if got := prefersPlainText(test.accept); got != test.want {
			t.Errorf("prefersPlainText(%q) = %t, want %t", test.accept, got, test.want)
		}
	}
}

func TestAcceptsMediaType(t *testing.T) {
	for _, test := range []struct {
		accept string
		want   bool
	}{
		{"application/json", true},
		{"application/json; charset=utf-8", true},
		{"text/html, application/json;q=0.5", true},
		{"application/json;q=0", false},
		{"application/json-seq", false},
		{"*/*", false},
	} {
		if got := acceptsMediaType(test.accept, "application/json"); got != test.want {
			t.Errorf("acceptsMediaType(%q) = %t, want %t", test.accept, got, test.want)
		}
	}
}

func TestContentNegotiationConvertsJSONAndHTML(t *testing.T) {
	for _, test := range []struct {
		name        string
		contentType string
		body        string
		want        string
	}{
		{"API JSON", "application/json", `{"ok":true,"data":{"anime":"Naruto","quote":"Believe it"}}`, "anime: Naruto\nquote: Believe it"},
		{"API JSON with empty array", "application/json", `{"ok":true,"data":{"entries":[]}}`, "entries: []"},
		{"SSR HTML", "text/html; charset=utf-8", "<!doctype html><html><body><h1>Anime quotes</h1><script>ignored()</script></body></html>", "Anime quotes"},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := contentNegotiationMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", test.contentType)
				_, _ = w.Write([]byte(test.body))
			}))
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.Header.Set("Accept", "text/plain")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if got := response.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
				t.Fatalf("Content-Type = %q", got)
			}
			if !strings.Contains(response.Body.String(), test.want) {
				t.Fatalf("body %q does not contain %q", response.Body.String(), test.want)
			}
		})
	}
}

func TestContentNegotiationHonorsExplicitMediaTypePriority(t *testing.T) {
	for _, test := range []struct {
		name      string
		path      string
		accept    string
		userAgent string
		wantType  string
		wantBody  string
	}{
		{"json overrides text", "/api/v1/quotes", "application/json, text/plain", "curl/8.0", "application/json", `"ok":true`},
		{"text overrides client detection", "/api/v1/quotes", "text/plain", "Mozilla/5.0", "text/plain", "anime: Naruto"},
		{"api curl gets text by detection", "/api/v1/quotes", "", "curl/8.0", "text/plain", "anime: Naruto"},
		{"empty user agent keeps API JSON", "/api/v1/quotes", "", "", "application/json", `"ok":true`},
		{"text browser keeps frontend HTML", "/quotes", "", "w3m/0.5", "text/html", "<h1>Quotes</h1>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := contentNegotiationMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/api/") {
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					_, _ = w.Write([]byte(`{"ok":true,"data":{"anime":"Naruto"}}`))
					return
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte("<html><body><h1>Quotes</h1></body></html>"))
			}))
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			request.Header.Set("Accept", test.accept)
			request.Header.Set("User-Agent", test.userAgent)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if !strings.HasPrefix(response.Header().Get("Content-Type"), test.wantType) || !strings.Contains(response.Body.String(), test.wantBody) {
				t.Fatalf("type=%q body=%q, want type %q containing %q", response.Header().Get("Content-Type"), response.Body.String(), test.wantType, test.wantBody)
			}
		})
	}
}

func TestAPIErrorPlainTextFormat(t *testing.T) {
	body := jsonAsText([]byte(`{"ok":false,"error":"NOT_FOUND","message":"Resource not found"}`))
	if got, want := string(body), "ERROR: NOT_FOUND: Resource not found\n"; got != want {
		t.Fatalf("plain error = %q, want %q", got, want)
	}
}
