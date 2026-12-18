package safehttp

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestClientRetriesConnectionFailuresWithoutReplayingRequest(t *testing.T) {
	for _, tt := range []struct {
		name         string
		retryTimeout time.Duration
		dialErrors   []error
		wantDials    int
		wantRequests int32
		wantErr      error
	}{
		{
			name:         "transient routing failures",
			retryTimeout: time.Second,
			dialErrors:   []error{syscall.ECONNREFUSED, syscall.EHOSTUNREACH, syscall.ENETUNREACH},
			wantDials:    4,
			wantRequests: 1,
		},
		{
			name:       "retries disabled by default",
			dialErrors: []error{syscall.ECONNREFUSED},
			wantDials:  1,
			wantErr:    syscall.ECONNREFUSED,
		},
		{
			name:         "permanent failure is not retried",
			retryTimeout: time.Second,
			dialErrors:   []error{syscall.EPERM},
			wantDials:    1,
			wantErr:      syscall.EPERM,
		},
		{
			name:         "retry budget expires",
			retryTimeout: 10 * time.Millisecond,
			dialErrors:   []error{syscall.ECONNREFUSED},
			wantDials:    1,
			wantErr:      context.DeadlineExceeded,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodPost {
					t.Errorf("method = %s, want POST", r.Method)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			client := NewClient(Options{DialRetryTimeout: tt.retryTimeout})
			transport := client.Transport.(checkingTransport)
			defer transport.base.(*http.Transport).CloseIdleConnections()
			var dials atomic.Int32
			transport.dialer.dialer.Control = func(string, string, syscall.RawConn) error {
				attempt := int(dials.Add(1))
				if attempt <= len(tt.dialErrors) {
					return tt.dialErrors[attempt-1]
				}
				return nil
			}
			resp, err := client.Post(server.URL, "application/json", strings.NewReader(`{"method":"initialize"}`))
			if resp != nil {
				resp.Body.Close()
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Post() error = %v, want %v", err, tt.wantErr)
			}
			if int(dials.Load()) != tt.wantDials || requests.Load() != tt.wantRequests {
				t.Fatalf("dials = %d, requests = %d; want %d dials and %d requests", dials.Load(), requests.Load(), tt.wantDials, tt.wantRequests)
			}
		})
	}
}

func TestClientBlocksLoopbackLiteralIP(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("request should have been blocked before reaching server")
	}))
	defer ts.Close()

	_, err := NewClient(Options{BlockLoopback: true}).Get(ts.URL)
	if err == nil {
		t.Fatal("expected loopback IP to be blocked")
	}
	if !strings.Contains(err.Error(), "blocked loopback IP") {
		t.Fatalf("expected loopback error, got %v", err)
	}
}

func TestClientBlocksUnspecifiedAddresses(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("request should have been blocked before reaching server")
	}))
	defer ts.Close()

	serverURL, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}

	for _, host := range []string{"0.0.0.0", "[::]", "[::ffff:0.0.0.0]"} {
		t.Run(host, func(t *testing.T) {
			_, err := NewClient(Options{BlockLoopback: true}).Get("http://" + host + ":" + serverURL.Port())
			if err == nil || !strings.Contains(err.Error(), "blocked unspecified IP") {
				t.Fatalf("expected unspecified IP to be blocked, got %v", err)
			}
		})
	}
}

func TestClientBlocksLoopbackHostname(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("request should have been blocked before reaching server")
	}))
	defer ts.Close()

	_, err := NewClient(Options{BlockLoopback: true}).Get(strings.Replace(ts.URL, "127.0.0.1", "localhost", 1))
	if err == nil {
		t.Fatal("expected localhost to resolve to a blocked loopback IP")
	}
	if !strings.Contains(err.Error(), "blocked loopback IP") {
		t.Fatalf("expected loopback error, got %v", err)
	}
}

func TestClientBlocksPrivateIP(t *testing.T) {
	_, err := NewClient(Options{BlockPrivateIP: true}).Get("http://192.168.0.1/.well-known/oauth-protected-resource")
	if err == nil {
		t.Fatal("expected private IP to be blocked")
	}
	if !strings.Contains(err.Error(), "blocked private IP") {
		t.Fatalf("expected private IP error, got %v", err)
	}
}

func TestClientBlocksLinkLocalIP(t *testing.T) {
	_, err := NewClient(Options{BlockLinkLocal: true}).Get("http://169.254.169.254/latest/meta-data")
	if err == nil {
		t.Fatal("expected link-local IP to be blocked")
	}
	if !strings.Contains(err.Error(), "blocked link-local IP") {
		t.Fatalf("expected link-local IP error, got %v", err)
	}
}

func TestClientAllowsExplicitlyDisabledBlockedRanges(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	resp, err := NewClient(Options{}).Get(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}
}

