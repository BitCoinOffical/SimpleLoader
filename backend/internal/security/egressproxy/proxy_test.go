package egressproxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type resolverStub struct {
	ips []netip.Addr
	err error
}

func (r resolverStub) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return r.ips, r.err
}

func TestParseConnectTarget(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "valid host and port", input: "www.youtube.com:443", want: "www.youtube.com"},
		{name: "default port", input: "youtube.com", want: "youtube.com"},
		{name: "trailing dot normalized", input: "youtube.com.:443", want: "youtube.com"},
		{name: "non TLS port", input: "youtube.com:80", wantErr: true},
		{name: "private IPv4 literal", input: "127.0.0.1:443", wantErr: true},
		{name: "IPv6 literal", input: "[::1]:443", wantErr: true},
		{name: "userinfo rejected", input: "user@youtube.com:443", wantErr: true},
		{name: "path rejected", input: "youtube.com/path:443", wantErr: true},
		{name: "control char rejected", input: "youtube.com\r\n:443", wantErr: true},
		{name: "invalid label rejected", input: "-youtube.com:443", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseConnectTarget(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseConnectTarget() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("ParseConnectTarget() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsAllowedEgressHost(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{host: "youtube.com", want: true},
		{host: "www.youtube.com", want: true},
		{host: "rr1.googlevideo.com", want: true},
		{host: "cdninstagram.com", want: true},
		{host: "www.tikwm.com", want: true},
		{host: "foo.tikwm.com", want: false},
		{host: "www.tikwm.com.invalid", want: false},
		{host: "v45.tiktokcdn-eu.com", want: true},
		{host: "v16.tiktokcdn-eu.com", want: true},
		{host: "tiktokcdn-eu.com.other.invalid", want: false},
		{host: "nottiktokcdn-eu.com", want: false},
		{host: "vkvd524.okcdn.ru", want: true},
		{host: "vkvd640.okcdn.ru", want: true},
		{host: "vd560.okcdn.ru", want: true},
		{host: "okcdn.ru.invalid", want: false},
		{host: "notokcdn.ru", want: false},
		{host: "www.instagram.com", want: true},
		{host: "ok.ru", want: false},
		{host: "m.odnoklassniki.ru", want: false},
		{host: "mycdn.me", want: false},
		{host: "r2be.ru", want: true},
		{host: "r2be.ru.invalid", want: false},
		{host: "other.r2be.ru", want: false},
		{host: "rutube.ru", want: true},
		{host: "bl.rutube.ru", want: true},
		{host: "river-1.rutube.ru", want: true},
		{host: "river-3-354.rtbcdn.ru", want: true},
		{host: "rutube.ru.invalid", want: false},
		{host: "notrtbcdn.ru", want: false},
		{host: "vk.ru", want: true},
		{host: "m.vk.ru", want: true},
		{host: "vk.com", want: true},
		{host: "vkvideo.ru", want: true},
		{host: "vk6-8.vkuser.net", want: true},
		{host: "vk.ru.invalid", want: false},
		{host: "notvk.ru", want: false},
		{host: "pin.it", want: true},
		{host: "www.pinterest.com", want: true},
		{host: "pinterest.ru", want: true},
		{host: "www.pinterest.ru", want: true},
		{host: "v.pinimg.com", want: true},
		{host: "dgeft87wbj63p.cloudfront.net", want: true},
		{host: "d2nvs31859zcd8.cloudfront.net", want: true},
		{host: "sub.d2nvs31859zcd8.cloudfront.net", want: false},
		{host: "youtube.com.attacker.invalid", want: false},
		{host: "notyoutube.com", want: false},
		{host: "attacker.invalid", want: false},
		{host: "unrelated.cloudfront.net", want: false},
		{host: "sub.dgeft87wbj63p.cloudfront.net", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			if got := IsAllowedEgressHost(tt.host); got != tt.want {
				t.Fatalf("IsAllowedEgressHost(%q) = %v, want %v", tt.host, got, tt.want)
			}
		})
	}
}

func TestServeHTTPRejectsNonCONNECT(t *testing.T) {
	p := &Proxy{resolver: resolverStub{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8")}}}
	req := httptest.NewRequest(http.MethodGet, "http://youtube.com/", nil)
	response := httptest.NewRecorder()

	p.ServeHTTP(response, req)

	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusMethodNotAllowed)
	}
}

func TestServeHTTPRejectsNonAllowlistedHost(t *testing.T) {
	dialCalled := false
	p := &Proxy{
		resolver: resolverStub{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8")}},
		dial: func(context.Context, string, string) (net.Conn, error) {
			dialCalled = true
			return nil, errors.New("unexpected dial")
		},
	}
	req := httptest.NewRequest(http.MethodConnect, "http://attacker.invalid:443", nil)
	req.Host = "attacker.invalid:443"
	response := httptest.NewRecorder()

	p.ServeHTTP(response, req)

	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusForbidden)
	}
	if dialCalled {
		t.Fatal("dialer was called for a non-allowlisted host")
	}
}

