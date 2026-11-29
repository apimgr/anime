package server

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/apimgr/anime/src/common/i18n"
)

func closeAndLog(closer io.Closer, label string) {
	if err := closer.Close(); err != nil {
		log.Printf("%s close failed: %v", label, err)
	}
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.renderStatusError(w, r, http.StatusNotFound)
}

func (s *Server) methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	allow := "GET, HEAD, POST, OPTIONS"
	switch r.URL.Path {
	case "/mcp", "/api/mcp", "/api/v1/server/mcp":
		allow = http.MethodPost
	case "/graphql", "/api/graphql", "/api/v1/server/graphql", "/api/v1/server/contact":
		allow = "GET, POST"
	case "/api/v1/server/preferences", "/server/preferences", "/server/preferences/tokens", "/server/contact":
		allow = "GET, POST"
	}
	w.Header().Set("Allow", allow)
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" || r.URL.Path == "/mcp" || r.URL.Path == "/graphql" {
		writeProblem(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.renderStatusError(w, r, http.StatusMethodNotAllowed)
}

func (s *Server) renderStatusError(w http.ResponseWriter, r *http.Request, status int) {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	if wantsHTML(r) {
		language := s.resolvedLanguage(r)
		breadcrumbURL := "/"
		breadcrumbLabel := i18n.Translate(language, "nav.home")
		if strings.HasPrefix(r.URL.Path, "/server/security/") {
			breadcrumbURL = "/server/security"
			breadcrumbLabel = i18n.Translate(language, "info.security.title")
		}
		message := i18n.Translate(language, statusTranslationKey(status))
		data := map[string]interface{}{
			"Title": message, "Description": i18n.Translate(language, "info.error.page_description"),
			"ContentTemplate": "error-content", "Page": "error", "Version": Version,
			"ErrorStatus": status, "ErrorMessage": message,
			"ErrorBreadcrumbURL": breadcrumbURL, "ErrorBreadcrumbLabel": breadcrumbLabel,
		}
		if err := s.renderPageWithStatus(w, r, data, status); err != nil {
			log.Printf("Error rendering %d page: %v", status, err)
		}
		return
	}
	writeFallbackError(w, r, status)
}

func statusTranslationKey(status int) string {
	keys := map[int]string{
		http.StatusBadRequest: "errors.status.bad_request", http.StatusUnauthorized: "errors.status.unauthorized",
		http.StatusForbidden: "errors.status.forbidden", http.StatusNotFound: "errors.status.not_found",
		http.StatusConflict:         "errors.status.conflict",
		http.StatusMethodNotAllowed: "errors.status.method_not_allowed", http.StatusRequestTimeout: "errors.status.request_timeout",
		http.StatusRequestEntityTooLarge: "errors.status.payload_too_large", http.StatusUnsupportedMediaType: "errors.status.unsupported_media_type",
		http.StatusTooManyRequests: "errors.status.too_many_requests", http.StatusInternalServerError: "errors.status.internal_server_error",
		http.StatusBadGateway: "errors.status.bad_gateway", http.StatusServiceUnavailable: "errors.status.service_unavailable",
		http.StatusGatewayTimeout: "errors.status.gateway_timeout",
	}
	if key, ok := keys[status]; ok {
		return key
	}
	return "errors.status.internal_server_error"
}

func (s *Server) recoverRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("Panic recovered: %v", recovered)
				s.renderStatusError(w, r, http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func wantsHTML(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/api") || strings.HasPrefix(r.URL.Path, "/graphql") {
		return false
	}
	accept := r.Header.Get("Accept")
	return accept == "" || strings.Contains(accept, "text/html")
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json")
}

func writeFallbackError(w http.ResponseWriter, r *http.Request, status int) {
	if strings.Contains(r.Header.Get("Accept"), "text/plain") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(http.StatusText(status) + "\n"))
		return
	}
	if wantsJSON(r) {
		code := map[int]string{
			http.StatusBadRequest: "BAD_REQUEST", http.StatusUnauthorized: "UNAUTHORIZED",
			http.StatusForbidden: "FORBIDDEN", http.StatusNotFound: "NOT_FOUND",
			http.StatusMethodNotAllowed: "METHOD_NOT_ALLOWED", http.StatusConflict: "CONFLICT",
			http.StatusTooManyRequests: "RATE_LIMITED", http.StatusInternalServerError: "SERVER_ERROR",
			http.StatusServiceUnavailable: "MAINTENANCE",
		}[status]
		if code == "" {
			code = "SERVER_ERROR"
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"ok": false, "error": code, "message": http.StatusText(status),
		})
		return
	}
	if !wantsHTML(r) {
		w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"type": "about:blank", "title": http.StatusText(status), "status": status,
		})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte("<!doctype html><html><head><title>" + http.StatusText(status) + "</title></head><body><main><h1>" + http.StatusText(status) + "</h1></main></body></html>"))
}
