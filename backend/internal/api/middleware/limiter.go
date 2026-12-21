package middleware

import (
	"errors"
	"math"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type ClientLimiterConfig struct {
	RequestsPerMinute   float64
	Burst               float64
	MaxConcurrentPerIP  int
	MaxConcurrentGlobal int
	MaxTrackedClients   int
	ClientTTL           time.Duration
}

type limiterConfig struct {
	requestsPerMinute   float64
	burst               float64
	maxConcurrentPerIP  int
	maxConcurrentGlobal int
	maxTrackedClients   int
	clientTTL           time.Duration
}

type clientState struct {
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
	active     int
}

type ClientLimiter struct {
	mu          sync.Mutex
	clients     map[string]*clientState
	config      limiterConfig
	activeTotal int
	nextCleanup time.Time
	waiting     chan struct{}
}

func DefaultClientLimiterConfig() ClientLimiterConfig {
	return ClientLimiterConfig{
		RequestsPerMinute:   10,
		Burst:               6,
		MaxConcurrentPerIP:  3,
		MaxConcurrentGlobal: 12,
		MaxTrackedClients:   20000,
		ClientTTL:           15 * time.Minute,
	}
}

func NewClientLimiter() *ClientLimiter {
	limiter, _ := NewClientLimiterWithConfig(DefaultClientLimiterConfig())
	return limiter
}

func NewClientLimiterWithConfig(config ClientLimiterConfig) (*ClientLimiter, error) {
	if math.IsNaN(config.RequestsPerMinute) || math.IsInf(config.RequestsPerMinute, 0) || config.RequestsPerMinute <= 0 {
		return nil, errors.New("requests per minute must be positive and finite")
	}
	if math.IsNaN(config.Burst) || math.IsInf(config.Burst, 0) || config.Burst < 1 {
		return nil, errors.New("burst must be at least 1")
	}
	if config.MaxConcurrentPerIP < 1 || config.MaxConcurrentGlobal < 1 {
		return nil, errors.New("concurrency limits must be at least 1")
	}
	if config.MaxTrackedClients < 1 || config.ClientTTL <= 0 {
		return nil, errors.New("client tracking limits must be positive")
	}

	return &ClientLimiter{
		clients: make(map[string]*clientState),
		waiting: make(chan struct{}, 12),
		config: limiterConfig{
			requestsPerMinute:   config.RequestsPerMinute,
			burst:               config.Burst,
			maxConcurrentPerIP:  config.MaxConcurrentPerIP,
			maxConcurrentGlobal: config.MaxConcurrentGlobal,
			maxTrackedClients:   config.MaxTrackedClients,
			clientTTL:           config.ClientTTL,
		},
	}, nil
}

func newClientLimiter(config limiterConfig) *ClientLimiter {
	return &ClientLimiter{clients: make(map[string]*clientState), config: config}
}

func (l *ClientLimiter) AllowRequest(ip string, now time.Time) (bool, time.Duration) {
	if ip == "" {
		return false, time.Second
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	state := l.getOrCreateLocked(ip, now)
	if state == nil {
		return false, time.Second
	}

	elapsed := now.Sub(state.lastRefill).Seconds()
	if elapsed > 0 {
		state.tokens = math.Min(l.config.burst, state.tokens+elapsed*l.config.requestsPerMinute/60)
		state.lastRefill = now
	}
	state.lastSeen = now

	if state.tokens < 1 {
		missing := 1 - state.tokens
		seconds := missing * 60 / l.config.requestsPerMinute
		return false, time.Duration(math.Ceil(seconds * float64(time.Second)))
	}

	state.tokens--
	return true, 0
}

func (l *ClientLimiter) TryAcquire(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	state := l.getOrCreateLocked(ip, now)
	if state == nil || state.active >= l.config.maxConcurrentPerIP || l.activeTotal >= l.config.maxConcurrentGlobal {
		return false
	}

	state.active++
	state.lastSeen = now
	l.activeTotal++
	return true
}

func (l *ClientLimiter) Release(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if state := l.clients[ip]; state != nil && state.active > 0 {
		state.active--
		l.activeTotal--
	}
}

func (l *ClientLimiter) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		ip, ok := clientIP(c)
		if !ok {
			c.AbortWithStatusJSON(400, gin.H{"error": "Не удалось определить адрес подключения."})
			return
		}

		now := time.Now()
		allowed, retryAfter := l.AllowRequest(ip, now)
		if !allowed {
			setRetryAfter(c, retryAfter)
			c.AbortWithStatusJSON(429, gin.H{
				"code":  "rate_limit",
				"error": "Похоже, запросов слишком много. Подождите немного и попробуйте снова.",
			})
			return
		}

		if !l.TryAcquire(ip, now) && !l.waitForDownload(c, ip) {
			c.Header("Retry-After", "1")
			c.AbortWithStatusJSON(429, gin.H{
				"code":  "concurrency_limit",
				"error": "Сервер занят. Дождитесь завершения активных задач и повторите попытку.",
			})
			return
		}

		defer l.Release(ip)
		c.Next()
	}
}

func (l *ClientLimiter) getOrCreateLocked(ip string, now time.Time) *clientState {
	l.cleanupLocked(now, false)
	state := l.clients[ip]
	if state != nil {
		return state
	}

	if len(l.clients) >= l.config.maxTrackedClients {
		l.cleanupLocked(now, true)
	}
	if len(l.clients) >= l.config.maxTrackedClients {
		return nil
	}

	state = &clientState{
		tokens:     l.config.burst,
		lastRefill: now,
		lastSeen:   now,
	}
	l.clients[ip] = state
	return state
}

func (l *ClientLimiter) cleanupLocked(now time.Time, force bool) {
	if !force && now.Before(l.nextCleanup) {
		return
	}

	for ip, state := range l.clients {
		if state.active == 0 && now.Sub(state.lastSeen) >= l.config.clientTTL {
			delete(l.clients, ip)
		}
	}
	l.nextCleanup = now.Add(time.Minute)
}

func clientIP(c *gin.Context) (string, bool) {
	ip, err := netip.ParseAddr(c.ClientIP())
	if err != nil || ip.Zone() != "" {
		return "", false
	}

	ip = ip.Unmap()
	if ip.Is6() {
		prefix, err := ip.Prefix(64)
		if err != nil {
			return "", false
		}
		return prefix.Masked().String(), true
	}

	return ip.String(), true
}

func setRetryAfter(c *gin.Context, duration time.Duration) {
	seconds := int(math.Ceil(duration.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	c.Header("Retry-After", strconv.Itoa(seconds))
}

// Bound both waiting requests and time. Only native downloads wait, and
// the request has already consumed its rate token.
func (l *ClientLimiter) waitForDownload(c *gin.Context, ip string) bool {
	if _, ok := c.Writer.(*receiptWriter); !ok {
		return false
	}
	select {
	case l.waiting <- struct{}{}:
		defer func() { <-l.waiting }()
	default:
		return false
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return false
		case <-deadline.C:
			return false
		case <-tick.C:
			if l.TryAcquire(ip, time.Now()) {
				return true
			}
		}
	}
}