func TestClientAllowsBlockedIPWhenAllowListed(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	serverURL, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := NewClient(Options{
		BlockLoopback: true,
		AllowList:     []string{serverURL.Host},
	}).Get(ts.URL)
	if err != nil {
		t.Fatalf("expected allow-listed loopback IP to be allowed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}
}

func TestClientAllowsBlockedHostnameWhenAllowListed(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	serverURL, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	localURL := strings.Replace(ts.URL, "127.0.0.1", "localhost", 1)

	resp, err := NewClient(Options{
		BlockLoopback: true,
		AllowList:     []string{"localhost:" + serverURL.Port()},
	}).Get(localURL)
	if err != nil {
		t.Fatalf("expected allow-listed localhost to be allowed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}
}

func TestClientBlocksAllowListedHostnameWithMismatchedPort(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("request should have been blocked before reaching server")
	}))
	defer ts.Close()

	localURL := strings.Replace(ts.URL, "127.0.0.1", "localhost", 1)
	_, err := NewClient(Options{
		BlockLoopback: true,
		AllowList:     []string{"localhost:1"},
	}).Get(localURL)
	if err == nil {
		t.Fatal("expected localhost to be blocked when allow-list port mismatches")
	}
	if !strings.Contains(err.Error(), "blocked loopback IP") {
		t.Fatalf("expected loopback error, got %v", err)
	}
}

func TestClientAddsConfiguredHeadersWithoutMutatingRequest(t *testing.T) {
	var receivedHeaders http.Header
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		receivedHeaders = req.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	serverURL, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}

	client := NewClient(Options{
		BlockLoopback: true,
		AllowList:     []string{serverURL.Host},
		Headers: http.Header{
			"X-Injected": {"configured"},
			"X-Override": {"configured"},
		},
	})
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Original", "preserved")
	request.Header.Set("X-Override", "request")

	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()

	if receivedHeaders.Get("X-Original") != "preserved" {
		t.Fatalf("original header = %q, want preserved", receivedHeaders.Get("X-Original"))
	}
	if receivedHeaders.Get("X-Injected") != "configured" {
		t.Fatalf("injected header = %q, want configured", receivedHeaders.Get("X-Injected"))
	}
	if receivedHeaders.Get("X-Override") != "configured" {
		t.Fatalf("overridden header = %q, want configured", receivedHeaders.Get("X-Override"))
	}
	if request.Header.Get("X-Injected") != "" {
		t.Fatal("configured header was added to the original request")
	}
	if request.Header.Get("X-Override") != "request" {
		t.Fatalf("original request header = %q, want request", request.Header.Get("X-Override"))
	}
}

func TestClientPreservesOAuthTokenOnlyForSameOriginRedirects(t *testing.T) {
	var crossOriginAuthorization []string
	crossOrigin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		crossOriginAuthorization = append(crossOriginAuthorization, req.Header.Get("Authorization"))
		if req.URL.Path == "/hop" {
			http.Redirect(w, req, "/final", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer crossOrigin.Close()

	var sameOriginAuthorization string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/same-origin":
			http.Redirect(w, req, "/same-origin-final", http.StatusFound)
		case "/same-origin-final":
			sameOriginAuthorization = req.Header.Get("Authorization")
			w.WriteHeader(http.StatusNoContent)
		case "/cross-origin":
			http.Redirect(w, req, crossOrigin.URL+"/hop", http.StatusFound)
		default:
			http.NotFound(w, req)
		}
	}))
	defer origin.Close()

	client := NewClient(Options{
		Headers:     http.Header{"Authorization": {"Bearer configured-token"}},
		TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "secret-token"}),
	})
	response, err := client.Get(origin.URL + "/same-origin")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if sameOriginAuthorization != "Bearer secret-token" {
		t.Fatalf("same-origin authorization = %q, want bearer token", sameOriginAuthorization)
	}

	response, err = client.Get(origin.URL + "/cross-origin")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if len(crossOriginAuthorization) != 2 {
		t.Fatalf("cross-origin requests = %d, want redirect and final request", len(crossOriginAuthorization))
	}
	for i, authorization := range crossOriginAuthorization {
		if authorization != "" {
			t.Fatalf("cross-origin request %d received authorization %q", i, authorization)
		}
	}
}

func TestAllowListMatchesExactAndSuffixHosts(t *testing.T) {
	dialer := safeDialer{
		allowList: parseAllowList([]string{
			"api.example.com",
			"*.internal.example.com",
			"db.example.com:8443",
		}),
	}

	tests := []struct {
		name string
		host string
		port string
		want bool
	}{
		{
			name: "exact host",
			host: "api.example.com",
			port: "443",
			want: true,
		},
		{
			name: "exact host is not suffix",
			host: "xapi.example.com",
			port: "443",
			want: false,
		},
		{
			name: "suffix host",
			host: "mcp.internal.example.com",
			port: "443",
			want: true,
		},
		{
			name: "suffix host nested",
			host: "a.b.internal.example.com",
			port: "443",
			want: true,
		},
		{
			name: "suffix does not match apex",
			host: "internal.example.com",
			port: "443",
			want: false,
		},
		{
			name: "port match",
			host: "db.example.com",
			port: "8443",
			want: true,
		},
		{
			name: "port mismatch",
			host: "db.example.com",
			port: "443",
			want: false,
		},
		{
			name: "case insensitive",
			host: "API.EXAMPLE.COM",
			port: "443",
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dialer.isAllowed(tt.host, tt.port); got != tt.want {
				t.Fatalf("isAllowed(%q, %q) = %v, want %v", tt.host, tt.port, got, tt.want)
			}
		})
	}
}

