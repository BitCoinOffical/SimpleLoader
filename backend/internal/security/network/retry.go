package network

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// Retry only resolver errors. Validation of the returned addresses always
// happens in LookupPublicIPs and never triggers a second lookup.
type RetryResolver struct{ Primary, Secondary Resolver }

func (r RetryResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	query, cancel := context.WithTimeout(ctx, 2400*time.Millisecond)
	ips, err := r.Primary.LookupNetIP(query, network, host)
	cancel()
	if (err == nil && len(ips) > 0) || ctx.Err() != nil || r.Secondary == nil {
		return ips, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(200 * time.Millisecond):
	}
	backup, fallbackErr := r.Secondary.LookupNetIP(ctx, network, host)
	if fallbackErr != nil {
		return nil, fmt.Errorf("system lookup (%v), fallback DNS failed: %w", err, fallbackErr)
	}
	return backup, nil
}

func EgressResolver(backup string) (Resolver, error) {
	r := RetryResolver{Primary: SystemResolver()}
	if backup == "" {
		backup = "1.1.1.1"
	}
	if backup != "off" {
		ip, err := netip.ParseAddr(backup)
		if err != nil || !ip.Is4() || !IsPublicIP(ip) {
			return nil, fmt.Errorf("EGRESS_DNS_FALLBACK must be a public IPv4 resolver address")
		}
		r.Secondary = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ip.String(), "53"))
		}}
	}
	return cacheDNS(r), nil
}
