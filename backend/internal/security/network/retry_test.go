package network

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func TestRetryResolver(t *testing.T) {
	public := netip.MustParseAddr("93.184.216.34")
	r := RetryResolver{Primary: fakeResolver{err: errors.New("temporary")}, Secondary: fakeResolver{ips: []netip.Addr{public}}}
	ctx := context.Background()
	ips, err := LookupPublicIPs(ctx, r, "example.com")
	if err != nil || len(ips) != 1 || ips[0] != public {
		t.Fatalf("fallback %v %v", ips, err)
	}
	r.Primary = fakeResolver{ips: []netip.Addr{netip.MustParseAddr("10.0.0.1")}}
	if _, err = LookupPublicIPs(ctx, r, "example.com"); err == nil {
		t.Fatal("must not retry a non-public answer")
	}
	if _, err = EgressResolver("127.0.0.1"); err == nil {
		t.Fatal("private fallback")
	}
}
