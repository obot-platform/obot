package safehttp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/http/httpproxy"
	"golang.org/x/oauth2"
)

type (
	Options struct {
		BlockLoopback  bool
		BlockPrivateIP bool
		// BlockLinkLocal also blocks the cloud metadata addresses outside the link-local
		// ranges (see IsCloudMetadata).
		BlockLinkLocal bool
		AllowList      []string
		Timeout        time.Duration
		Headers        http.Header
		TokenSource    oauth2.TokenSource
		// DialRetryTimeout bounds retries of transient TCP failures before any HTTP bytes are sent.
		DialRetryTimeout time.Duration
	}

	checkingTransport struct {
		base        http.RoundTripper
		dialer      *safeDialer
		shared      *SharedTransport
		headers     http.Header
		tokenSource oauth2.TokenSource
		// proxyFor returns the proxy a request goes through, if any.
		proxyFor func(*url.URL) (*url.URL, error)
	}

	// BlockedAddressError is returned when a host resolves to an address the options block.
	BlockedAddressError struct {
		Host   string
		Reason string
		IP     net.IP
	}

	// SharedTransport is a connection pool and dialer for one address policy. Requests through its round
	// trippers share connections. Never share one across policies: a connection dialed under one policy would be
	// reused by requests under another.
	SharedTransport struct {
		base   *http.Transport
		dialer *safeDialer
		// proxyFor returns the proxy a request goes through, if any.
		proxyFor func(*url.URL) (*url.URL, error)
		// pinned holds the transports for requests pinned to a checked address (see
		// checkingTransport.pinProxyRequest), one per destination.
		pinnedMu sync.Mutex
		pinned   map[string]*http.Transport
	}

	safeDialer struct {
		dialer *net.Dialer
		// lookupIPAddr resolves hosts. It is net.DefaultResolver.LookupIPAddr outside tests.
		lookupIPAddr     func(ctx context.Context, host string) ([]net.IPAddr, error)
		dialRetryTimeout time.Duration

		blockLoopback  bool
		blockPrivateIP bool
		blockLinkLocal bool
		allowList      []allowListEntry
		// proxies are the addresses of the environment's proxies, which aren't checked.
		proxies map[string]bool
	}

	allowListEntry struct {
		host   string
		port   string
		suffix bool
	}
)

// NewClient returns an HTTP client that can block selected local address ranges.
func NewClient(options Options) *http.Client {
	return &http.Client{
		Timeout:   options.Timeout,
		Transport: NewSafeTransport(options),
	}
}

func NewSafeTransport(options Options) http.RoundTripper {
	return NewSharedTransport(options).RoundTripper(options.Headers, options.TokenSource)
}

// NewSharedTransport returns a connection pool that enforces the address policy in options: its Block*,
// AllowList and DialRetryTimeout fields. The environment's proxy configuration is read once, here.
func NewSharedTransport(options Options) *SharedTransport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Go keeps 2 idle connections per host by default. A pool shared by concurrent requests to one MCP server over
	// HTTP/1.1 would close every connection beyond the second after its request, and dial and handshake again on the
	// next burst. Allow as many per host as the pool holds in all (MaxIdleConns, 100 in the clone).
	transport.MaxIdleConnsPerHost = transport.MaxIdleConns
	dialer := newSafeDialer(options)
	transport.DialContext = dialer.DialContext
	// Requests through the environment's proxy are checked by their destination (see
	// RoundTrip), and the dialer connects to the proxy itself without checking it: the
	// operator configured it, and it may well be on a loopback or private address.
	proxyConfig := httpproxy.FromEnvironment()
	proxyFor := proxyConfig.ProxyFunc()
	transport.Proxy = func(req *http.Request) (*url.URL, error) {
		return proxyFor(req.URL)
	}
	dialer.proxies = proxyAddresses(proxyConfig)

	return &SharedTransport{
		base:     transport,
		dialer:   dialer,
		proxyFor: proxyFor,
	}
}

// RoundTripper returns a round tripper that sends requests through the shared pool with headers and, for
// requests to the initial request's origin, a bearer token from tokenSource.
func (s *SharedTransport) RoundTripper(headers http.Header, tokenSource oauth2.TokenSource) http.RoundTripper {
	return checkingTransport{
		base:        s.base,
		dialer:      s.dialer,
		shared:      s,
		proxyFor:    s.proxyFor,
		headers:     headers.Clone(),
		tokenSource: tokenSource,
	}
}

