package safehttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/http/httpproxy"
	"golang.org/x/oauth2"
)

const (
	// ExtraCACertsEnv names a PEM bundle of additional trusted CA certificates.
	// The certificates are added to the system trust store for Obot's outbound HTTP
	// clients, so the default system certificates remain trusted.
	ExtraCACertsEnv = "OBOT_SERVER_MCP_EXTRA_CA_CERTS"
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
		// ExtraCACertFiles are PEM files whose certificates are added to the system
		// trust store. When empty, ExtraCACertsEnv is read.
		ExtraCACertFiles []string
		// DialRetryTimeout bounds retries of transient TCP failures before any HTTP bytes are sent.
		DialRetryTimeout time.Duration
	}

	checkingTransport struct {
		base        http.RoundTripper
		dialer      *safeDialer
		headers     http.Header
		tokenSource oauth2.TokenSource
		// proxyFor returns the proxy a request goes through, if any.
		proxyFor func(*url.URL) (*url.URL, error)
		tlsErr   error
	}

	// BlockedAddressError is returned when a host resolves to an address the options block.
	BlockedAddressError struct {
		Host   string
		Reason string
		IP     net.IP
	}

	safeDialer struct {
		dialer           *net.Dialer
		resolver         *net.Resolver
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
	transport := http.DefaultTransport.(*http.Transport).Clone()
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

	roots, tlsErr := extraCACerts(options.ExtraCACertFiles)
	if tlsErr == nil && roots != nil {
		tlsConfig := transport.TLSClientConfig
		if tlsConfig == nil {
			tlsConfig = &tls.Config{}
		} else {
			tlsConfig = tlsConfig.Clone()
		}
		tlsConfig.RootCAs = roots
		transport.TLSClientConfig = tlsConfig
	}

	return checkingTransport{
		base:        transport,
		dialer:      dialer,
		proxyFor:    proxyFor,
		headers:     options.Headers.Clone(),
		tokenSource: options.TokenSource,
		tlsErr:      tlsErr,
	}
}

func extraCACerts(files []string) (*x509.CertPool, error) {
	files = extraCACertFiles(files)
	if len(files) == 0 {
		return nil, nil
	}

	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("failed to load system CA certificates: %w", err)
	}

	for _, file := range files {
		pem, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("failed to read extra CA certificates from %q: %w", file, err)
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("extra CA certificates file %q contains no certificates", file)
		}
	}

	return roots, nil
}

func extraCACertFiles(files []string) []string {
	if len(files) == 0 {
		if value := os.Getenv(ExtraCACertsEnv); value != "" {
			files = filepath.SplitList(value)
		}
	}
	return files
}

// ExtraCACertsPEM returns the PEM certificates configured for extra trust, so
// managed workloads can trust the same certificate authorities as Obot.
func ExtraCACertsPEM() ([]byte, error) {
	files := extraCACertFiles(nil)
	var bundle []byte
	for _, file := range files {
		pem, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("failed to read extra CA certificates from %q: %w", file, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("extra CA certificates file %q contains no certificates", file)
		}
		bundle = append(bundle, pem...)
		if len(bundle) > 0 && bundle[len(bundle)-1] != '\n' {
			bundle = append(bundle, '\n')
		}
	}
	return bundle, nil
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
		resolver:         net.DefaultResolver,
		blockLoopback:    options.BlockLoopback,
		blockPrivateIP:   options.BlockPrivateIP,
		blockLinkLocal:   options.BlockLinkLocal,
		allowList:        parseAllowList(options.AllowList),
		dialRetryTimeout: options.DialRetryTimeout,
	}
}

func (t checkingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.tlsErr != nil {
		return nil, t.tlsErr
	}
	if host := req.URL.Hostname(); host != "" {
		if _, err := t.dialer.checkHost(req.Context(), host, portForURL(req.URL)); err != nil {
			// Behind a proxy, the local resolver may not know hosts the proxy can reach. A
			// host that resolves locally is still checked.
			var blocked *BlockedAddressError
			if errors.As(err, &blocked) || net.ParseIP(host) != nil || !t.viaProxy(req.URL) {
				return nil, err
			}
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

	return t.base.RoundTrip(req)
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
	return initial.URL != nil &&
		strings.EqualFold(initial.URL.Scheme, target.Scheme) &&
		strings.EqualFold(initial.URL.Hostname(), target.Hostname()) &&
		portForURL(initial.URL) == portForURL(target)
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

	addrs, err := d.resolver.LookupIPAddr(ctx, host)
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
