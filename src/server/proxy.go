package server

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/anime/src/config"
)

type requestAddressContextKey struct{}

type requestAddress struct {
	peer     netip.Addr
	client   netip.Addr
	resolver *trustedProxyResolver
	server   *Server
}

func serverForRequest(r *http.Request) *Server {
	if address, ok := r.Context().Value(requestAddressContextKey{}).(requestAddress); ok {
		return address.server
	}
	return nil
}

type trustedProxyResolver struct {
	mu         sync.RWMutex
	configured []netip.Prefix
	resolved   []netip.Prefix
	names      []string
	refreshed  time.Time
}

func newTrustedProxyResolver(settings config.TrustedProxiesConfig, listenAddress string) *trustedProxyResolver {
	resolver := &trustedProxyResolver{}
	for _, raw := range settings.Additional {
		value := strings.TrimSpace(raw)
		if prefix, err := netip.ParsePrefix(value); err == nil {
			resolver.configured = append(resolver.configured, normalizePrefix(prefix))
			continue
		}
		if address, err := normalizeProxyAddress(value); err == nil {
			bits := address.BitLen()
			resolver.configured = append(resolver.configured, netip.PrefixFrom(address, bits))
			continue
		}
		if value != "" {
			resolver.names = append(resolver.names, strings.TrimSuffix(strings.ToLower(value), "."))
		}
	}
	if address, err := normalizeProxyAddress(listenAddress); err == nil && address.Is4() {
		resolver.configured = append(resolver.configured, netip.PrefixFrom(address, 24).Masked())
	}
	resolver.refresh()
	return resolver
}

func (r *trustedProxyResolver) refresh() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.refreshed.IsZero() && time.Since(r.refreshed) < 5*time.Minute {
		return
	}
	prefixes := make([]netip.Prefix, 0, len(r.configured)+len(r.names))
	prefixes = append(prefixes, r.configured...)
	for _, name := range r.names {
		addresses, err := net.LookupIP(name)
		if err != nil {
			continue
		}
		for _, ip := range addresses {
			address, ok := netip.AddrFromSlice(ip)
			if !ok {
				continue
			}
			address = address.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(address, address.BitLen()))
		}
	}
	r.resolved = prefixes
	r.refreshed = time.Now()
}