func TestServeHTTPRejectsPrivateDNSResult(t *testing.T) {
	dialCalled := false
	p := &Proxy{
		resolver: resolverStub{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("127.0.0.1")}},
		dial: func(context.Context, string, string) (net.Conn, error) {
			dialCalled = true
			return nil, errors.New("unexpected dial")
		},
	}
	req := httptest.NewRequest(http.MethodConnect, "http://youtube.com:443", nil)
	req.Host = "youtube.com:443"
	response := httptest.NewRecorder()

	p.ServeHTTP(response, req)

	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusForbidden)
	}
	if dialCalled {
		t.Fatal("dialer was called after a mixed public/private DNS answer")
	}
}

func TestServeHTTPRejectsNon443Port(t *testing.T) {
	p := &Proxy{resolver: resolverStub{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8")}}}
	req := httptest.NewRequest(http.MethodConnect, "http://youtube.com:8443", nil)
	req.Host = "youtube.com:8443"
	response := httptest.NewRecorder()

	p.ServeHTTP(response, req)

	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusForbidden)
	}
}

func TestProxyCreatesPinnedTunnel(t *testing.T) {
	resolver := resolverStub{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8")}}
	clientSide, upstreamSide := net.Pipe()
	defer upstreamSide.Close()
	dialTarget := make(chan string, 1)
	p := &Proxy{
		resolver: resolver,
		conns:    make(map[net.Conn]struct{}),
		dial: func(_ context.Context, networkName, address string) (net.Conn, error) {
			if networkName != "tcp" {
				t.Fatalf("network = %q, want tcp", networkName)
			}
			dialTarget <- address
			return clientSide, nil
		},
	}
	go func() {
		buffer := make([]byte, 4)
		if _, err := io.ReadFull(upstreamSide, buffer); err == nil {
			_, _ = upstreamSide.Write(buffer)
		}
	}()

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: p}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	conn, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = conn.Close()
		deadline := time.Now().Add(time.Second)
		for len(proxyConnectionSlots) > 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}()
	if _, err := conn.Write([]byte("CONNECT rr1.googlevideo.com:443 HTTP/1.1\r\nHost: rr1.googlevideo.com:443\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			t.Fatal(readErr)
		}
		if line == "\r\n" {
			break
		}
	}
	if !strings.HasPrefix(status, "HTTP/1.1 200") {
		t.Fatalf("unexpected CONNECT response: %q", status)
	}
	select {
	case target := <-dialTarget:
		if target != "8.8.8.8:443" {
			t.Fatalf("dial target = %q, want pinned address 8.8.8.8:443", target)
		}
	default:
		t.Fatal("proxy dialer was not called")
	}

	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, 4)
	if _, err := io.ReadFull(reader, response); err != nil {
		t.Fatal(err)
	}
	if string(response) != "ping" {
		t.Fatalf("tunnel response = %q, want ping", string(response))
	}
}

func TestStartOnBindsAndCloses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	proxy, err := StartOn(ctx, resolverStub{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8")}}, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(proxy.URL(), "http://127.0.0.1:") {
		t.Fatalf("unexpected proxy URL: %q", proxy.URL())
	}
	if err := proxy.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestHealthEndpoint(t *testing.T) {
	p := &Proxy{}
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	response := httptest.NewRecorder()
	p.ServeHTTP(response, req)
	if response.Code != http.StatusNoContent {
		t.Fatalf("health status = %d, want %d", response.Code, http.StatusNoContent)
	}
}

func TestServeHTTPRejectsDNSFailure(t *testing.T) {
	dialCalled := false
	p := &Proxy{
		resolver: resolverStub{err: errors.New("resolver unavailable")},
		dial: func(context.Context, string, string) (net.Conn, error) {
			dialCalled = true
			return nil, errors.New("unexpected dial")
		},
	}
	request := httptest.NewRequest(http.MethodConnect, "http://youtube.com:443", nil)
	request.Host = "youtube.com:443"
	response := httptest.NewRecorder()

	p.ServeHTTP(response, request)

	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusForbidden)
	}
	if dialCalled {
		t.Fatal("dialer was called after DNS failure")
	}
}

