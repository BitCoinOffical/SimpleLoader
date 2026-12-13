package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func testLimiter() *ClientLimiter {
	return newClientLimiter(limiterConfig{
		requestsPerMinute:   10,
		burst:               5,
		maxConcurrentPerIP:  3,
		maxConcurrentGlobal: 4,
		maxTrackedClients:   20,
		clientTTL:           time.Minute,
	})
}

func TestRateLimiterBurstAndRefill(t *testing.T) {
	limiter := testLimiter()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	for i := 0; i < 5; i++ {
		allowed, _ := limiter.AllowRequest("192.0.2.10", now)
		if !allowed {
			t.Fatalf("request %d was rejected inside burst", i+1)
		}
	}

	allowed, retryAfter := limiter.AllowRequest("192.0.2.10", now)
	if allowed {
		t.Fatal("request beyond burst was allowed")
	}
	if retryAfter != 6*time.Second {
		t.Fatalf("retryAfter = %v, want 6s", retryAfter)
	}

	allowed, _ = limiter.AllowRequest("192.0.2.10", now.Add(6*time.Second))
	if !allowed {
		t.Fatal("request was rejected after one token refill")
	}
}

func TestDefaultBurstSupportsThreeLinkBatch(t *testing.T) {
	limiter := NewClientLimiter()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	for i := 0; i < 6; i++ {
		allowed, _ := limiter.AllowRequest("192.0.2.77", now)
		if !allowed {
			t.Fatalf("request %d was rejected inside the configured three-link batch", i+1)
		}
	}

	allowed, retryAfter := limiter.AllowRequest("192.0.2.77", now)
	if allowed {
		t.Fatal("request after the configured burst was allowed")
	}
	if retryAfter <= 0 {
		t.Fatalf("retryAfter = %v, want a positive duration", retryAfter)
	}
}

func TestRateLimiterIsPerIP(t *testing.T) {
	limiter := testLimiter()
	now := time.Now()

	for i := 0; i < 5; i++ {
		allowed, _ := limiter.AllowRequest("192.0.2.10", now)
		if !allowed {
			t.Fatal("first IP exhausted burst too early")
		}
	}
	allowed, _ := limiter.AllowRequest("192.0.2.11", now)
	if !allowed {
		t.Fatal("second IP shared the first IP's bucket")
	}
}

func TestPerIPConcurrencyLimit(t *testing.T) {
	limiter := testLimiter()
	now := time.Now()

	for i := 0; i < 3; i++ {
		if !limiter.TryAcquire("192.0.2.10", now) {
			t.Fatalf("concurrent slot %d was rejected", i+1)
		}
	}
	if limiter.TryAcquire("192.0.2.10", now) {
		t.Fatal("fourth concurrent slot for one IP was allowed")
	}

	limiter.Release("192.0.2.10")
	if !limiter.TryAcquire("192.0.2.10", now) {
		t.Fatal("slot was not released")
	}
}

func TestGlobalConcurrencyLimit(t *testing.T) {
	limiter := testLimiter()
	now := time.Now()

	if !limiter.TryAcquire("192.0.2.10", now) || !limiter.TryAcquire("192.0.2.11", now) || !limiter.TryAcquire("192.0.2.12", now) || !limiter.TryAcquire("192.0.2.13", now) {
		t.Fatal("global concurrency capacity was rejected too early")
	}
	if limiter.TryAcquire("192.0.2.14", now) {
		t.Fatal("request beyond global concurrency limit was allowed")
	}
}

