package network

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"testing"
)

type fakeResolver struct {
	ips []netip.Addr
	err error
}

func (f fakeResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return f.ips, f.err
}

func TestIsPublicIP(t *testing.T) {
	tests := []struct {
		name string
		ip   string
		want bool
	}{
		{name: "public IPv4", ip: "8.8.8.8", want: true},
		{name: "public IPv4 second range", ip: "1.1.1.1", want: true},
		{name: "public IPv6", ip: "2606:4700:4700::1111", want: true},
		{name: "private 10/8", ip: "10.0.0.1"},
		{name: "private 172.16/12", ip: "172.16.0.1"},
		{name: "private 192.168/16", ip: "192.168.1.1"},
		{name: "loopback IPv4", ip: "127.0.0.1"},
		{name: "unspecified IPv4", ip: "0.0.0.0"},
		{name: "link local metadata", ip: "169.254.169.254"},
		{name: "Azure platform metadata", ip: "168.63.129.16"},
		{name: "carrier-grade NAT", ip: "100.64.0.1"},
		{name: "documentation IPv4", ip: "192.0.2.1"},
		{name: "benchmark IPv4", ip: "198.18.0.1"},
		{name: "multicast IPv4", ip: "224.0.0.1"},
		{name: "reserved IPv4", ip: "240.0.0.1"},
		{name: "limited broadcast IPv4", ip: "255.255.255.255"},
		{name: "IPv4 loopback second address", ip: "127.255.255.254"},
		{name: "IPv6 site local deprecated", ip: "fec0::1"},
		{name: "IPv6 unique local second address", ip: "fdff::1"},
		{name: "IPv6 multicast", ip: "ff02::1"},
		{name: "private IPv6", ip: "fd00::1"},
		{name: "loopback IPv6", ip: "::1"},
		{name: "link local IPv6", ip: "fe80::1"},
		{name: "documentation IPv6", ip: "2001:db8::1"},
		{name: "public IPv6 unicast", ip: "2001:4860::1", want: true},
		{name: "NAT64", ip: "64:ff9b::808:808", want: false},
		{name: "6to4", ip: "2002:0808:0808::1", want: false},
		{name: "mapped private IPv4", ip: "::ffff:192.168.1.1", want: false},
		{name: "mapped public IPv4", ip: "::ffff:8.8.8.8", want: true},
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

func TestLookupPublicIPs(t *testing.T) {
	public := netip.MustParseAddr("8.8.8.8")
	private := netip.MustParseAddr("10.0.0.1")

	tests := []struct {
		name     string
		resolver fakeResolver
		want     []netip.Addr
		wantErr  bool
	}{
		{name: "public records", resolver: fakeResolver{ips: []netip.Addr{public}}, want: []netip.Addr{public}},
		{name: "mixed public and private records rejected", resolver: fakeResolver{ips: []netip.Addr{public, private}}, wantErr: true},
		{name: "private record rejected", resolver: fakeResolver{ips: []netip.Addr{private}}, wantErr: true},
		{name: "empty records rejected", resolver: fakeResolver{}, wantErr: true},
		{name: "resolver failure", resolver: fakeResolver{err: errors.New("dns failure")}, wantErr: true},
		{name: "too many DNS records", resolver: fakeResolver{ips: make([]netip.Addr, maxDNSResults+1)}, wantErr: true},
		{name: "invalid DNS address", resolver: fakeResolver{ips: []netip.Addr{{}}}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := LookupPublicIPs(context.Background(), tt.resolver, "example.com")
			if (err != nil) != tt.wantErr {
				t.Fatalf("LookupPublicIPs() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("LookupPublicIPs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLookupPublicIPsRejectsInvalidArguments(t *testing.T) {
	resolver := fakeResolver{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8")}}
	if _, err := LookupPublicIPs(nil, resolver, "example.com"); err == nil {
		t.Fatal("nil context was accepted")
	}
	if _, err := LookupPublicIPs(context.Background(), nil, "example.com"); err == nil {
		t.Fatal("nil resolver was accepted")
	}
	if _, err := LookupPublicIPs(context.Background(), resolver, ""); err == nil {
		t.Fatal("empty hostname was accepted")
	}
}
