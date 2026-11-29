package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAuthRequiresBearerHeader(t *testing.T) {
	unauthorizedCalls := 0
	handler := Auth("test-token", false, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), func(*http.Request) { unauthorizedCalls++ })
	for _, test := range []struct {
		name, query, authorization string
		want                       int
	}{
		{name: "missing", want: http.StatusUnauthorized},
		{name: "query token forbidden", query: "?token=test-token", want: http.StatusUnauthorized},
		{name: "wrong", authorization: "Bearer other", want: http.StatusUnauthorized},
		{name: "valid", authorization: "Bearer test-token", want: http.StatusNoContent},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/metrics"+test.query, nil)
			if test.authorization != "" {
				request.Header.Set("Authorization", test.authorization)
			}
			handler.ServeHTTP(recorder, request)
			if recorder.Code != test.want {
				t.Fatalf("status = %d, want %d", recorder.Code, test.want)
			}
		})
	}
	if unauthorizedCalls != 3 {
		t.Fatalf("unauthorized callback count = %d, want 3", unauthorizedCalls)
	}
}

func TestMiddlewareExportsMetricsAndSanitizedLoki(t *testing.T) {
	m := New("1.0", "abc", "today", time.Now(), 10, "", 1)
	m.Configure(false, false)
	handler := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/items/123?token=secret", nil))
	metricsOutput := httptest.NewRecorder()
	m.Handler().ServeHTTP(metricsOutput, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(metricsOutput.Body.String(), `path="/api/v1/items/:id"`) {
		t.Fatalf("normalized path missing from exposition: %s", metricsOutput.Body.String())
	}
	loki := httptest.NewRecorder()
	m.LokiHandler(time.Hour).ServeHTTP(loki, httptest.NewRequest(http.MethodGet, "/metrics/loki", nil))
	if strings.Contains(loki.Body.String(), "secret") || !strings.Contains(loki.Body.String(), "/api/v1/items/:id") {
		t.Fatalf("unexpected Loki stream: %s", loki.Body.String())
	}
}