func TestLimiterStateCleanupAndCapacity(t *testing.T) {
	limiter := testLimiter()
	limiter.config.maxTrackedClients = 2
	start := time.Now()

	if allowed, _ := limiter.AllowRequest("192.0.2.10", start); !allowed {
		t.Fatal("first IP was rejected")
	}
	if allowed, _ := limiter.AllowRequest("192.0.2.11", start); !allowed {
		t.Fatal("second IP was rejected")
	}
	if allowed, _ := limiter.AllowRequest("192.0.2.12", start); allowed {
		t.Fatal("client state capacity was not enforced")
	}

	allowed, _ := limiter.AllowRequest("192.0.2.12", start.Add(2*time.Minute))
	if !allowed {
		t.Fatal("expired client state was not cleaned up")
	}
	if len(limiter.clients) > limiter.config.maxTrackedClients {
		t.Fatalf("tracked client count = %d, exceeds cap %d", len(limiter.clients), limiter.config.maxTrackedClients)
	}
}

func TestLimiterConcurrentAcquireRelease(t *testing.T) {
	limiter := NewClientLimiter()
	now := time.Now()
	var wg sync.WaitGroup
	var mu sync.Mutex
	active := 0
	maxActive := 0

	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !limiter.TryAcquire("192.0.2.20", now) {
				return
			}
			mu.Lock()
			active++
			if active > maxActive {
				maxActive = active
			}
			mu.Unlock()
			time.Sleep(time.Millisecond)
			mu.Lock()
			active--
			mu.Unlock()
			limiter.Release("192.0.2.20")
		}()
	}
	wg.Wait()

	if maxActive > 3 {
		t.Fatalf("max active requests = %d, want <= 3", maxActive)
	}
	if limiter.activeTotal != 0 {
		t.Fatalf("activeTotal = %d after release", limiter.activeTotal)
	}
}

func TestClientIPTrustBoundaryAndIPv6Prefix(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "192.0.2.25:54321"
	request.Header.Set("X-Forwarded-For", "198.51.100.40")
	context, engine := gin.CreateTestContext(httptest.NewRecorder())
	if err := engine.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	context.Request = request
	ip, ok := clientIP(context)
	if !ok || ip != "192.0.2.25" {
		t.Fatalf("untrusted forwarded IP was accepted: (%q, %v)", ip, ok)
	}

	trustedRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	trustedRequest.RemoteAddr = "192.0.2.25:54321"
	trustedRequest.Header.Set("X-Forwarded-For", "198.51.100.40")
	trustedContext, trustedEngine := gin.CreateTestContext(httptest.NewRecorder())
	if err := trustedEngine.SetTrustedProxies([]string{"192.0.2.0/24"}); err != nil {
		t.Fatal(err)
	}
	trustedContext.Request = trustedRequest
	ip, ok = clientIP(trustedContext)
	if !ok || ip != "198.51.100.40" {
		t.Fatalf("trusted forwarded IP was not used: (%q, %v)", ip, ok)
	}

	ipv6Request := httptest.NewRequest(http.MethodGet, "/", nil)
	ipv6Request.RemoteAddr = "[2001:4860:4860:abcd::1234]:54321"
	ipv6Context, ipv6Engine := gin.CreateTestContext(httptest.NewRecorder())
	if err := ipv6Engine.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	ipv6Context.Request = ipv6Request
	ip, ok = clientIP(ipv6Context)
	if !ok || ip != "2001:4860:4860:abcd::/64" {
		t.Fatalf("IPv6 client key = (%q, %v)", ip, ok)
	}

	invalidRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	invalidRequest.RemoteAddr = "not-an-ip:54321"
	invalidContext, invalidEngine := gin.CreateTestContext(httptest.NewRecorder())
	if err := invalidEngine.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	invalidContext.Request = invalidRequest
	if _, ok := clientIP(invalidContext); ok {
		t.Fatal("invalid TCP peer address was accepted")
	}
}

