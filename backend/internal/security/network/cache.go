package network

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Cache only validated public IPv4 answers. The proxy also checks each
// address immediately before dialling it. Never retain failed lookups.
const dnsCacheLifetime = 30 * time.Second
const dnsCacheLimit = 256

type dnsEntry struct {
	ips     []netip.Addr
	expires time.Time
}
type dnsRequest struct {
	done chan struct{}
	ips  []netip.Addr
	err  error
}
type cachedResolver struct {
	upstream Resolver
	mu       sync.Mutex
	entries  map[string]dnsEntry
	pending  map[string]*dnsRequest
}

func cacheDNS(upstream Resolver) *cachedResolver {
	return &cachedResolver{upstream: upstream, entries: make(map[string]dnsEntry), pending: make(map[string]*dnsRequest)}
}

func (r *cachedResolver) LookupNetIP(ctx context.Context, family, host string) ([]netip.Addr, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if family != "ip4" {
		return r.upstream.LookupNetIP(ctx, family, host)
	}
	r.mu.Lock()
	if v, ok := r.entries[host]; ok && time.Now().Before(v.expires) {
		r.mu.Unlock()
		return slices.Clone(v.ips), nil
	}
	if p := r.pending[host]; p != nil {
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.done:
			if p.err == context.Canceled && ctx.Err() == nil {
				return r.LookupNetIP(ctx, family, host)
			}
			return slices.Clone(p.ips), p.err
		}
	}
	p := &dnsRequest{done: make(chan struct{})}
	r.pending[host] = p
	r.mu.Unlock()
	ips, err := r.upstream.LookupNetIP(ctx, family, host)
	if err == nil {
		ips, err = publicAddresses(ips)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pending, host)
	if err == nil {
		if len(r.entries) >= dnsCacheLimit {
			var oldest string
			var limit time.Time
			for name, v := range r.entries {
				if limit.IsZero() || v.expires.Before(limit) {
					oldest, limit = name, v.expires
				}
			}
			delete(r.entries, oldest)
		}
		r.entries[host] = dnsEntry{ips, time.Now().Add(dnsCacheLifetime)}
	}
	p.ips, p.err = ips, err
	close(p.done)
	return slices.Clone(ips), err
}

// A failed connection may mean a CDN has moved to another IP.
func (r *cachedResolver) Forget(host string) {
	r.mu.Lock()
	delete(r.entries, host)
	r.mu.Unlock()
}
