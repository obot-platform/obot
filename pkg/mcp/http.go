package mcp

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/obot-platform/obot/pkg/mcp/attribution"
	"github.com/obot-platform/obot/pkg/safehttp"
	"github.com/obot-platform/obot/pkg/tunnel"
	"golang.org/x/oauth2"
)

type HTTPClientOptions struct {
	TokenSource   oauth2.TokenSource
	Timeout       time.Duration
	DirectConnect bool
}

// hostHeaderTransport sends hostHeader as the Host of requests to the hosted server at serverHost, and leaves requests
// to anywhere else, such as Obot's own gateway or a redirect, alone. base still dials and checks the URL's address.
// Readiness never picks a hostHeader for a server reached through a proxy, which would take its target from Host.
type hostHeaderTransport struct {
	base       http.RoundTripper
	serverHost string
	hostHeader string
}

// egressTransports are the connection pools of HTTPClientForServer, one per address policy, shared by every
// request so that connections are reused.
type egressTransports struct {
	// internal enforces the backend's policy, for addresses Obot produced.
	internal *safehttp.SharedTransport
	// internalRetry is internal, retrying connection failures while a hosted server's endpoint comes up.
	internalRetry *safehttp.SharedTransport
	// remote enforces the remote MCP URL policy, with no backend exceptions.
	remote *safehttp.SharedTransport
}

func (sm *SessionManager) egress() *egressTransports {
	sm.egressOnce.Do(func() {
		backendPolicy, allowedHosts := sm.RemoteConfigForBackend()
		internal := backendPolicy.SafeHTTPOptions()
		internal.AllowList = allowedHosts
		internalRetry := internal
		// Endpoint routing can lag deployment readiness. Retry only connection establishment.
		internalRetry.DialRetryTimeout = 10 * time.Second

		sm.egressTransports = &egressTransports{
			internal:      safehttp.NewSharedTransport(internal),
			internalRetry: safehttp.NewSharedTransport(internalRetry),
			remote:        safehttp.NewSharedTransport(sm.RemoteMCPURLValidationConfig().SafeHTTPOptions()),
		}
	})
	return sm.egressTransports
}

func (t *egressTransports) closeIdleConnections() {
	t.internal.CloseIdleConnections()
	t.internalRetry.CloseIdleConnections()
	t.remote.CloseIdleConnections()
}

// HTTPClientForServer returns an HTTP client that follows the server's
// configured network path, including its tunnel when present.
func (sm *SessionManager) HTTPClientForServer(server ServerConfig, opts HTTPClientOptions) (*http.Client, error) {
	headers := attribution.Configured(server.Headers, server.PassthroughHeaderNames, server.PassthroughHeaderValues)
	if (opts.DirectConnect || server.UserID == "system") && server.TunnelName != "" {
		if sm.tunnelManager == nil {
			return nil, fmt.Errorf("tunnel manager is not configured")
		}

		client, err := sm.tunnelManager.HTTPClient(server.TunnelName, tunnel.HTTPClientOptions{
			Headers:     headers,
			Timeout:     opts.Timeout,
			TokenSource: opts.TokenSource,
		})
		return client, err
	}

	transports := sm.egress()
	transport := transports.remote
	if server.Internal {
		transport = transports.internal
		if k, ok := sm.backend.(*kubernetesBackend); ok && server.MCPServerName != "" {
			serviceURL := fmt.Sprintf("http://%s.%s.svc.%s", server.MCPServerName, k.mcpNamespace, k.mcpClusterDomain)
			if server.URL == serviceURL || strings.HasPrefix(server.URL, serviceURL+"/") {
				transport = transports.internalRetry
			}
		}
	}
	roundTripper := transport.RoundTripper(headers, opts.TokenSource)
	if server.HostHeader != "" {
		if serverURL, err := url.Parse(server.URL); err == nil {
			roundTripper = hostHeaderTransport{base: roundTripper, serverHost: serverURL.Host, hostHeader: server.HostHeader}
		}
	}
	return &http.Client{
		Timeout:   opts.Timeout,
		Transport: roundTripper,
	}, nil
}

func (t hostHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Compare as given: the Kubernetes Service URL has no port, and the proxied request's URL comes from the same string.
	if req.URL.Host == t.serverHost {
		req = req.Clone(req.Context())
		req.Host = t.hostHeader
	}
	return t.base.RoundTrip(req)
}

// OAuthClientForServer returns the client for the server's OAuth requests: metadata
// discovery, dynamic client registration, and token exchange and refresh. Those URLs come
// from the server's own metadata, so the client follows the server's tunnel when present
// and otherwise applies the admin's egress policy. Unlike HTTPClientForServer it carries no
// configured headers, grants no backend-specific exceptions, and has a timeout.
func (sm *SessionManager) OAuthClientForServer(server ServerConfig) (*http.Client, error) {
	const timeout = 30 * time.Second
	if server.TunnelName != "" {
		if sm.tunnelManager == nil {
			return nil, fmt.Errorf("tunnel manager is not configured")
		}
		return sm.tunnelManager.HTTPClient(server.TunnelName, tunnel.HTTPClientOptions{Timeout: timeout})
	}

	policy := sm.RemoteMCPURLValidationConfig()
	return safehttp.NewClient(safehttp.Options{
		BlockLoopback:  !policy.AllowLocalhostMCP,
		BlockPrivateIP: !policy.AllowPrivateIPMCP,
		BlockLinkLocal: !policy.AllowLinkLocalMCP,
		Timeout:        timeout,
	}), nil
}
