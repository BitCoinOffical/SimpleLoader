package validators

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"

	"github.com/BitCoinOffical/SimpleLoader/internal/platforms"
	"github.com/go-playground/validator/v10"
)

const maxSourceURLLength = 2048

func ParseAllowedURL(value string) (*url.URL, error) {
	if value == "" || len(value) > maxSourceURLLength || value != strings.TrimSpace(value) || strings.ContainsAny(value, "\r\n\t\\") {
		return nil, errors.New("invalid URL")
	}

	parsed, err := url.ParseRequestURI(value)
	if err != nil {
		return nil, errors.New("invalid URL")
	}

	if !strings.EqualFold(parsed.Scheme, "https") || parsed.Opaque != "" || parsed.User != nil || parsed.Host == "" {
		return nil, errors.New("invalid URL authority or scheme")
	}

	if strings.HasSuffix(parsed.Host, ":") {
		return nil, errors.New("invalid URL port")
	}

	port := parsed.Port()
	if port != "" && port != "443" {
		return nil, errors.New("only port 443 is allowed")
	}

	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" {
		return nil, errors.New("URL hostname is empty")
	}

	if _, err := netip.ParseAddr(host); err == nil {
		return nil, errors.New("IP address URLs are not allowed")
	}

	if platforms.Name(host) == "" {
		return nil, errors.New("URL hostname is not allowed")
	}

	return parsed, nil
}

func ValidatorURL(fl validator.FieldLevel) bool {
	_, err := ParseAllowedURL(fl.Field().String())
	return err == nil
}
