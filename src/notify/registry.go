package notify

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Registry stores notification transport plugins by stable name.
type Registry struct {
	mu         sync.RWMutex
	transports map[string]Transport
}

// NewRegistry creates an empty plugin registry.
func NewRegistry() *Registry { return &Registry{transports: make(map[string]Transport)} }

// Register adds a transport once. Names are case-sensitive and cannot be blank.
func (r *Registry) Register(transport Transport) error {
	if transport == nil || transport.Name() == "" {
		return fmt.Errorf("transport name is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.transports == nil {
		r.transports = make(map[string]Transport)
	}
	if _, exists := r.transports[transport.Name()]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateTransport, transport.Name())
	}
	r.transports[transport.Name()] = transport
	return nil
}

// Get returns the named transport without exposing registry internals.
func (r *Registry) Get(name string) (Transport, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	transport, ok := r.transports[name]
	return transport, ok
}

// Names returns the registered plugin names in deterministic order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.transports))
	for name := range r.transports {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Available reports whether a transport is ready, honoring cancellation.
func (r *Registry) Available(ctx context.Context, name string) bool {
	transport, ok := r.Get(name)
	return ok && transport.Available(ctx)
}

// Close releases resources held by registered transports that support shutdown.
func (r *Registry) Close() {
	if r == nil {
		return
	}
	for _, name := range r.Names() {
		transport, ok := r.Get(name)
		if !ok {
			continue
		}
		if closer, ok := transport.(interface{ Close() }); ok {
			closer.Close()
		}
	}
}
