package network

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type lookupFunc func(context.Context, string, string) ([]netip.Addr, error)

func (f lookupFunc) LookupNetIP(c context.Context, family, host string) ([]netip.Addr, error) {
	return f(c, family, host)
}

func TestInstagramDockerDNS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const host = "www.instagram.com"
		var primary, secondary atomic.Int32
		ip := netip.MustParseAddr("93.184.216.34")
		r := cacheDNS(RetryResolver{
			Primary: lookupFunc(func(ctx context.Context, family, name string) ([]netip.Addr, error) {
				primary.Add(1)
				return nil, &net.DNSError{Name: name, Server: "127.0.0.11:53", Err: "no such host", IsNotFound: true}
			}),
			Secondary: lookupFunc(func(ctx context.Context, family, name string) ([]netip.Addr, error) {
				if name != host || family != "ip4" {
					t.Errorf("wrong lookup %s %s", family, name)
				}
				secondary.Add(1)
				return []netip.Addr{ip}, nil
			}),
		})
		check := func() {
			ips, err := LookupPublicIPs(t.Context(), r, host)
			if err != nil || len(ips) != 1 || ips[0] != ip {
				t.Errorf("wrong response %v %v", ips, err)
				return
			}
			ips[0] = netip.MustParseAddr("127.0.0.1")
		}
		for range 24 {
			go check()
		}
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		check()
		if primary.Load() != 1 || secondary.Load() != 1 {
			t.Fatalf("duplicate lookup %d/%d", primary.Load(), secondary.Load())
		}
		time.Sleep(dnsCacheLifetime)
		check()
		r.Forget(host)
		check()
		if primary.Load() != 3 || secondary.Load() != 3 {
			t.Error("expected fresh lookup after expiry or failed dial")
		}
	})
}

func TestNoCacheOnUnsafeDNSOrCancellation(t *testing.T) {
	mixed := fakeResolver{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("127.0.0.1")}}
	r := cacheDNS(RetryResolver{Primary: mixed, Secondary: fakeResolver{ips: []netip.Addr{netip.MustParseAddr("1.1.1.1")}}})
	if _, err := LookupPublicIPs(t.Context(), r, "example.com"); err == nil || len(r.entries) > 0 {
		t.Fatal("mixed DNS result must be rejected without fallback")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.LookupNetIP(ctx, "ip4", "example.com"); err != context.Canceled {
		t.Fatal(err)
	}
	for _, value := range []string{"", "off", "8.8.8.8"} {
		res, err := EgressResolver(value)
		if err != nil {
			t.Fatal(err)
		}
		if (res.(*cachedResolver).upstream.(RetryResolver).Secondary == nil) != (value == "off") {
			t.Fatal("fallback config", value)
		}
	}
}