// CloseIdleConnections closes the pool's idle connections.
func (s *SharedTransport) CloseIdleConnections() {
	s.base.CloseIdleConnections()
	s.pinnedMu.Lock()
	defer s.pinnedMu.Unlock()
	for _, transport := range s.pinned {
		transport.CloseIdleConnections()
	}
}

// pinnedTransport returns the transport for requests to scheme://host:port that go through proxy
// pinned to a checked address (see checkingTransport.pinProxyRequest): a clone of the shared
// transport that always uses proxy, since the rewritten request URL names the checked IP rather
// than the destination the proxy was chosen for, and that verifies certificates for host, since
// the URL no longer carries it. Connections pool per destination, as the shared transport's pool
// per address.
func (s *SharedTransport) pinnedTransport(scheme, host, port string, proxy *url.URL) *http.Transport {
	key := scheme + "://" + net.JoinHostPort(host, port)

	s.pinnedMu.Lock()
	defer s.pinnedMu.Unlock()
	if transport, ok := s.pinned[key]; ok {
		return transport
	}

	transport := s.base.Clone()
	transport.Proxy = http.ProxyURL(proxy)
	tlsConfig := transport.TLSClientConfig.Clone()
	if tlsConfig == nil {
		tlsConfig = &tls.Config{}
	}
	tlsConfig.ServerName = host
	transport.TLSClientConfig = tlsConfig

	if s.pinned == nil {
		s.pinned = make(map[string]*http.Transport)
	}
	s.pinned[key] = transport
	return transport
}

// ValidateURL applies the same address policy used when making HTTP requests.
// Callers must still use a policy-enforcing transport when they connect, since
// DNS can change between validation and the request.
func ValidateURL(ctx context.Context, rawURL string, options Options) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("invalid URL")
	}
	if !options.BlockLoopback && !options.BlockPrivateIP && !options.BlockLinkLocal {
		return nil
	}
	_, err = newSafeDialer(options).checkHost(ctx, u.Hostname(), portForURL(u))
	return err
}

func (e *BlockedAddressError) Error() string {
	return fmt.Sprintf("address %s resolves to blocked %s IP %s", e.Host, e.Reason, e.IP)
}

func newSafeDialer(options Options) *safeDialer {
	return &safeDialer{
		dialer:           &net.Dialer{},
		lookupIPAddr:     net.DefaultResolver.LookupIPAddr,
		blockLoopback:    options.BlockLoopback,
		blockPrivateIP:   options.BlockPrivateIP,
		blockLinkLocal:   options.BlockLinkLocal,
		allowList:        parseAllowList(options.AllowList),
		dialRetryTimeout: options.DialRetryTimeout,
	}
}

func (t checkingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if host := req.URL.Hostname(); host != "" && !t.dialerChecks(req.URL) {
		ips, err := t.dialer.checkHost(req.Context(), host, portForURL(req.URL))
		if err != nil {
			// Behind a proxy, the local resolver may not know hosts the proxy can reach. A
			// host that resolves locally is still checked.
			var blocked *BlockedAddressError
			if errors.As(err, &blocked) || net.ParseIP(host) != nil || !t.viaProxy(req.URL) {
				return nil, err
			}
		} else if pinned, pinnedBase, ok := t.pinProxyRequest(req, host, ips); ok {
			// The request goes through a proxy: pin it to a checked address, so the proxy
			// cannot resolve the host to an address the policy blocks.
			req, base = pinned, pinnedBase
		}
	}

	if len(t.headers) > 0 || t.tokenSource != nil {
		preserveAuthorization := sameOriginAsInitialRequest(req, req.URL)
		req = req.Clone(req.Context())
		if req.Header == nil {
			req.Header = make(http.Header, len(t.headers)+1)
		}
		maps.Copy(req.Header, t.headers)
		if !preserveAuthorization {
			req.Header.Del("Authorization")
		}

		if t.tokenSource != nil && preserveAuthorization {
			token, err := t.tokenSource.Token()
			if err != nil {
				return nil, fmt.Errorf("failed to get token from source: %w", err)
			}
			req.Header.Set("Authorization", "Bearer "+token.AccessToken)
		}
	}

	return base.RoundTrip(req)
}