func TestMiddlewareLimitsFourthConcurrentRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	limiter := NewClientLimiter()
	started := make(chan struct{}, 3)
	release := make(chan struct{})

	engine := gin.New()
	engine.Use(limiter.Middleware())
	engine.GET("/", func(c *gin.Context) {
		started <- struct{}{}
		<-release
		c.Status(200)
	})
	server := httptest.NewServer(engine)
	defer server.Close()

	client := server.Client()
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			request, _ := http.NewRequest(http.MethodGet, server.URL, nil)
			request.RemoteAddr = "192.0.2.30:12345"
			response, err := client.Do(request)
			if err != nil {
				return
			}
			response.Body.Close()
		}()
	}

	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			close(release)
			wg.Wait()
			t.Fatal("first three requests did not enter the handler")
		}
	}

	request, _ := http.NewRequest(http.MethodGet, server.URL, nil)
	request.RemoteAddr = "192.0.2.30:54321"
	response, err := client.Do(request)
	if err != nil {
		close(release)
		wg.Wait()
		t.Fatal(err)
	}
	if response.StatusCode != 429 {
		response.Body.Close()
		close(release)
		wg.Wait()
		t.Fatalf("fourth request status = %d, want 429", response.StatusCode)
	}
	var concurrencyPayload struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(response.Body).Decode(&concurrencyPayload); err != nil {
		close(release)
		wg.Wait()
		t.Fatal(err)
	}
	response.Body.Close()
	if concurrencyPayload.Code != "concurrency_limit" {
		close(release)
		wg.Wait()
		t.Fatalf("concurrency response code = %q, want concurrency_limit", concurrencyPayload.Code)
	}

	close(release)
	wg.Wait()
}

func TestMiddlewareEnforcesRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	limiter := newClientLimiter(limiterConfig{
		requestsPerMinute:   1,
		burst:               1,
		maxConcurrentPerIP:  3,
		maxConcurrentGlobal: 12,
		maxTrackedClients:   10,
		clientTTL:           time.Minute,
	})
	engine := gin.New()
	engine.Use(limiter.Middleware())
	engine.GET("/", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	server := httptest.NewServer(engine)
	defer server.Close()

	client := server.Client()
	for i := 0; i < 1; i++ {
		response, err := client.Get(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			t.Fatalf("request %d status = %d, want %d", i+1, response.StatusCode, http.StatusNoContent)
		}
	}

	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second request status = %d, want %d", response.StatusCode, http.StatusTooManyRequests)
	}
	if response.Header.Get("Retry-After") == "" {
		t.Fatal("rate-limited response did not include Retry-After")
	}
	var ratePayload struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(response.Body).Decode(&ratePayload); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if ratePayload.Code != "rate_limit" {
		t.Fatalf("rate-limit response code = %q, want rate_limit", ratePayload.Code)
	}
}

func TestDefaultLimiterConfiguration(t *testing.T) {
	limiter := NewClientLimiter()
	if limiter.config.requestsPerMinute != 10 {
		t.Fatalf("requestsPerMinute = %v, want 10", limiter.config.requestsPerMinute)
	}
	if limiter.config.burst != 6 {
		t.Fatalf("burst = %v, want 6", limiter.config.burst)
	}
	if limiter.config.maxConcurrentPerIP != 3 {
		t.Fatalf("maxConcurrentPerIP = %d, want 3", limiter.config.maxConcurrentPerIP)
	}
	if limiter.config.maxConcurrentGlobal != 12 {
		t.Fatalf("maxConcurrentGlobal = %d, want 12", limiter.config.maxConcurrentGlobal)
	}
}

func TestNewClientLimiterWithConfigRejectsInvalidConfig(t *testing.T) {
	config := DefaultClientLimiterConfig()
	config.MaxConcurrentPerIP = 0
	if _, err := NewClientLimiterWithConfig(config); err == nil {
		t.Fatal("NewClientLimiterWithConfig accepted zero per-IP concurrency")
	}

	config = DefaultClientLimiterConfig()
	config.RequestsPerMinute = 0
	if _, err := NewClientLimiterWithConfig(config); err == nil {
		t.Fatal("NewClientLimiterWithConfig accepted a zero request rate")
	}
}
