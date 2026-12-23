package egressproxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/metrics"
	"github.com/BitCoinOffical/SimpleLoader/internal/security/network"
	"go.uber.org/zap"
)

// Shorteners, the VK recordings API and Twitch VOD distributions are exact hosts.
// Keep it exact: allowing *.cloudfront.net would grant egress to unrelated tenants.
var exactAllowedHosts = []string{
	"save.brianrianrehan.com",
	"www.tikwm.com",
	"r2be.ru",
	"vk.cc",
	"api.vkplay.live",
	"dgeft87wbj63p.cloudfront.net",
	"d2nvs31859zcd8.cloudfront.net",
}

var allowedDomains = []string{
	"youtube.com",
	"youtu.be",
	"googlevideo.com",
	"instagr.am",
	"pin.it",
	"googleapis.com",
	"googleusercontent.com",
	"ytimg.com",
	"ggpht.com",
	"gvt1.com",
	"tiktok.com",
	"tiktokcdn.com",
	"tiktokv.com",
	"tiktokcdn-us.com",
	"tiktokcdn-eu.com",
	"byteoversea.com",
	"ibytedtos.com",
	"ipstatp.com",
	"muscdn.com",
	"ttwstatic.com",
	"twitch.tv",
	"ttvnw.net",
	"jtvnw.net",
	"twitchcdn.net",
	"instagram.com",
	"cdninstagram.com",
	"fbcdn.net",
	"okcdn.ru", // VK Video and Clips still serve media here.
	"rutube.ru",
	"rtbcdn.ru",
	"vk.com",
	"vk.ru",
	"vkuseraudio.net",
	"userapi.com",
	"vkuser.net",
	"vkvideo.ru",
	"vkuserphoto.net",
	"pinterest.com",
	"pinterest.ru",
	"pinimg.com",
}

const (
	proxyLookupTimeout  = 7 * time.Second
	proxyDialTimeout    = 5 * time.Second
	maxProxyConnections = 96
	// A tunnel is idle only when NEITHER direction has moved data for this
	// long. A long media response keeps the request direction silent for
	// minutes, and that silence alone must never terminate the tunnel.
	tunnelIdleTimeout = 2 * time.Minute
	// After one peer has finished sending, the opposite direction may keep
	// draining, but a silent half-closed tunnel is released much sooner so it
	// does not pin a connection slot.
	tunnelHalfCloseTimeout = 30 * time.Second
	tunnelBufferSize       = 64 << 10
)

type dialContextFunc func(context.Context, string, string) (net.Conn, error)

type Proxy struct {
	resolver network.Resolver
	dial     dialContextFunc
	listener net.Listener
	server   *http.Server
	close    sync.Once
	connMu   sync.Mutex
	conns    map[net.Conn]struct{}
	closed   bool
	logger   *zap.Logger
}

func Start(ctx context.Context, resolver network.Resolver) (*Proxy, error) {
	return start(ctx, resolver, "tcp4", "127.0.0.1:0", (&net.Dialer{Timeout: proxyDialTimeout, KeepAlive: 30 * time.Second}).DialContext, zap.NewNop())
}

func StartOn(ctx context.Context, resolver network.Resolver, address string) (*Proxy, error) {
	return StartOnWithLogger(ctx, resolver, address, zap.NewNop())
}