func (r *trustedProxyResolver) trusted(address netip.Addr) bool {
	if !address.IsValid() {
		return false
	}
	address = address.Unmap()
	if address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast() {
		return true
	}
	r.refresh()
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, prefix := range r.resolved {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

func resolvedClientIP(r *http.Request) string {
	if network, ok := r.Context().Value(overlayNetworkContextKey{}).(string); ok && network == "tor" {
		if circuitID, ok := r.Context().Value(torCircuitIDContextKey{}).(string); ok && circuitID != "" {
			return "tor:" + circuitID
		}
		return "tor"
	}
	if address, ok := r.Context().Value(requestAddressContextKey{}).(requestAddress); ok && address.client.IsValid() {
		return address.client.String()
	}
	peer, err := normalizeProxyAddress(r.RemoteAddr)
	if err != nil {
		return "unknown"
	}
	return peer.String()
}

func (s *Server) isOverlayRequest(r *http.Request, network string) bool {
	value, ok := r.Context().Value(overlayNetworkContextKey{}).(string)
	if !ok || value != network {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(r.Host))
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	switch network {
	case "tor":
		return s.torManager != nil && host != "" && strings.EqualFold(host, s.torManager.OnionAddress())
	case "i2p":
		return s.i2pManager != nil && host != "" && strings.EqualFold(host, s.i2pManager.Status().Hostname)
	default:
		return false
	}
}

func normalizePrefix(prefix netip.Prefix) netip.Prefix {
	address := prefix.Addr().Unmap()
	bits := prefix.Bits()
	if prefix.Addr().Is4In6() && bits >= 96 {
		bits -= 96
	}
	return netip.PrefixFrom(address, bits).Masked()
}

func (s *Server) requestAddressMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Build", assetStamp())
		peer, err := normalizeProxyAddress(r.RemoteAddr)
		if err != nil {
			peer = netip.Addr{}
		}
		address := requestAddress{peer: peer, client: peer, resolver: s.trustedProxies, server: s}
		if address.resolver != nil && address.resolver.trusted(peer) {
			address.client = resolveClientAddress(r, peer, address.resolver, s.cfg.Server.TrustedProxies.ClientIPHeader)
		}
		ctx := context.WithValue(r.Context(), requestAddressContextKey{}, address)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func resolveClientAddress(r *http.Request, peer netip.Addr, resolver *trustedProxyResolver, configuredHeader string) netip.Addr {
	header := strings.ToLower(strings.TrimSpace(configuredHeader))
	if header == "" {
		header = "auto"
	}
	headers := []string{"X-Forwarded-For", "Forwarded", "CF-Connecting-IP", "True-Client-IP", "X-Real-IP", "X-Client-IP"}
	if header != "auto" {
		canonical := http.CanonicalHeaderKey(header)
		switch canonical {
		case "X-Forwarded-For", "Forwarded", "Cf-Connecting-Ip", "True-Client-Ip", "X-Real-Ip", "X-Client-Ip":
			headers = []string{canonical}
		default:
			return peer
		}
	}
	for _, name := range headers {
		values := r.Header.Values(name)
		if len(values) == 0 {
			continue
		}
		if name == "CF-Connecting-IP" || name == "True-Client-IP" || name == "X-Real-IP" || name == "X-Client-IP" {
			address, err := normalizeProxyAddress(values[len(values)-1])
			if err == nil {
				return address
			}
			return peer
		}
		var hops []string
		if name == "Forwarded" {
			hops = forwardedClientHops(values)
		} else {
			for _, value := range values {
				for _, hop := range strings.Split(value, ",") {
					hops = append(hops, strings.TrimSpace(hop))
				}
			}
		}
		if len(hops) == 0 {
			return peer
		}
		if len(hops) > 32 {
			hops = hops[len(hops)-32:]
		}
		nearest := peer
		for index := len(hops) - 1; index >= 0; index-- {
			address, err := normalizeProxyAddress(hops[index])
			if err != nil {
				return nearest
			}
			if !resolver.trusted(address) {
				return address
			}
			nearest = address
		}
		return nearest
	}
	return peer
}

func forwardedClientHops(values []string) []string {
	var hops []string
	for _, value := range values {
		for _, element := range strings.Split(value, ",") {
			for _, parameter := range strings.Split(element, ";") {
				name, raw, ok := strings.Cut(strings.TrimSpace(parameter), "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(name), "for") {
					continue
				}
				hops = append(hops, strings.Trim(strings.TrimSpace(raw), `"`))
				break
			}
		}
	}
	return hops
}

func normalizeProxyAddress(raw string) (netip.Addr, error) {
	value := strings.TrimSpace(strings.Trim(raw, `"`))
	if value == "" || strings.EqualFold(value, "unknown") || strings.HasPrefix(value, "_") {
		return netip.Addr{}, net.ErrClosed
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	if strings.HasPrefix(value, "[") && strings.Contains(value, "]") {
		end := strings.IndexByte(value, ']')
		value = value[1:end]
	}
	if zone := strings.LastIndexByte(value, '%'); zone >= 0 {
		value = value[:zone]
	}
	address, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Addr{}, err
	}
	return address.Unmap(), nil
}

func originalPeerAddress(r *http.Request) netip.Addr {
	if address, ok := r.Context().Value(requestAddressContextKey{}).(requestAddress); ok {
		return address.peer
	}
	peer, err := normalizeProxyAddress(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return peer
}

func isTrustedProxyRequest(r *http.Request) bool {
	address, ok := r.Context().Value(requestAddressContextKey{}).(requestAddress)
	if ok && address.resolver != nil {
		return address.resolver.trusted(address.peer)
	}
	peer := originalPeerAddress(r)
	return peer.IsValid() && (peer.IsLoopback() || peer.IsPrivate() || peer.IsLinkLocalUnicast())
}
