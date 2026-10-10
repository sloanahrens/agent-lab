package llm

import (
	"context"
	"fmt"
	"sync"
)

// Registry maps a config provider name to its Provider and dispatches on
// Request.Provider, the way hm's internal/provider registers by name.
type Registry struct {
	mu sync.RWMutex
	m  map[string]Provider
}

func NewRegistry() *Registry { return &Registry{m: map[string]Provider{}} }

func (r *Registry) Register(name string, p Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[name] = p
}

func (r *Registry) Complete(ctx context.Context, req Request) (Response, error) {
	r.mu.RLock()
	p, ok := r.m[req.Provider]
	r.mu.RUnlock()
	if !ok {
		return Response{}, fmt.Errorf("llm: no provider %q registered", req.Provider)
	}
	return p.Complete(ctx, req)
}
