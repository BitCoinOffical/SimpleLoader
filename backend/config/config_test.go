package config

import (
	"testing"
	"time"
)

func setConfigEnv(t *testing.T) {
	t.Helper()
	values := map[string]string{
		"APP_ENV":                          "",
		"DEBUG_LEVEL":                      "",
		"PORT":                             "",
		"TRUSTED_PROXIES":                  "",
		"SERVER_SHUTDOWN_TIMEOUT":          "",
		"EGRESS_PROXY_URL":                 "http://egress-proxy:3128",
		"RATE_LIMIT_REQUESTS_PER_MINUTE":   "",
		"RATE_LIMIT_BURST":                 "",
		"RATE_LIMIT_MAX_CONCURRENT_PER_IP": "",
		"RATE_LIMIT_MAX_CONCURRENT_GLOBAL": "",
		"RATE_LIMIT_MAX_TRACKED_CLIENTS":   "",
		"RATE_LIMIT_CLIENT_TTL":            "",
	}
	for key, value := range values {
		t.Setenv(key, value)
	}
}

func TestNewLoadDefaults(t *testing.T) {
	setConfigEnv(t)

	cfg, err := NewLoad()
	if err != nil {
		t.Fatal(err)
	}

	if cfg.App.Environment != EnvProd || cfg.App.Port != 8080 || cfg.App.DebugLevel != "info" {
		t.Fatalf("unexpected app defaults: %+v", cfg.App)
	}
	if cfg.Egress.ProxyURL != "http://egress-proxy:3128" {
		t.Fatalf("proxy URL = %q", cfg.Egress.ProxyURL)
	}
	if cfg.RateLimit.MaxConcurrentPerIP != 3 {
		t.Fatalf("per-IP concurrency = %d, want 3", cfg.RateLimit.MaxConcurrentPerIP)
	}
	if cfg.RateLimit.RequestsPerMinute != 10 || cfg.RateLimit.Burst != 6 {
		t.Fatalf("unexpected rate limit defaults: %+v", cfg.RateLimit)
	}
}

func TestNewLoadParsesEnvironment(t *testing.T) {
	setConfigEnv(t)
	t.Setenv("APP_ENV", "dev")
	t.Setenv("DEBUG_LEVEL", "debug")
	t.Setenv("PORT", "9090")
	t.Setenv("TRUSTED_PROXIES", "172.31.0.4/32, 10.0.0.0/8")
	t.Setenv("SERVER_SHUTDOWN_TIMEOUT", "20s")
	t.Setenv("RATE_LIMIT_REQUESTS_PER_MINUTE", "20")
	t.Setenv("RATE_LIMIT_BURST", "7")
	t.Setenv("RATE_LIMIT_MAX_CONCURRENT_PER_IP", "3")
	t.Setenv("RATE_LIMIT_MAX_CONCURRENT_GLOBAL", "15")
	t.Setenv("RATE_LIMIT_MAX_TRACKED_CLIENTS", "1000")
	t.Setenv("RATE_LIMIT_CLIENT_TTL", "5m")

	cfg, err := NewLoad()
	if err != nil {
		t.Fatal(err)
	}

	if cfg.App.Address() != ":9090" || cfg.App.Environment != EnvDev || cfg.App.DebugLevel != "debug" {
		t.Fatalf("unexpected parsed app config: %+v", cfg.App)
	}
	if len(cfg.App.TrustedProxies) != 2 || cfg.App.TrustedProxies[0] != "172.31.0.4/32" {
		t.Fatalf("trusted proxies = %#v", cfg.App.TrustedProxies)
	}
	if cfg.App.ShutdownTimeout != 20*time.Second || cfg.RateLimit.ClientTTL != 5*time.Minute {
		t.Fatalf("durations were not parsed: app=%s rate=%s", cfg.App.ShutdownTimeout, cfg.RateLimit.ClientTTL)
	}
	if cfg.RateLimit.RequestsPerMinute != 20 || cfg.RateLimit.Burst != 7 || cfg.RateLimit.MaxConcurrentGlobal != 15 {
		t.Fatalf("rate limits were not parsed: %+v", cfg.RateLimit)
	}
}

func TestNewLoadRejectsInvalidConfiguration(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{name: "invalid environment", key: "APP_ENV", value: "stage"},
		{name: "invalid port", key: "PORT", value: "70000"},
		{name: "invalid log level", key: "DEBUG_LEVEL", value: "trace"},
		{name: "invalid proxy scheme", key: "EGRESS_PROXY_URL", value: "https://egress-proxy:3128"},
		{name: "invalid trusted proxy", key: "TRUSTED_PROXIES", value: "172.31.0.4"},
		{name: "zero per-IP concurrency", key: "RATE_LIMIT_MAX_CONCURRENT_PER_IP", value: "0"},
		{name: "zero global concurrency", key: "RATE_LIMIT_MAX_CONCURRENT_GLOBAL", value: "0"},
		{name: "invalid rate", key: "RATE_LIMIT_REQUESTS_PER_MINUTE", value: "NaN"},
		{name: "invalid duration", key: "RATE_LIMIT_CLIENT_TTL", value: "soon"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setConfigEnv(t)
			t.Setenv(tt.key, tt.value)
			if _, err := NewLoad(); err == nil {
				t.Fatalf("NewLoad() succeeded with %s=%q", tt.key, tt.value)
			}
		})
	}
}

func TestNewLoadRequiresEgressProxy(t *testing.T) {
	setConfigEnv(t)
	t.Setenv("EGRESS_PROXY_URL", "")
	if _, err := NewLoad(); err == nil {
		t.Fatal("NewLoad() succeeded without EGRESS_PROXY_URL")
	}
}