func TestServeHTTPRejectsAtConnectionCapacity(t *testing.T) {
	deadline := time.Now().Add(time.Second)
	for len(proxyConnectionSlots) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(proxyConnectionSlots) != 0 {
		t.Fatal("previous proxy tunnel did not release its slot")
	}
	for i := 0; i < cap(proxyConnectionSlots); i++ {
		proxyConnectionSlots <- struct{}{}
	}
	defer func() {
		for len(proxyConnectionSlots) > 0 {
			<-proxyConnectionSlots
		}
	}()

	dialCalled := false
	p := &Proxy{
		resolver: resolverStub{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8")}},
		dial: func(context.Context, string, string) (net.Conn, error) {
			dialCalled = true
			return nil, errors.New("unexpected dial")
		},
	}
	request := httptest.NewRequest(http.MethodConnect, "http://youtube.com:443", nil)
	request.Host = "youtube.com:443"
	response := httptest.NewRecorder()

	p.ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if dialCalled {
		t.Fatal("dialer was called after proxy capacity was exhausted")
	}
}

func TestCloseTerminatesTrackedConnections(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	proxy, err := StartOn(ctx, resolverStub{}, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	client, upstream := net.Pipe()
	if !proxy.track(client, upstream) {
		t.Fatal("proxy did not track connections")
	}

	if err := proxy.Close(); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	defer upstream.Close()

	if _, err := client.Write([]byte("x")); err == nil {
		t.Fatal("client connection remained open after proxy shutdown")
	}
	if _, err := upstream.Write([]byte("x")); err == nil {
		t.Fatal("upstream connection remained open after proxy shutdown")
	}
}

func TestTunnelClosesIdleConnections(t *testing.T) {
	client, clientPeer := net.Pipe()
	upstream, upstreamPeer := net.Pipe()
	defer clientPeer.Close()
	defer upstreamPeer.Close()

	done := make(chan struct{})
	go func() {
		tunnelWithTimeout(client, upstream, bufio.NewReader(client), 25*time.Millisecond)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		_ = client.Close()
		_ = upstream.Close()
		t.Fatal("idle tunnel was not closed")
	}
}

func TestTunnelPreservesResponseAfterClientHalfClose(t *testing.T) {
	upstreamListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstreamListener.Close()

	clientListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer clientListener.Close()

	clientConn, err := net.Dial("tcp", clientListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.Close()

	proxyClient, err := clientListener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer proxyClient.Close()

	proxyUpstream, err := net.Dial("tcp", upstreamListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer proxyUpstream.Close()

	requestReceived := make(chan string, 1)
	response := bytes.Repeat([]byte("segment-data-"), 32*1024)
	serverErr := make(chan error, 1)
	go func() {
		serverConn, acceptErr := upstreamListener.Accept()
		if acceptErr != nil {
			serverErr <- acceptErr
			return
		}
		defer serverConn.Close()

		request, readErr := io.ReadAll(serverConn)
		if readErr != nil {
			serverErr <- readErr
			return
		}
		requestReceived <- string(request)

		// The server responds only after observing the client's FIN. A short
		// delay makes the half-close ordering deterministic: the proxy must
		// keep the reverse direction open while the server prepares its reply.
		time.Sleep(50 * time.Millisecond)
		written, writeErr := io.Copy(serverConn, bytes.NewReader(response))
		if writeErr == nil && written != int64(len(response)) {
			writeErr = io.ErrShortWrite
		}
		serverErr <- writeErr
	}()

	tunnelDone := make(chan struct{})
	go func() {
		tunnelWithTimeout(proxyClient, proxyUpstream, bufio.NewReader(proxyClient), 2*time.Second)
		close(tunnelDone)
	}()

	wantRequest := "request-body"
	if _, err := io.WriteString(clientConn, wantRequest); err != nil {
		t.Fatal(err)
	}
	if tcp, ok := clientConn.(*net.TCPConn); ok {
		if err := tcp.CloseWrite(); err != nil {
			t.Fatal(err)
		}
	}

	select {
	case gotRequest := <-requestReceived:
		if gotRequest != wantRequest {
			t.Fatalf("upstream request = %q, want %q", gotRequest, wantRequest)
		}
	case err := <-serverErr:
		t.Fatalf("upstream did not receive request: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("upstream did not observe client half-close")
	}

	_ = clientConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	gotResponse, readErr := io.ReadAll(clientConn)
	if readErr != nil {
		t.Fatalf("read response: %v", readErr)
	}
	if !bytes.Equal(gotResponse, response) {
		t.Fatalf("response length = %d, want %d", len(gotResponse), len(response))
	}

	select {
	case err := <-serverErr:
		if err != nil {
			t.Fatalf("upstream write failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("upstream response did not finish")
	}

	select {
	case <-tunnelDone:
	case <-time.After(3 * time.Second):
		t.Fatal("tunnel did not close after both directions completed")
	}
}

func TestShareEgressHosts(t *testing.T) {
	for _, h := range []string{"vk.cc", "api.vkplay.live"} {
		if !IsAllowedEgressHost(h) || IsAllowedEgressHost("evil."+h) || IsAllowedEgressHost(h+".invalid") {
			t.Error(h)
		}
	}
}
