package config

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

const (
	EnvProd Env = "prod"
	EnvDev  Env = "dev"
)

type Env string

type Config struct {
	App       AppConfig
	Egress    EgressConfig
	RateLimit RateLimitConfig
}

type AppConfig struct {
	Environment     Env           `env:"APP_ENV" envDefault:"prod"`
	DebugLevel      string        `env:"DEBUG_LEVEL" envDefault:"info"`
	Port            int           `env:"PORT" envDefault:"8080"`
	TrustedProxies  []string      `env:"TRUSTED_PROXIES" envSeparator:","`
	ShutdownTimeout time.Duration `env:"SERVER_SHUTDOWN_TIMEOUT" envDefault:"10s"`
}

type EgressConfig struct {
	ProxyURL string `env:"EGRESS_PROXY_URL,required,notEmpty"`
}

type RateLimitConfig struct {
	RequestsPerMinute   float64       `env:"RATE_LIMIT_REQUESTS_PER_MINUTE" envDefault:"10"`
	Burst               float64       `env:"RATE_LIMIT_BURST" envDefault:"6"`
	MaxConcurrentPerIP  int           `env:"RATE_LIMIT_MAX_CONCURRENT_PER_IP" envDefault:"3"`
	MaxConcurrentGlobal int           `env:"RATE_LIMIT_MAX_CONCURRENT_GLOBAL" envDefault:"12"`
	MaxTrackedClients   int           `env:"RATE_LIMIT_MAX_TRACKED_CLIENTS" envDefault:"20000"`
	ClientTTL           time.Duration `env:"RATE_LIMIT_CLIENT_TTL" envDefault:"15m"`
}

func NewLoad() (*Config, error) {
	var cfg Config

	if err := env.Parse(&cfg.App); err != nil {
		return nil, fmt.Errorf("parse application config: %w", err)
	}
	if err := env.Parse(&cfg.Egress); err != nil {
		return nil, fmt.Errorf("parse egress config: %w", err)
	}
	if err := env.Parse(&cfg.RateLimit); err != nil {
		return nil, fmt.Errorf("parse rate limit config: %w", err)
	}

	cfg.App.Environment = Env(strings.ToLower(strings.TrimSpace(string(cfg.App.Environment))))
	cfg.App.DebugLevel = strings.ToLower(strings.TrimSpace(cfg.App.DebugLevel))
	cfg.App.TrustedProxies = normalizeValues(cfg.App.TrustedProxies)
	cfg.Egress.ProxyURL = strings.TrimSpace(cfg.Egress.ProxyURL)

	if err := validate(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func normalizeValues(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			normalized = append(normalized, value)
		}
	}
	return normalized
}

func (c AppConfig) Address() string {
	return ":" + strconv.Itoa(c.Port)
}

func validate(cfg *Config) error {
	if cfg == nil {
		return errors.New("config is nil")
	}

	if cfg.App.Environment != EnvProd && cfg.App.Environment != EnvDev {
		return fmt.Errorf("APP_ENV must be %q or %q", EnvProd, EnvDev)
	}
	if cfg.App.Port < 1 || cfg.App.Port > 65535 {
		return errors.New("PORT must be between 1 and 65535")
	}
	switch cfg.App.DebugLevel {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("DEBUG_LEVEL must be debug, info, warn, or error")
	}
	if cfg.App.ShutdownTimeout <= 0 {
		return errors.New("SERVER_SHUTDOWN_TIMEOUT must be positive")
	}

	if cfg.Egress.ProxyURL == "" {
		return errors.New("EGRESS_PROXY_URL is required")
	}
	proxy, err := url.Parse(cfg.Egress.ProxyURL)
	if err != nil || proxy.Scheme != "http" || proxy.Host == "" || proxy.User != nil || proxy.RawQuery != "" || proxy.Fragment != "" || (proxy.Path != "" && proxy.Path != "/") {
		return errors.New("EGRESS_PROXY_URL must be an HTTP proxy URL without credentials, query, fragment, or path")
	}
	if proxy.Port() == "" {
		return errors.New("EGRESS_PROXY_URL must include an explicit port")
	}
	proxyPort, err := strconv.Atoi(proxy.Port())
	if err != nil || proxyPort < 1 || proxyPort > 65535 {
		return errors.New("EGRESS_PROXY_URL contains an invalid port")
	}

	for _, rawPrefix := range cfg.App.TrustedProxies {
		if _, err := netip.ParsePrefix(rawPrefix); err != nil {
			return fmt.Errorf("TRUSTED_PROXIES contains an invalid CIDR %q", rawPrefix)
		}
	}

	r := cfg.RateLimit
	if math.IsNaN(r.RequestsPerMinute) || math.IsInf(r.RequestsPerMinute, 0) || r.RequestsPerMinute <= 0 {
		return errors.New("RATE_LIMIT_REQUESTS_PER_MINUTE must be positive and finite")
	}
	if math.IsNaN(r.Burst) || math.IsInf(r.Burst, 0) || r.Burst < 1 {
		return errors.New("RATE_LIMIT_BURST must be at least 1")
	}
	if r.MaxConcurrentPerIP < 1 {
		return errors.New("RATE_LIMIT_MAX_CONCURRENT_PER_IP must be at least 1")
	}
	if r.MaxConcurrentGlobal < 1 {
		return errors.New("RATE_LIMIT_MAX_CONCURRENT_GLOBAL must be at least 1")
	}
	if r.MaxTrackedClients < 1 {
		return errors.New("RATE_LIMIT_MAX_TRACKED_CLIENTS must be at least 1")
	}
	if r.ClientTTL <= 0 {
		return errors.New("RATE_LIMIT_CLIENT_TTL must be positive")
	}

	return nil
}