func StartOnWithLogger(ctx context.Context, resolver network.Resolver, address string, logger *zap.Logger) (*Proxy, error) {
	if address == "" {
		return nil, errors.New("proxy listen address is empty")
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return start(ctx, resolver, "tcp4", address, (&net.Dialer{Timeout: proxyDialTimeout, KeepAlive: 30 * time.Second}).DialContext, logger)
}

func start(ctx context.Context, resolver network.Resolver, networkName, address string, dial dialContextFunc, logger *zap.Logger) (*Proxy, error) {
	if ctx == nil || resolver == nil || dial == nil {
		return nil, errors.New("proxy dependencies are missing")
	}

	listener, err := net.Listen(networkName, address)
	if err != nil {
		return nil, err
	}

	proxy := &Proxy{resolver: resolver, dial: dial, listener: listener, conns: make(map[net.Conn]struct{}), logger: logger}
	proxy.server = &http.Server{
		Handler:           proxy,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	go func() {
		_ = proxy.server.Serve(listener)
	}()

	go func() {
		<-ctx.Done()
		_ = proxy.Close()
	}()

	return proxy, nil
}

func (p *Proxy) URL() string {
	return "http://" + p.listener.Addr().String()
}

func (p *Proxy) Close() error {
	var closeErr error
	p.close.Do(func() {
		p.connMu.Lock()
		p.closed = true
		connections := make([]net.Conn, 0, len(p.conns))
		for connection := range p.conns {
			connections = append(connections, connection)
		}
		p.conns = make(map[net.Conn]struct{})
		p.connMu.Unlock()

		closeErr = p.server.Close()
		for _, connection := range connections {
			_ = connection.Close()
		}
	})
	if errors.Is(closeErr, http.ErrServerClosed) {
		return nil
	}
	return closeErr
}

func (p *Proxy) track(client, upstream net.Conn) bool {
	p.connMu.Lock()
	defer p.connMu.Unlock()
	if p.closed {
		return false
	}
	p.conns[client] = struct{}{}
	p.conns[upstream] = struct{}{}
	return true
}

func (p *Proxy) untrack(client, upstream net.Conn) {
	p.connMu.Lock()
	delete(p.conns, client)
	delete(p.conns, upstream)
	p.connMu.Unlock()
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	logger := p.logger
	if logger == nil {
		logger = zap.NewNop()
	}

	if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if r.Method != http.MethodConnect {
		http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
		return
	}

	host, err := ParseConnectTarget(r.Host)
	if err != nil {
		logger.Warn("egress CONNECT rejected", zap.String("stage", "parse_target"), zap.String("authority", r.Host), zap.Error(err))
		http.Error(w, "destination is not allowed", http.StatusForbidden)
		return
	}
	if !IsAllowedEgressHost(host) {
		metrics.Send(host, "proxy", "domain", 403, 0)
		logger.Warn("egress CONNECT rejected", zap.String("stage", "domain_allowlist"), zap.String("host", host))
		http.Error(w, "destination is not allowed", http.StatusForbidden)
		return
	}
	logger.Debug("egress CONNECT requested", zap.String("host", host))

	slotHeld := false
	select {
	case proxyConnectionSlots <- struct{}{}:
		slotHeld = true
	case <-r.Context().Done():
		return
	default:
		http.Error(w, "proxy capacity reached", http.StatusServiceUnavailable)
		return
	}
	defer func() {
		if slotHeld {
			<-proxyConnectionSlots
		}
	}()

	lookupCtx, cancel := context.WithTimeout(r.Context(), proxyLookupTimeout)
	ips, err := network.LookupPublicIPs(lookupCtx, p.resolver, host)
	if err != nil {
		cancel()
		metrics.Send(host, "proxy", "dns", 403, 0)
		logger.Warn("egress CONNECT rejected", zap.String("stage", "public_dns_validation"), zap.String("host", host), zap.Error(err))
		http.Error(w, "destination is not publicly reachable", http.StatusForbidden)
		return
	}

	var upstream net.Conn
	for _, ip := range ips {
		if !network.IsPublicIP(ip) {
			continue
		}
		upstream, err = p.dial(lookupCtx, "tcp", net.JoinHostPort(ip.String(), "443"))
		if err == nil {
			break
		}
	}
	cancel()

	if err != nil || upstream == nil {
		if cache, ok := p.resolver.(interface{ Forget(string) }); ok && r.Context().Err() == nil {
			cache.Forget(host)
		}
		metrics.Send(host, "proxy", "connect", 502, 0)
		logger.Warn("egress CONNECT failed", zap.String("stage", "upstream_dial"), zap.String("host", host), zap.Error(err))
		http.Error(w, "destination connection failed", http.StatusBadGateway)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "connection upgrade unavailable", http.StatusInternalServerError)
		return
	}

	client, buffered, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}

	if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = client.Close()
		_ = upstream.Close()
		return
	}
	if err := buffered.Flush(); err != nil {
		_ = client.Close()
		_ = upstream.Close()
		return
	}

	if !p.track(client, upstream) {
		_ = client.Close()
		_ = upstream.Close()
		return
	}

	slotHeld = false
	go func() {
		defer func() { <-proxyConnectionSlots }()
		defer p.untrack(client, upstream)
		started := time.Now()
		result := tunnel(client, upstream, buffered.Reader)
		// One line per tunnel answers "who closed the connection and after
		// how many bytes" without logging any request content.
		fields := []zap.Field{
			zap.String("host", host),
			zap.Int64("bytes_to_upstream", result.BytesToUpstream),
			zap.Int64("bytes_to_client", result.BytesToClient),
			zap.String("client_side_end", result.ClientEnd),
			zap.String("upstream_side_end", result.UpstreamEnd),
			zap.Duration("duration", time.Since(started)),
		}
		if result.failed() {
			// Resets and broken writes are always worth a line.
			logger.Info("egress tunnel failed", fields...)
		} else {
			logger.Debug("egress tunnel closed", fields...)
		}
	}()
}

