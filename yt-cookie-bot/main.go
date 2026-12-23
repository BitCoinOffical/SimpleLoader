package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

type config struct {
	UserDataDir    string
	OutputNetscape string
	OutputJSON     string
	ServerURL      string
	AuthToken      string
	Headless       bool
	LoginWait      time.Duration
	Interval       time.Duration
	Once           bool
	ListenAddr     string
	DomainFilter   []string
	HTTPTimeout    time.Duration
}

type cookiePayload struct {
	UpdatedAt time.Time         `json:"updated_at"`
	Cookies   []*network.Cookie `json:"cookies"`
}

func loadConfig() config {
	cfg := config{
		UserDataDir:    envOr("COOKIE_BOT_USER_DATA_DIR", "./chrome-profile"),
		OutputNetscape: envOr("COOKIE_BOT_OUTPUT_NETSCAPE", "/cookies/youtube.txt"),
		OutputJSON:     envOr("COOKIE_BOT_OUTPUT_JSON", ""),
		ServerURL:      envOr("COOKIE_BOT_SERVER_URL", ""),
		AuthToken:      envOr("COOKIE_BOT_AUTH_TOKEN", ""),
		Headless:       envBool("COOKIE_BOT_HEADLESS", true),
		LoginWait:      envDuration("COOKIE_BOT_LOGIN_WAIT", 8*time.Second),
		Interval:       envDuration("COOKIE_BOT_INTERVAL", 6*time.Hour),
		ListenAddr:     envOr("COOKIE_BOT_LISTEN_ADDR", ""),
		HTTPTimeout:    envDuration("COOKIE_BOT_HTTP_TIMEOUT", 15*time.Second),
		DomainFilter:   []string{".youtube.com", "www.youtube.com", "youtube.com", "m.youtube.com", "music.youtube.com"},
	}

	flag.StringVar(&cfg.UserDataDir, "user-data-dir", cfg.UserDataDir, "Chrome user data dir")
	flag.StringVar(&cfg.OutputNetscape, "output-netscape", cfg.OutputNetscape, "Path to write Netscape cookie file")
	flag.StringVar(&cfg.OutputJSON, "output-json", cfg.OutputJSON, "Optional path to write JSON cookies")
	flag.StringVar(&cfg.ServerURL, "server-url", cfg.ServerURL, "Optional HTTP endpoint to POST cookies")
	flag.StringVar(&cfg.AuthToken, "auth-token", cfg.AuthToken, "Optional Bearer token for HTTP POST")
	flag.BoolVar(&cfg.Headless, "headless", cfg.Headless, "Run Chrome in headless mode")
	flag.DurationVar(&cfg.LoginWait, "login-wait", cfg.LoginWait, "Wait time after navigating to YouTube")
	flag.DurationVar(&cfg.Interval, "interval", cfg.Interval, "Refresh interval")
	flag.BoolVar(&cfg.Once, "once", false, "Run once and exit")
	flag.StringVar(&cfg.ListenAddr, "listen-addr", cfg.ListenAddr, "Optional HTTP receiver listen address (e.g. :8090)")
	flag.Parse()

	if extra := os.Getenv("COOKIE_BOT_DOMAINS"); extra != "" {
		var domains []string
		for _, d := range strings.Split(extra, ",") {
			d = strings.TrimSpace(d)
			if d != "" {
				domains = append(domains, d)
			}
		}
		if len(domains) > 0 {
			cfg.DomainFilter = domains
		}
	}
	return cfg
}

func main() {
	cfg := loadConfig()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cfg.ListenAddr != "" {
		go func() {
			if err := startReceiver(ctx, cfg); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("receiver error: %v", err)
			}
		}()
	}

	runOnce := func() {
		runCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()

		cookies, err := fetchYouTubeCookies(runCtx, cfg)
		if err != nil {
			log.Printf("cookie fetch failed: %v", err)
			return
		}

		if cfg.OutputNetscape != "" {
			if err := writeNetscapeAtomic(cfg.OutputNetscape, cookies, 0o400); err != nil {
				log.Printf("write netscape failed: %v", err)
			} else {
				log.Printf("wrote %d cookies to %s", len(cookies), cfg.OutputNetscape)
			}
		}

		if cfg.OutputJSON != "" {
			if err := writeJSONAtomic(cfg.OutputJSON, cookies, 0o400); err != nil {
				log.Printf("write json failed: %v", err)
			}
		}

		if cfg.ServerURL != "" {
			if err := postCookies(runCtx, cfg, cookies); err != nil {
				log.Printf("post cookies failed: %v", err)
			} else {
				log.Printf("sent %d cookies to %s", len(cookies), cfg.ServerURL)
			}
		}
	}

	runOnce()
	if cfg.Once {
		return
	}

	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Println("shutting down")
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

func fetchYouTubeCookies(ctx context.Context, cfg config) ([]*network.Cookie, error) {
	if err := os.MkdirAll(cfg.UserDataDir, 0o700); err != nil {
		return nil, err
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", cfg.Headless),
		chromedp.UserDataDir(cfg.UserDataDir),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("no-sandbox", true),
	)
	if bin := os.Getenv("CHROME_BIN"); bin != "" {
		opts = append(opts, chromedp.ExecPath(bin))
	}

	allocCtx, cancel := chromedp.NewExecAllocator(ctx, opts...)
	defer cancel()

	browserCtx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	var allCookies []*network.Cookie
	err := chromedp.Run(browserCtx,
		chromedp.Navigate("https://www.youtube.com"),
		chromedp.Sleep(cfg.LoginWait),
		chromedp.ActionFunc(func(c context.Context) error {
			var err error
			allCookies, err = network.GetCookies().Do(c)
			return err
		}),
	)
	if err != nil {
		return nil, err
	}

	allowed := make(map[string]struct{}, len(cfg.DomainFilter))
	for _, d := range cfg.DomainFilter {
		allowed[strings.TrimSpace(d)] = struct{}{}
	}

	var filtered []*network.Cookie
	for _, c := range allCookies {
		domain := strings.TrimPrefix(c.Domain, ".")
		if _, ok := allowed[c.Domain]; ok {
			filtered = append(filtered, c)
			continue
		}
		if _, ok := allowed[domain]; ok {
			filtered = append(filtered, c)
		}
	}

	if len(filtered) == 0 {
		return nil, errors.New("no matching YouTube cookies found")
	}
	return filtered, nil
}

func postCookies(ctx context.Context, cfg config, cookies []*network.Cookie) error {
	payload := cookiePayload{
		UpdatedAt: time.Now().UTC(),
		Cookies:   cookies,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.ServerURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.AuthToken)
	}

	client := &http.Client{Timeout: cfg.HTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("unexpected status %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

func startReceiver(ctx context.Context, cfg config) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/api/v1/youtube/cookies", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if cfg.AuthToken != "" {
			want := "Bearer " + cfg.AuthToken
			if r.Header.Get("Authorization") != want {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}

		var payload cookiePayload
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&payload); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if len(payload.Cookies) == 0 {
			http.Error(w, "empty cookies", http.StatusBadRequest)
			return
		}

		if cfg.OutputNetscape != "" {
			if err := writeNetscapeAtomic(cfg.OutputNetscape, payload.Cookies, 0o400); err != nil {
				http.Error(w, "failed to write cookies", http.StatusInternalServerError)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"saved"}`))
	})

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Printf("cookie receiver listening on %s", cfg.ListenAddr)
	return srv.ListenAndServe()
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}