// pinProxyRequest rewrites an HTTPS request that goes through a proxy so the proxy is told to
// connect to one of the addresses checkHost has just verified for its host, instead of resolving
// the host itself: a proxy that resolves the host can land on an address the policy blocks,
// through DNS rebinding between the two lookups or split-horizon DNS at the proxy. The original
// host stays in the request's Host header and in the name the returned transport verifies the
// certificate against. ok is false when the request needs no pinning: it does not go through a
// proxy, its host is already an IP address (which a proxy cannot re-resolve), the round tripper
// has no shared transport behind it, or the proxy is an HTTPS proxy, whose own TLS handshake
// would take the destination's name from the same TLS configuration the pinning sets.
//
// Plain HTTP requests are not pinned: net/http builds a proxied request's absolute URI from its
// Host header, so the proxy would still resolve the host, unless the request also sent the
// checked IP as its Host header, which origins that route or check by Host would reject. They
// keep the pre-flight check above, and no more.
func (t checkingTransport) pinProxyRequest(req *http.Request, host string, ips []net.IP) (*http.Request, http.RoundTripper, bool) {
	if req.URL.Scheme != "https" {
		return nil, nil, false
	}
	if t.shared == nil || t.proxyFor == nil || net.ParseIP(host) != nil || len(ips) == 0 {
		return nil, nil, false
	}
	proxy, err := t.proxyFor(req.URL)
	if err != nil || proxy == nil || proxy.Scheme == "https" {
		return nil, nil, false
	}
	pinned := req.Clone(req.Context())
	if pinned.Host == "" {
		pinned.Host = req.URL.Host
	}
	u := *req.URL
	u.Host = net.JoinHostPort(ips[0].String(), portForURL(req.URL))
	pinned.URL = &u
	return pinned, t.shared.pinnedTransport(req.URL.Scheme, host, portForURL(req.URL), proxy), true
}

// dialerChecks reports whether the dialer checks u's destination itself: the request goes straight to it, and
// it isn't a proxy address, which the dialer doesn't check. A new connection is checked when it is dialed, and a
// reused one goes to an address that was checked under the same policy, so the request needs no lookup of its own.
func (t checkingTransport) dialerChecks(u *url.URL) bool {
	return !t.viaProxy(u) && !t.dialer.proxies[strings.ToLower(net.JoinHostPort(u.Hostname(), portForURL(u)))]
}

func (t checkingTransport) viaProxy(u *url.URL) bool {
	if t.proxyFor == nil {
		return false
	}
	proxy, err := t.proxyFor(u)
	return err == nil && proxy != nil
}

func sameOriginAsInitialRequest(req *http.Request, target *url.URL) bool {
	if req == nil || target == nil {
		return false
	}
	initial := req
	for initial.Response != nil && initial.Response.Request != nil {
		initial = initial.Response.Request
	}
	if initial.URL == nil {
		return false
	}
	initialHost, initialPort := initial.URL.Hostname(), portForURL(initial.URL)
	if initial.Host != "" {
		// A request pinned to a checked address (see pinProxyRequest) names the checked IP in
		// its URL and keeps the destination it is really for in Host.
		initialHost = initial.Host
		if host, port, err := net.SplitHostPort(initial.Host); err == nil {
			initialHost, initialPort = host, port
		}
	}
	return strings.EqualFold(initial.URL.Scheme, target.Scheme) &&
		strings.EqualFold(initialHost, target.Hostname()) &&
		initialPort == portForURL(target)
}

func (d *safeDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if d.dialRetryTimeout <= 0 {
		return d.dialOnce(ctx, network, address)
	}
	ctx, cancel := context.WithTimeout(ctx, d.dialRetryTimeout)
	defer cancel()
	for {
		attemptCtx, cancelAttempt := context.WithTimeout(ctx, time.Second)
		conn, err := d.dialOnce(attemptCtx, network, address)
		cancelAttempt()
		if err == nil {
			return conn, nil
		}
		var netErr net.Error
		if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, syscall.EHOSTUNREACH) && !errors.Is(err, syscall.ENETUNREACH) && (!errors.As(err, &netErr) || !netErr.Timeout()) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: last dial error: %w", ctx.Err(), err)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (d *safeDialer) dialOnce(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if d.proxies[strings.ToLower(address)] {
		return d.dialer.DialContext(ctx, network, address)
	}

	ips, err := d.checkHost(ctx, host, port)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for _, ip := range ips {
		conn, err := d.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("address %s resolved to no IP addresses", host)
}