func TestClientUsesLoopbackProxyForAllowedDestinations(t *testing.T) {
	var proxied []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = append(proxied, r.URL.String())
		_, _ = io.WriteString(w, "via proxy")
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("no_proxy", "")

	client := NewClient(Options{BlockLoopback: true, BlockPrivateIP: true, BlockLinkLocal: true, Timeout: 5 * time.Second})
	// A public destination goes through the proxy, although the proxy is on a loopback
	// address, and so does a host only the proxy may be able to resolve.
	for _, u := range []string{"http://8.8.8.8/x", "http://only-the-proxy-knows.invalid/x"} {
		resp, err := client.Get(u)
		if err != nil {
			t.Fatalf("GET %s through the proxy: %v", u, err)
		}
		_ = resp.Body.Close()
	}
	if len(proxied) != 2 {
		t.Fatalf("expected both requests to reach the proxy, got %v", proxied)
	}
	// Blocked destinations are refused before they reach the proxy.
	for _, u := range []string{"http://169.254.169.254/latest/meta-data", "http://10.0.0.1/", "http://[fd00:ec2::254]/"} {
		if _, err := client.Get(u); err == nil || !strings.Contains(err.Error(), "blocked") {
			t.Errorf("GET %s: expected it to be blocked, got %v", u, err)
		}
	}
	if len(proxied) != 2 {
		t.Fatalf("a blocked request reached the proxy: %v", proxied)
	}
}

// stubLookup makes the client's dialer resolve service.example.test to a public address, so the
// test can watch what the client tells the proxy to connect to.
func stubLookup(t *testing.T, client *http.Client) {
	t.Helper()
	transport := client.Transport.(checkingTransport)
	transport.dialer.lookupIPAddr = func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host != "service.example.test" {
			t.Errorf("lookup of %q, want only service.example.test", host)
		}
		return []net.IPAddr{{IP: net.IPv4(93, 184, 216, 34)}}, nil
	}
}

func TestClientSendsHTTPRequestThroughProxyByName(t *testing.T) {
	type seenRequest struct {
		url  string
		host string
	}
	var seen []seenRequest
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, seenRequest{
			url:  r.URL.String(),
			host: r.Host,
		})
		_, _ = io.WriteString(w, "via proxy")
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("no_proxy", "")

	client := NewClient(Options{BlockLoopback: true, BlockPrivateIP: true, BlockLinkLocal: true, Timeout: 5 * time.Second})
	stubLookup(t, client)

	resp, err := client.Get("http://service.example.test:8080/x")
	if err != nil {
		t.Fatalf("GET through the proxy: %v", err)
	}
	_ = resp.Body.Close()

	// A plain HTTP request cannot be pinned to the checked address without also sending that
	// address as its Host header (see pinProxyRequest), so the proxy still gets the host name,
	// after the pre-flight check has verified it resolves to an allowed address.
	want := seenRequest{
		url:  "http://service.example.test:8080/x",
		host: "service.example.test:8080",
	}
	if len(seen) != 1 || seen[0] != want {
		t.Fatalf("proxy saw %v, want [%v]", seen, want)
	}
}

func TestClientPinsCheckedAddressThroughProxyHTTPS(t *testing.T) {
	type seenConnect struct {
		authority  string
		serverName string
	}
	seen := make(chan seenConnect, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Errorf("proxy got method %s, want CONNECT", r.Method)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Error("proxy handler cannot hijack the connection")
			return
		}
		conn, _, err := hijacker.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		// The server has no certificate, so the handshake fails on the client once it has
		// sent the name it verifies: that name is what this test records.
		tlsConn := tls.Server(conn, &tls.Config{
			GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
				seen <- seenConnect{
					authority:  r.Host,
					serverName: hello.ServerName,
				}
				return nil, nil
			},
		})
		_ = tlsConn.Handshake()
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("no_proxy", "")

	client := NewClient(Options{BlockLoopback: true, BlockPrivateIP: true, BlockLinkLocal: true, Timeout: 5 * time.Second})
	stubLookup(t, client)

	if _, err := client.Get("https://service.example.test:8443/x"); err == nil {
		t.Fatal("expected the TLS handshake through the proxy to fail")
	}
	got := <-seen
	want := seenConnect{
		authority:  "93.184.216.34:8443",
		serverName: "service.example.test",
	}
	if got != want {
		t.Fatalf("proxy saw %+v, want %+v", got, want)
	}
}
