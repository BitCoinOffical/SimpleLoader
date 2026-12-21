package network

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

const (
	lookupTimeout = 5 * time.Second
	maxDNSResults = 64
)

var blockedIPv4Prefixes = parsePrefixes(
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"168.63.129.16/32",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.0.0.0/24",
	"192.0.2.0/24",
	"192.88.99.0/24",
	"192.168.0.0/16",
	"198.18.0.0/15",
	"198.51.100.0/24",
	"203.0.113.0/24",
	"224.0.0.0/4",
	"240.0.0.0/4",
)

var blockedIPv6Prefixes = parsePrefixes(
	"64:ff9b::/96",
	"64:ff9b:1::/48",
	"100::/64",
	"2001::/23",
	"2001:db8::/32",
	"2002::/16",
	"3fff::/20",
)

var ipv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

func parsePrefixes(values ...string) []netip.Prefix {
	prefixes := make([]netip.Prefix, 0, len(values))
	for _, value := range values {
		prefixes = append(prefixes, netip.MustParsePrefix(value))
	}
	return prefixes
}

func IsPublicIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}

	ip = ip.Unmap()

	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}

	if ip.Is4() {
		for _, prefix := range blockedIPv4Prefixes {
			if prefix.Contains(ip) {
				return false
			}
		}
		return true
	}

	if !ip.Is6() || !ipv6GlobalUnicast.Contains(ip) {
		return false
	}

	for _, prefix := range blockedIPv6Prefixes {
		if prefix.Contains(ip) {
			return false
		}
	}

	return true
}

func LookupPublicIPs(ctx context.Context, resolver Resolver, hostname string) ([]netip.Addr, error) {
	if ctx == nil || resolver == nil || hostname == "" {
		return nil, errors.New("invalid DNS lookup parameters")
	}

	lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()

	// Use IPv4 lookup to avoid a stalled AAAA lookup
	// blocking an otherwise valid IPv4 destination.
	ips, err := resolver.LookupNetIP(lookupCtx, "ip4", hostname)
	if err != nil {
		return nil, fmt.Errorf("IPv4 DNS lookup failed for %s: %w", hostname, err)
	}

	return publicAddresses(ips)
}

func publicAddresses(ips []netip.Addr) ([]netip.Addr, error) {
	if len(ips) == 0 || len(ips) > maxDNSResults {
		return nil, errors.New("hostname returned an invalid number of IP addresses")
	}

	result := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		ip = ip.Unmap()

		if !IsPublicIP(ip) {
			return nil, errors.New("hostname resolves to a non-public IP address")
		}

		result = append(result, ip)
	}

	return result, nil
}

func SystemResolver() Resolver {
	return net.DefaultResolver
}
