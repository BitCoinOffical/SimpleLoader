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
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/security/network"
)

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
	"vk.com",
	"vkuseraudio.net",
	"userapi.com",
	"vkuser.net",
	"vkvideo.ru",
	"vkuserphoto.net",
	"pinterest.com",
	"pinimg.com",
}

const (
	proxyLookupTimeout  = 4 * time.Second
	proxyDialTimeout    = 5 * time.Second
	maxProxyConnections = 32
	tunnelIdleTimeout   = 2 * time.Minute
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
}

func Start(ctx context.Context, resolver network.Resolver) (*Proxy, error) {
	return start(ctx, resolver, "tcp4", "127.0.0.1:0", (&net.Dialer{Timeout: proxyDialTimeout, KeepAlive: 30 * time.Second}).DialContext)
}

func StartOn(ctx context.Context, resolver network.Resolver, address string) (*Proxy, error) {
	if address == "" {
		return nil, errors.New("proxy listen address is empty")
	}
	return start(ctx, resolver, "tcp4", address, (&net.Dialer{Timeout: proxyDialTimeout, KeepAlive: 30 * time.Second}).DialContext)
}

func start(ctx context.Context, resolver network.Resolver, networkName, address string, dial dialContextFunc) (*Proxy, error) {
	if ctx == nil || resolver == nil || dial == nil {
		return nil, errors.New("proxy dependencies are missing")
	}

	listener, err := net.Listen(networkName, address)
	if err != nil {
		return nil, err
	}

	proxy := &Proxy{resolver: resolver, dial: dial, listener: listener, conns: make(map[net.Conn]struct{})}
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
	if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if r.Method != http.MethodConnect {
		http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
		return
	}

	host, err := ParseConnectTarget(r.Host)
	if err != nil || !IsAllowedEgressHost(host) {
		http.Error(w, "destination is not allowed", http.StatusForbidden)
		return
	}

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
		tunnel(client, upstream, buffered.Reader)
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
	for _, domain := range allowedDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

type idleReadConn struct {
	net.Conn
	timeout time.Duration
}

func (c idleReadConn) Read(value []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.Read(value)
}

type idleWriteConn struct {
	net.Conn
	timeout time.Duration
}

func (c idleWriteConn) Write(value []byte) (int, error) {
	_ = c.Conn.SetWriteDeadline(time.Now().Add(c.timeout))
	return c.Conn.Write(value)
}

type idleBufferedReader struct {
	reader  io.Reader
	conn    net.Conn
	timeout time.Duration
}

func (r idleBufferedReader) Read(value []byte) (int, error) {
	_ = r.conn.SetReadDeadline(time.Now().Add(r.timeout))
	return r.reader.Read(value)
}

func tunnel(client, upstream net.Conn, bufferedReader io.Reader) {
	tunnelWithTimeout(client, upstream, bufferedReader, tunnelIdleTimeout)
}

func tunnelWithTimeout(client, upstream net.Conn, bufferedReader io.Reader, idleTimeout time.Duration) {
	done := make(chan struct{}, 2)
	go func() {
		reader := idleBufferedReader{reader: bufferedReader, conn: client, timeout: idleTimeout}
		writer := idleWriteConn{Conn: upstream, timeout: idleTimeout}
		_, _ = io.Copy(writer, reader)
		if tcp, ok := upstream.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		reader := idleReadConn{Conn: upstream, timeout: idleTimeout}
		writer := idleWriteConn{Conn: client, timeout: idleTimeout}
		_, _ = io.Copy(writer, reader)
		if tcp, ok := client.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	_ = client.Close()
	_ = upstream.Close()
	<-done
}