func (d *safeDialer) checkHost(ctx context.Context, host, port string) ([]net.IP, error) {
	ips, err := d.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if d.isAllowed(host, port) {
		return ips, nil
	}

	for _, ip := range ips {
		if reason := d.blockedReason(ip); reason != "" {
			return nil, &BlockedAddressError{Host: host, Reason: reason, IP: ip}
		}
	}
	return ips, nil
}

func (d *safeDialer) isAllowed(host, port string) bool {
	host = normalizeHost(host)
	for _, entry := range d.allowList {
		if entry.port != "" && entry.port != port {
			continue
		}
		if entry.suffix {
			if strings.HasSuffix(host, entry.host) && host != entry.host {
				return true
			}
			continue
		}
		if host == entry.host {
			return true
		}
	}
	return false
}

func (d *safeDialer) lookup(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}

	addrs, err := d.lookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("address %s resolved to no IP addresses", host)
	}

	ips := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		ips = append(ips, addr.IP)
	}
	return ips, nil
}

func (d *safeDialer) blockedReason(ip net.IP) string {
	// Dialing an unspecified address can reach a listener on the local host.
	if d.blockLoopback && ip.IsUnspecified() {
		return "unspecified"
	}
	if d.blockLoopback && IsLoopback(ip) {
		return "loopback"
	}
	if d.blockPrivateIP && IsPrivate(ip) {
		return "private"
	}
	if d.blockLinkLocal && IsLinkLocal(ip) {
		return "link-local"
	}
	if d.blockLinkLocal && IsCloudMetadata(ip) {
		return "cloud metadata"
	}
	return ""
}

// proxyAddresses returns the host:port addresses of the proxies cfg configures.
func proxyAddresses(cfg *httpproxy.Config) map[string]bool {
	result := map[string]bool{}
	for _, raw := range []string{cfg.HTTPProxy, cfg.HTTPSProxy} {
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			// A proxy given without a scheme is an HTTP proxy, as httpproxy reads it.
			if u, err = url.Parse("http://" + raw); err != nil {
				continue
			}
		}
		port := u.Port()
		if port == "" {
			port = map[string]string{"https": "443", "socks5": "1080", "socks5h": "1080"}[u.Scheme]
			if port == "" {
				port = "80"
			}
		}
		result[strings.ToLower(net.JoinHostPort(u.Hostname(), port))] = true
	}
	return result
}

func parseAllowList(entries []string) []allowListEntry {
	result := make([]allowListEntry, 0, len(entries))
	for _, entry := range entries {
		parsed, ok := parseAllowListEntry(entry)
		if ok {
			result = append(result, parsed)
		}
	}
	return result
}

func parseAllowListEntry(entry string) (allowListEntry, bool) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return allowListEntry{}, false
	}

	host, port := splitAllowListHostPort(entry)
	host = normalizeHost(host)
	if host == "" {
		return allowListEntry{}, false
	}

	host, suffix := strings.CutPrefix(host, "*")
	if suffix {
		if host == "" || !strings.HasPrefix(host, ".") || strings.Contains(host, "*") {
			return allowListEntry{}, false
		}
	} else if strings.Contains(host, "*") {
		return allowListEntry{}, false
	}

	return allowListEntry{
		host:   host,
		port:   port,
		suffix: suffix,
	}, true
}

func splitAllowListHostPort(entry string) (string, string) {
	if host, port, err := net.SplitHostPort(entry); err == nil {
		return host, port
	}
	if strings.Count(entry, ":") == 1 {
		host, port, ok := strings.Cut(entry, ":")
		if ok && host != "" && port != "" {
			return host, port
		}
	}
	return entry, ""
}

func normalizeHost(host string) string {
	host = strings.TrimSpace(strings.ToLower(host))
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	host = strings.TrimSuffix(host, ".")
	return host
}

func portForURL(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch u.Scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}
