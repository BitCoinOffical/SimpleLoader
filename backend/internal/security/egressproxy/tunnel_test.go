package egressproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// tcpPair returns two connected TCP sockets (dialer side, acceptor side).
func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dialed, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = dialed.Close()
		_ = accepted.Close()
	})
	return dialed, accepted
}

// The request direction of a media download is silent while the response is
// streamed. With a per-direction idle timeout the tunnel was torn down in the
// middle of the body once the client had been quiet for the timeout.
func TestTunnelKeepsLongResponseWhileRequestSideIsSilent(t *testing.T) {
	clientApp, proxyClient := tcpPair(t)
	proxyUpstream, server := tcpPair(t)

	const idle = 120 * time.Millisecond
	const chunks = 12
	chunk := bytes.Repeat([]byte("m"), 8<<10)

	// The origin behaves like a CDN edge that treats a FIN from the client as
	// an aborted request: it stops sending the body as soon as it sees EOF.
	prematureEOF := make(chan struct{}, 1)
	go func() {
		request := make([]byte, 3)
		if _, err := io.ReadFull(server, request); err != nil {
			return
		}
		aborted := make(chan struct{})
		go func() {
			if _, err := server.Read(make([]byte, 1)); err != nil {
				close(aborted)
			}
		}()
		// The whole response takes several idle periods, but data keeps
		// moving, so the tunnel is never idle.
		for i := 0; i < chunks; i++ {
			select {
			case <-aborted:
				prematureEOF <- struct{}{}
				_ = server.Close()
				return
			default:
			}
			if _, err := server.Write(chunk); err != nil {
				return
			}
			time.Sleep(idle / 2)
		}
		_ = server.Close()
	}()

	results := make(chan TunnelResult, 1)
	go func() {
		results <- tunnelWithTimeout(proxyClient, proxyUpstream, bufio.NewReader(proxyClient), idle)
	}()

	if _, err := clientApp.Write([]byte("GET")); err != nil {
		t.Fatal(err)
	}
	_ = clientApp.SetReadDeadline(time.Now().Add(5 * time.Second))
	body, err := io.ReadAll(clientApp)
	if err != nil {
		t.Fatalf("response was interrupted after %d bytes: %v", len(body), err)
	}
	select {
	case <-prematureEOF:
		t.Fatalf("proxy half-closed the origin connection while the response was still streaming (%d bytes delivered)", len(body))
	default:
	}
	if want := chunks * len(chunk); len(body) != want {
		t.Fatalf("response truncated: got %d bytes, want %d", len(body), want)
	}
	_ = clientApp.Close()

	select {
	case result := <-results:
		if result.UpstreamEnd != endEOF {
			t.Fatalf("upstream side ended with %q, want %q", result.UpstreamEnd, endEOF)
		}
		if result.BytesToClient != int64(chunks*len(chunk)) || result.BytesToUpstream != 3 {
			t.Fatalf("unexpected byte counters: %+v", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tunnel did not finish")
	}
}

func TestTunnelReportsIdleTimeoutOnlyWhenBothDirectionsAreSilent(t *testing.T) {
	_, proxyClient := tcpPair(t)
	proxyUpstream, _ := tcpPair(t)

	started := time.Now()
	result := tunnelWithTimeout(proxyClient, proxyUpstream, bufio.NewReader(proxyClient), 60*time.Millisecond)
	if elapsed := time.Since(started); elapsed < 50*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("idle tunnel closed after %s", elapsed)
	}
	if result.ClientEnd != endIdle && result.UpstreamEnd != endIdle {
		t.Fatalf("no direction reported an idle timeout: %+v", result)
	}
}

// An origin that closes a keep-alive connection must be visible to the client
// as EOF, and a client that never closes its side must not pin a tunnel slot
// for the full idle timeout.
func TestTunnelReleasesHalfClosedTunnelAfterShortTimeout(t *testing.T) {
	clientApp, proxyClient := tcpPair(t)
	proxyUpstream, server := tcpPair(t)

	results := make(chan TunnelResult, 1)
	started := time.Now()
	go func() {
		results <- tunnelWithTimeouts(proxyClient, proxyUpstream, bufio.NewReader(proxyClient), 30*time.Second, 80*time.Millisecond)
	}()

	if _, err := server.Write([]byte("bye")); err != nil {
		t.Fatal(err)
	}
	_ = server.Close()

	_ = clientApp.SetReadDeadline(time.Now().Add(2 * time.Second))
	body, err := io.ReadAll(clientApp)
	if err != nil || string(body) != "bye" {
		t.Fatalf("client did not observe a clean EOF: body=%q err=%v", body, err)
	}

	// clientApp stays open on purpose.
	select {
	case result := <-results:
		if result.UpstreamEnd != endEOF {
			t.Fatalf("upstream side ended with %q", result.UpstreamEnd)
		}
		if elapsed := time.Since(started); elapsed > 5*time.Second {
			t.Fatalf("half-closed tunnel lingered for %s", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("half-closed tunnel was not released")
	}
}

// A reset from the origin is not a clean end of stream. The client must see
// the failure promptly instead of waiting for an idle timeout.
func TestTunnelPropagatesUpstreamResetImmediately(t *testing.T) {
	clientApp, proxyClient := tcpPair(t)
	proxyUpstream, server := tcpPair(t)

	results := make(chan TunnelResult, 1)
	go func() {
		results <- tunnelWithTimeout(proxyClient, proxyUpstream, bufio.NewReader(proxyClient), 30*time.Second)
	}()

	if _, err := server.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	// Let the proxy forward the bytes before the origin aborts.
	received := make([]byte, len("partial"))
	_ = clientApp.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(clientApp, received); err != nil {
		t.Fatal(err)
	}
	_ = server.(*net.TCPConn).SetLinger(0)
	_ = server.Close()

	_ = clientApp.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := clientApp.Read(make([]byte, 1)); err == nil {
		t.Fatal("client read succeeded after the origin reset the connection")
	} else if isTimeout(err) {
		t.Fatal("client was left waiting after the origin reset the connection")
	}

	select {
	case result := <-results:
		if !strings.HasPrefix(result.UpstreamEnd, endReadPrefix) {
			t.Fatalf("upstream side ended with %q, want a read error", result.UpstreamEnd)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tunnel did not finish after reset")
	}
}

// End-to-end scenario close to a real media download: an HTTPS client talks to
// a TLS origin through the proxy with CONNECT, reuses the tunnel for several
// requests, receives large and slow bodies, and survives the origin closing
// the keep-alive connection. Every body is verified by SHA-256.
func TestProxyCarriesTLSDownloadsEndToEnd(t *testing.T) {
	waitForFreeSlots(t)

	payload := func(size int) []byte {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(i*31 + i>>8)
		}
		return data
	}
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		data := payload(size)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		if r.URL.Query().Get("close") == "1" {
			w.Header().Set("Connection", "close")
		}
		if r.URL.Query().Get("slow") == "1" {
			flusher, _ := w.(http.Flusher)
			for offset := 0; offset < len(data); offset += 64 << 10 {
				end := offset + 64<<10
				if end > len(data) {
					end = len(data)
				}
				_, _ = w.Write(data[offset:end])
				if flusher != nil {
					flusher.Flush()
				}
				time.Sleep(15 * time.Millisecond)
			}
			return
		}
		_, _ = w.Write(data)
	}))
	origin.StartTLS()
	defer origin.Close()
	originAddress := origin.Listener.Addr().String()

	dials := make(chan string, 16)
	proxy := &Proxy{
		resolver: resolverStub{ips: []netip.Addr{netip.MustParseAddr("8.8.8.8")}},
		conns:    make(map[net.Conn]struct{}),
		dial: func(ctx context.Context, networkName, address string) (net.Conn, error) {
			dials <- address
			// The proxy believes it dials the validated public address; the
			// test redirects that single dial to the local TLS origin.
			return (&net.Dialer{}).DialContext(ctx, "tcp4", originAddress)
		},
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: proxy}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	proxyURL, _ := url.Parse("http://" + listener.Addr().String())
	transport := &http.Transport{
		Proxy:             http.ProxyURL(proxyURL),
		ForceAttemptHTTP2: false,
		TLSClientConfig: &tls.Config{
			RootCAs:    origin.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
			ServerName: "example.com",
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 20 * time.Second}

	fetch := func(query string, size int) {
		t.Helper()
		response, err := client.Get("https://rr1.googlevideo.com/segment?size=" + strconv.Itoa(size) + query)
		if err != nil {
			t.Fatalf("GET %s: %v", query, err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatalf("read %s after %d bytes: %v", query, len(body), err)
		}
		if sha256.Sum256(body) != sha256.Sum256(payload(size)) {
			t.Fatalf("body mismatch for %s: got %d bytes, want %d", query, len(body), size)
		}
	}

	// Several segments over one keep-alive tunnel.
	for i := 0; i < 5; i++ {
		fetch("&n="+strconv.Itoa(i), 3<<20)
	}
	// A slow body: the request direction stays silent the whole time.
	fetch("&slow=1", 2<<20)
	if got := len(dials); got != 1 {
		t.Fatalf("keep-alive tunnel was not reused: %d upstream dials", got)
	}
	// The origin closes the connection after this response...
	fetch("&close=1", 1<<20)
	// ...and the next request must transparently use a fresh tunnel.
	fetch("&after-close=1", 1<<20)
	if got := len(dials); got != 2 {
		t.Fatalf("expected exactly one new tunnel after the origin closed, got %d dials", got)
	}
	for len(dials) > 0 {
		if address := <-dials; address != "8.8.8.8:443" {
			t.Fatalf("proxy dialed %q instead of the validated address", address)
		}
	}

	transport.CloseIdleConnections()
	waitForFreeSlots(t)
}

func waitForFreeSlots(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(proxyConnectionSlots) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(proxyConnectionSlots) != 0 {
		t.Fatalf("%d tunnel slots are still held", len(proxyConnectionSlots))
	}
}
