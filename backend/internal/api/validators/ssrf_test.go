package validators

import (
	"net/netip"
	"testing"
)

func TestIsPublicIP(t *testing.T) {
	tests := []struct {
		name string
		ip   string
		want bool
	}{
		{name: "public IPv4", ip: "8.8.8.8", want: true},
		{name: "public IPv6", ip: "2606:4700:4700::1111", want: true},
		{name: "private 10/8", ip: "10.0.0.1"},
		{name: "private 172.16/12", ip: "172.16.0.1"},
		{name: "private 192.168/16", ip: "192.168.1.1"},
		{name: "loopback IPv4", ip: "127.0.0.1"},
		{name: "link local IPv4", ip: "169.254.169.254"},
		{name: "carrier-grade NAT", ip: "100.64.0.1"},
		{name: "documentation IPv4", ip: "192.0.2.1"},
		{name: "multicast IPv4", ip: "224.0.0.1"},
		{name: "private IPv6", ip: "fd00::1"},
		{name: "loopback IPv6", ip: "::1"},
		{name: "link local IPv6", ip: "fe80::1"},
		{name: "documentation IPv6", ip: "2001:db8::1"},
		{name: "public IPv6 unicast", ip: "2001:4860::1", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := netip.MustParseAddr(tt.ip)
			if got := IsPublicIP(ip); got != tt.want {
				t.Fatalf("IsPublicIP(%s) = %v, want %v", ip, got, tt.want)
			}
		})
	}
}
