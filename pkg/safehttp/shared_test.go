package safehttp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// clearProxyEnv makes the transports built in a test connect directly.
func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		t.Setenv(name, "")
	}
}

// countingServer returns a server that records each request's X-Test and Authorization headers and counts the
// connections it accepts.
func countingServer(t *testing.T) (server *httptest.Server, conns *atomic.Int64, seen func() []string) {
	t.Helper()

	var (
		mu    sync.Mutex
		heard []string
	)
	conns = new(atomic.Int64)
	server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		heard = append(heard, r.Header.Get("X-Test")+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = io.WriteString(w, "ok")
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)

	return server, conns, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), heard...)
	}
}

func get(t *testing.T, rt http.RoundTripper, url string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	// Drain the body so the connection goes back to the pool.
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func TestSharedTransportReusesConnectionsAcrossRoundTrippers(t *testing.T) {
	clearProxyEnv(t)
	server, conns, seen := countingServer(t)

	shared := NewSharedTransport(Options{BlockPrivateIP: true, BlockLinkLocal: true})
	t.Cleanup(shared.CloseIdleConnections)
	first := shared.RoundTripper(http.Header{"X-Test": {"first"}}, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "token-1"}))
	second := shared.RoundTripper(http.Header{"X-Test": {"second"}}, nil)

	get(t, first, server.URL)
	get(t, second, server.URL)
	get(t, first, server.URL)

	if got := conns.Load(); got != 1 {
		t.Errorf("connections = %d, want 1 shared by both round trippers", got)
	}
	want := []string{"first Bearer token-1", "second ", "first Bearer token-1"}
	if got := seen(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("headers seen = %q, want %q", got, want)
	}
}

func TestSharedTransportResolvesOncePerConnection(t *testing.T) {
	clearProxyEnv(t)
	server, conns, _ := countingServer(t)
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatalf("SplitHostPort() error = %v", err)
	}

	shared := NewSharedTransport(Options{AllowList: []string{"service.example.test"}, BlockLoopback: true})
	t.Cleanup(shared.CloseIdleConnections)
	var lookups atomic.Int64
	shared.dialer.lookupIPAddr = func(_ context.Context, host string) ([]net.IPAddr, error) {
		lookups.Add(1)
		if host != "service.example.test" {
			t.Errorf("lookup of %q, want only service.example.test", host)
		}
		return []net.IPAddr{{IP: net.IPv4(127, 0, 0, 1)}}, nil
	}

	rt := shared.RoundTripper(nil, nil)
	for range 3 {
		get(t, rt, "http://service.example.test:"+port+"/")
	}

	if got := conns.Load(); got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
	if got := lookups.Load(); got != 1 {
		t.Errorf("lookups = %d, want 1: only the dial resolves", got)
	}
}

func TestSharedTransportDialChecksBlockedDestinations(t *testing.T) {
	clearProxyEnv(t)
	server, conns, _ := countingServer(t)

	rt := NewSharedTransport(Options{BlockLoopback: true}).RoundTripper(nil, nil)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}
	_, err = rt.RoundTrip(req)
	if _, ok := errors.AsType[*BlockedAddressError](err); !ok {
		t.Fatalf("RoundTrip() error = %v, want a *BlockedAddressError", err)
	}
	if got := conns.Load(); got != 0 {
		t.Errorf("connections = %d, want none to a blocked address", got)
	}
}

func TestClientChecksRequestsSentDirectlyToTheProxy(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "reached the proxy")
	}))
	defer proxy.Close()
	clearProxyEnv(t)
	t.Setenv("HTTP_PROXY", proxy.URL)
	// The proxy's own address bypasses the proxy, so the request goes to it directly. The dialer doesn't check
	// proxy addresses, so RoundTrip must.
	t.Setenv("NO_PROXY", "127.0.0.1")

	client := NewClient(Options{BlockLoopback: true, Timeout: 5 * time.Second})
	if _, err := client.Get(proxy.URL + "/admin"); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("GET of the proxy's own address: error = %v, want it blocked", err)
	}
}

// A burst of concurrent requests to one host opens a connection for each. They all stay idle afterwards, so the next
// burst reuses them instead of dialing again.
func TestSharedTransportKeepsConcurrentConnectionsIdle(t *testing.T) {
	clearProxyEnv(t)
	const concurrent = 8

	// Each request waits until the whole burst has arrived, so none can reuse another's connection.
	var burst atomic.Pointer[sync.WaitGroup]
	conns := new(atomic.Int64)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived := burst.Load()
		arrived.Done()
		arrived.Wait()
		_, _ = io.WriteString(w, "ok")
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)

	shared := NewSharedTransport(Options{BlockPrivateIP: true, BlockLinkLocal: true})
	t.Cleanup(shared.CloseIdleConnections)
	rt := shared.RoundTripper(nil, nil)

	for range 2 {
		arrived := new(sync.WaitGroup)
		arrived.Add(concurrent)
		burst.Store(arrived)
		var requests sync.WaitGroup
		for range concurrent {
			requests.Go(func() {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
				if err != nil {
					t.Error(err)
					return
				}
				resp, err := rt.RoundTrip(req)
				if err != nil {
					t.Error(err)
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			})
		}
		requests.Wait()
	}

	if got := conns.Load(); got != concurrent {
		t.Errorf("connections = %d, want %d: the second burst reuses the first's", got, concurrent)
	}
}
