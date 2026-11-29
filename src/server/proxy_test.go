package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apimgr/anime/src/config"
)

func TestRequestAddressMiddlewareResolvesOnlyTrustedProxyHeaders(t *testing.T) {
	server := &Server{cfg: &config.Config{Server: config.ServerSettings{TrustedProxies: config.TrustedProxiesConfig{Additional: []string{"203.0.113.0/24"}, ClientIPHeader: "auto"}}}}
	server.trustedProxies = newTrustedProxyResolver(server.cfg.Server.TrustedProxies, "127.0.0.1")
	handler := server.requestAddressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(resolvedClientIP(r)))
	}))

	trusted := httptest.NewRequest(http.MethodGet, "/", nil)
	trusted.RemoteAddr = "203.0.113.10:443"
	trusted.Header.Set("X-Forwarded-For", "198.51.100.20, 192.0.2.44")
	trustedResponse := httptest.NewRecorder()
	handler.ServeHTTP(trustedResponse, trusted)
	if got := trustedResponse.Body.String(); got != "192.0.2.44" {
		t.Fatalf("trusted proxy client IP = %q, want nearest untrusted hop", got)
	}

	untrusted := httptest.NewRequest(http.MethodGet, "/", nil)
	untrusted.RemoteAddr = "198.51.100.10:443"
	untrusted.Header.Set("X-Forwarded-For", "192.0.2.44")
	untrustedResponse := httptest.NewRecorder()
	handler.ServeHTTP(untrustedResponse, untrusted)
	if got := untrustedResponse.Body.String(); got != "198.51.100.10" {
		t.Fatalf("untrusted peer client IP = %q, want TCP peer", got)
	}
}

func TestRequestAddressMiddlewareHonorsPinnedForwardedHeader(t *testing.T) {
	resolver := newTrustedProxyResolver(config.TrustedProxiesConfig{Additional: []string{"203.0.113.10"}, ClientIPHeader: "X-Real-IP"}, "127.0.0.1")
	server := &Server{cfg: &config.Config{Server: config.ServerSettings{TrustedProxies: config.TrustedProxiesConfig{Additional: []string{"203.0.113.10"}, ClientIPHeader: "X-Real-IP"}}}, trustedProxies: resolver}
	handler := server.requestAddressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(resolvedClientIP(r)))
	}))
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "203.0.113.10:443"
	request.Header.Set("X-Forwarded-For", "192.0.2.1")
	request.Header.Set("X-Real-IP", "198.51.100.7")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if got := response.Body.String(); got != "198.51.100.7" {
		t.Fatalf("pinned client IP = %q, want X-Real-IP", got)
	}
}
