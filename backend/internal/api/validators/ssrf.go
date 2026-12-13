package validators

import (
	"context"
	"errors"
	"net/netip"

	"github.com/BitCoinOffical/SimpleLoader/internal/security/network"
)

func IsPublicIP(ip netip.Addr) bool {
	return network.IsPublicIP(ip)
}

func ValidatePublicHost(ctx context.Context, hostname string) error {
	_, err := network.LookupPublicIPs(ctx, network.SystemResolver(), hostname)
	return err
}

func ValidateSourceURL(ctx context.Context, rawURL string) error {
	parsed, err := ParseAllowedURL(rawURL)
	if err != nil {
		return err
	}

	if err := ValidatePublicHost(ctx, parsed.Hostname()); err != nil {
		return errors.New("source host is not publicly reachable")
	}

	return nil
}
