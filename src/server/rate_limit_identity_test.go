package server

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientRateLimitScopeUsesStableIdentities(t *testing.T) {
	request := httptest.NewRequest("GET", "/api/v1/quotes", nil)
	if got := clientRateLimitScope(request, "203.0.113.7", ownerTokenIdentity{}, false, ""); got != "ip:203.0.113.7" {
		t.Fatalf("anonymous scope = %q", got)
	}
	identity := ownerTokenIdentity{TokenID: 42, Prefix: "visible-prefix"}
	if got := clientRateLimitScope(request, "203.0.113.7", identity, true, ""); got != "token:42" {
		t.Fatalf("owner-token scope = %q", got)
	}
	if got := clientRateLimitScope(request, "203.0.113.7", ownerTokenIdentity{}, false, "operator-secret"); !strings.HasPrefix(got, "token:operator-") || strings.Contains(got, "operator-secret") {
		t.Fatalf("operator scope exposes or misidentifies the token: %q", got)
	}
}

func TestBrowserReportsAlwaysUsePerIPRateLimitScope(t *testing.T) {
	request := httptest.NewRequest("POST", "/api/v1/server/reports/csp", nil)
	identity := ownerTokenIdentity{TokenID: 42}
	if got := routeRateLimitScope(request, "203.0.113.7", identity, true, ""); got != "ip:203.0.113.7" {
		t.Fatalf("owner-token report scope = %q", got)
	}
	if got := routeRateLimitScope(request, "tor:987654", identity, true, ""); got != "ip:tor:987654" {
		t.Fatalf("Tor report scope = %q", got)
	}
}

func TestTorRateLimitScopeUsesCircuitOrSentinel(t *testing.T) {
	request := httptest.NewRequest("GET", "/api/v1/quotes", nil)
	request = request.WithContext(context.WithValue(request.Context(), overlayNetworkContextKey{}, "tor"))
	if got := clientRateLimitScope(request, "127.0.0.1", ownerTokenIdentity{TokenID: 42}, true, ""); got != "tor" {
		t.Fatalf("Tor fallback scope = %q", got)
	}
	request = request.WithContext(context.WithValue(request.Context(), torCircuitIDContextKey{}, "987654"))
	if got := clientRateLimitScope(request, "127.0.0.1", ownerTokenIdentity{TokenID: 42}, true, ""); got != "tor:987654" {
		t.Fatalf("Tor circuit scope = %q", got)
	}
}

func TestResolvedClientIPUsesTorIdentity(t *testing.T) {
	request := httptest.NewRequest("GET", "/", nil)
	request.RemoteAddr = "[fc00::1234]:80"
	request = request.WithContext(context.WithValue(request.Context(), overlayNetworkContextKey{}, "tor"))
	if got := resolvedClientIP(request); got != "tor" {
		t.Fatalf("Tor fallback identity = %q", got)
	}
	request = request.WithContext(context.WithValue(request.Context(), torCircuitIDContextKey{}, "4660"))
	if got := resolvedClientIP(request); got != "tor:4660" {
		t.Fatalf("Tor circuit identity = %q", got)
	}
}

func TestTorCircuitIDFromProxyAddress(t *testing.T) {
	address := &net.TCPAddr{IP: net.ParseIP("fc00:1111:2222:3333:4444:5555:0000:1234")}
	if got, ok := torCircuitIDFromAddress(address); !ok || got != "4660" {
		t.Fatalf("circuit ID = %q, ok=%t", got, ok)
	}
	for _, address := range []net.Addr{
		&net.TCPAddr{IP: net.ParseIP("127.0.0.1")},
		&net.UnixAddr{Name: "/tmp/proxy.sock", Net: "unix"},
	} {
		if got, ok := torCircuitIDFromAddress(address); ok {
			t.Errorf("address %v returned circuit ID %q", address, got)
		}
	}
}