var proxyConnectionSlots = make(chan struct{}, maxProxyConnections)

func ParseConnectTarget(authority string) (string, error) {
	if authority == "" || strings.ContainsAny(authority, "\r\n\t /\\@") {
		return "", errors.New("invalid proxy authority")
	}

	host, port, err := net.SplitHostPort(authority)
	if err != nil {
		if strings.Contains(authority, ":") {
			return "", errors.New("invalid proxy port")
		}
		host = authority
		port = "443"
	}
	if port != "443" {
		return "", errors.New("only HTTPS proxy tunnels are allowed")
	}

	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if !validHostname(host) {
		return "", errors.New("invalid proxy hostname")
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", errors.New("IP literal destinations are not allowed")
	}

	return host, nil
}

func validHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
				return false
			}
		}
	}
	return true
}

func IsAllowedEgressHost(host string) bool {
	for _, exactHost := range exactAllowedHosts {
		if host == exactHost {
			return true
		}
	}
	for _, domain := range allowedDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

// TunnelResult describes how a CONNECT tunnel ended. The *End fields say why
// the proxy stopped reading from that peer.
type TunnelResult struct {
	BytesToUpstream int64
	BytesToClient   int64
	ClientEnd       string
	UpstreamEnd     string
}

func (r TunnelResult) failed() bool {
	for _, end := range []string{r.ClientEnd, r.UpstreamEnd} {
		if strings.HasPrefix(end, endReadPrefix) || strings.HasPrefix(end, endWritePrefix) {
			return true
		}
	}
	return false
}

const (
	endEOF         = "eof"
	endIdle        = "idle_timeout"
	endPeerClosed  = "closed_after_peer_failure"
	endReadPrefix  = "read_error: "
	endWritePrefix = "write_error: "
)

var tunnelBuffers = sync.Pool{New: func() any {
	buffer := make([]byte, tunnelBufferSize)
	return &buffer
}}

// tunnelState is shared by both copy directions of one tunnel so that the
// idle timeout is a property of the tunnel, not of a single direction.
type tunnelState struct {
	mu       sync.Mutex
	idle     time.Duration
	lastData atomic.Int64
	aborted  atomic.Bool
}

func (s *tunnelState) touch() { s.lastData.Store(time.Now().UnixNano()) }

func (s *tunnelState) armRead(conn net.Conn) {
	s.mu.Lock()
	_ = conn.SetReadDeadline(time.Now().Add(s.idle))
	s.mu.Unlock()
}

func (s *tunnelState) armWrite(conn net.Conn) {
	s.mu.Lock()
	_ = conn.SetWriteDeadline(time.Now().Add(s.idle))
	s.mu.Unlock()
}

// idleFor reports how long the whole tunnel has been silent and the timeout
// that currently applies.
func (s *tunnelState) idleFor() (time.Duration, time.Duration) {
	s.mu.Lock()
	limit := s.idle
	s.mu.Unlock()
	return time.Duration(time.Now().UnixNano() - s.lastData.Load()), limit
}

// shorten lowers the idle timeout and re-arms reads that are already blocked
// with the previous, longer deadline.
func (s *tunnelState) shorten(limit time.Duration, conns ...net.Conn) {
	s.mu.Lock()
	if limit < s.idle {
		s.idle = limit
	}
	deadline := time.Now().Add(s.idle)
	for _, conn := range conns {
		_ = conn.SetReadDeadline(deadline)
	}
	s.mu.Unlock()
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// copyDirection moves bytes from src to dst until src reports EOF, the tunnel
// as a whole is idle, or an I/O error occurs. It returns the number of bytes
// delivered and a short reason.
func copyDirection(dst net.Conn, src io.Reader, srcConn net.Conn, state *tunnelState) (int64, string) {
	holder := tunnelBuffers.Get().(*[]byte)
	defer tunnelBuffers.Put(holder)
	buffer := *holder

	var total int64
	for {
		state.armRead(srcConn)
		n, readErr := src.Read(buffer)
		if n > 0 {
			state.touch()
			state.armWrite(dst)
			written, writeErr := dst.Write(buffer[:n])
			total += int64(written)
			if writeErr != nil {
				if state.aborted.Load() {
					return total, endPeerClosed
				}
				return total, endWritePrefix + writeErr.Error()
			}
			state.touch()
		}
		if readErr == nil {
			continue
		}
		if errors.Is(readErr, io.EOF) {
			return total, endEOF
		}
		if state.aborted.Load() {
			return total, endPeerClosed
		}
		if isTimeout(readErr) {
			// This direction was silent, but the tunnel is alive while the
			// other direction is still moving data.
			if silent, limit := state.idleFor(); silent < limit {
				continue
			}
			return total, endIdle
		}
		return total, endReadPrefix + readErr.Error()
	}
}

func closeWrite(conn net.Conn) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
}

func tunnel(client, upstream net.Conn, bufferedReader io.Reader) TunnelResult {
	return tunnelWithTimeouts(client, upstream, bufferedReader, tunnelIdleTimeout, tunnelHalfCloseTimeout)
}

func tunnelWithTimeout(client, upstream net.Conn, bufferedReader io.Reader, idleTimeout time.Duration) TunnelResult {
	halfClose := tunnelHalfCloseTimeout
	if idleTimeout < halfClose {
		halfClose = idleTimeout
	}
	return tunnelWithTimeouts(client, upstream, bufferedReader, idleTimeout, halfClose)
}

// tunnelWithTimeouts relays a CONNECT tunnel.
//
//   - Clean EOF from one peer is propagated as a TCP half-close; the opposite
//     direction keeps flowing, so a response is never truncated because the
//     request side finished first.
//   - Any other failure tears down both sockets immediately: the tunnel carries
//     TLS, and a partially broken TLS stream cannot be continued.
//   - The idle timeout applies to the tunnel as a whole.
func tunnelWithTimeouts(client, upstream net.Conn, bufferedReader io.Reader, idleTimeout, halfCloseTimeout time.Duration) TunnelResult {
	state := &tunnelState{idle: idleTimeout}
	state.touch()

	// Bytes the HTTP server read past the CONNECT header belong to the
	// tunnel. Everything after them is read from the socket directly.
	var clientReader io.Reader = client
	if bufferedReader != nil {
		clientReader = bufferedReader
	}

	type outcome struct {
		fromClient bool
		bytes      int64
		reason     string
	}
	finished := make(chan outcome, 2)
	closeBoth := func() {
		state.aborted.Store(true)
		_ = client.Close()
		_ = upstream.Close()
	}

	go func() {
		n, reason := copyDirection(upstream, clientReader, client, state)
		finished <- outcome{fromClient: true, bytes: n, reason: reason}
	}()
	go func() {
		n, reason := copyDirection(client, upstream, upstream, state)
		finished <- outcome{fromClient: false, bytes: n, reason: reason}
	}()

	var result TunnelResult
	record := func(o outcome) {
		if o.fromClient {
			result.BytesToUpstream, result.ClientEnd = o.bytes, o.reason
		} else {
			result.BytesToClient, result.UpstreamEnd = o.bytes, o.reason
		}
	}

	first := <-finished
	record(first)
	if first.reason == endEOF {
		if first.fromClient {
			closeWrite(upstream)
		} else {
			closeWrite(client)
		}
		state.shorten(halfCloseTimeout, client, upstream)
	} else {
		closeBoth()
	}

	record(<-finished)
	closeBoth()
	return result
}
