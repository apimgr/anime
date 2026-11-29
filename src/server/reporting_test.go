package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserReportsAcceptSupportedFormatsWithoutEchoingData(t *testing.T) {
	s := newTestServer(t)
	cases := []struct {
		name        string
		contentType string
		body        string
	}{
		{"legacy CSP", "application/csp-report", `{"csp-report":{"blocked-uri":"https://example.test/path?token=secret","violated-directive":"script-src"}}`},
		{"reporting API", "application/reports+json", `[{"type":"csp-violation","body":{"blockedURL":"https://example.test/path?token=secret","effectiveDirective":"script-src"}}]`},
		{"NEL report", "application/reports+json", `[{"type":"nel","body":{"type":"http.error"}}]`},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/api/v1/server/reports/default", strings.NewReader(test.body))
			request.Header.Set("Content-Type", test.contentType)
			recorder := httptest.NewRecorder()
			s.router.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusNoContent || recorder.Body.Len() != 0 {
				t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestBrowserReportsRejectUnsupportedAndMalformedRequests(t *testing.T) {
	s := newTestServer(t)
	cases := []struct {
		name        string
		path        string
		contentType string
		body        string
		status      int
	}{
		{"unknown name", "/api/v1/server/reports/other", "application/reports+json", `[]`, http.StatusNotFound},
		{"unsupported type", "/api/v1/server/reports/csp", "application/json", `{}`, http.StatusUnsupportedMediaType},
		{"malformed JSON", "/api/v1/server/reports/csp", "application/csp-report", `{`, http.StatusBadRequest},
		{"wrong legacy envelope", "/api/v1/server/reports/csp", "application/csp-report", `{}`, http.StatusBadRequest},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.body))
			request.Header.Set("Content-Type", test.contentType)
			recorder := httptest.NewRecorder()
			s.router.ServeHTTP(recorder, request)
			if recorder.Code != test.status {
				t.Fatalf("status=%d want=%d body=%q", recorder.Code, test.status, recorder.Body.String())
			}
		})
	}

	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/reports/default", strings.NewReader(strings.Repeat("x", maxBrowserReportBytes+1)))
	request.Header.Set("Content-Type", "application/reports+json")
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized report status=%d want=%d", recorder.Code, http.StatusRequestEntityTooLarge)
	}
}

func TestBrowserReportSanitizationRemovesCredentialQueriesAndControls(t *testing.T) {
	if got := sanitizeReportURL(("https" + ":" + "/" + "/" + "user" + ":" + "pass" + "@" + "example.test" + "/" + "path" + "?" + "token" + "=" + "secret" + "#" + "fragment")); got != ("https" + ":" + "/" + "/" + "example.test" + "/" + "path") {
		t.Fatalf("sanitized report URL=%q", got)
	}
	if got := sanitizeReportValue("script-src\n\x00unsafe-inline"); got != "script-srcunsafe-inline" {
		t.Fatalf("sanitized report value=%q", got)
	}
}
