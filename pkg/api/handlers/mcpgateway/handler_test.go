package mcpgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/mmmcp"
	mmmcpconfig "github.com/obot-platform/mmmcp/config"
	"github.com/obot-platform/mmmcp/toolsearch"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	obotmcp "github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/safehttp"
	"github.com/obot-platform/obot/pkg/tunnel"
	"golang.org/x/oauth2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apiserver/pkg/authentication/user"
)

func TestVMCPToolSearchThroughEmbeddedMMMCP(t *testing.T) {
	var called atomic.Bool
	server := gomcp.NewServer(&gomcp.Implementation{Name: "component", Version: "test"}, nil)
	server.AddTool(&gomcp.Tool{Name: "echo", Description: "Echo a message", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, _ *gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		called.Store(true)
		return &gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: "called"}}}, nil
	})
	upstream := httptest.NewServer(gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return server }, nil))
	defer upstream.Close()

	handler, err := NewHandler(t.Context(), nil, nil, nil, nil, "", "", "", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	defer handler.Close()

	cfg := obotmcp.MMMCPConfig(obotmcp.ServerConfig{
		Runtime:    types.RuntimeVMCP,
		ToolSearch: true,
		Components: []obotmcp.ComponentServer{{
			DisplayName: "component",
			URL:         upstream.URL,
		}},
	}, nil)
	frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.composite.HTTPHandler().ServeHTTP(w, r.WithContext(mmmcp.ContextWithConfig(r.Context(), cfg)))
	}))
	defer frontend.Close()

	client := gomcp.NewClient(&gomcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &gomcp.StreamableClientTransport{Endpoint: frontend.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}

	defer session.Close()

	listed, err := session.ListTools(t.Context(), nil)
	if err != nil || len(listed.Tools) != 2 {
		t.Fatalf("listed tools = %#v, error = %v", listed, err)
	}

	listedNames := map[string]bool{}
	for _, tool := range listed.Tools {
		listedNames[tool.Name] = true
	}

	if !listedNames["search_tools"] || !listedNames["call_tool"] {
		t.Fatalf("unexpected search-mode tools: %v", listedNames)
	}

	if _, err := session.CallTool(t.Context(), &gomcp.CallToolParams{Name: "echo"}); err == nil {
		t.Fatal("direct component call succeeded in search mode")
	}

	if called.Load() {
		t.Fatal("direct call reached the component")
	}

	result, err := session.CallTool(t.Context(), &gomcp.CallToolParams{
		Name:      toolsearch.SearchToolName,
		Arguments: map[string]any{"query": "echo"},
	})
	if err != nil || result.IsError {
		t.Fatalf("search result = %#v, error = %v", result, err)
	}

	var found toolsearch.Results
	if err := json.Unmarshal([]byte(result.Content[0].(*gomcp.TextContent).Text), &found); err != nil {
		t.Fatal(err)
	}

	if len(found.Tools) != 1 || found.Tools[0].Tool.InputSchema == nil {
		t.Fatalf("search results = %#v", found)
	}

	result, err = session.CallTool(t.Context(), &gomcp.CallToolParams{
		Name: toolsearch.CallToolName,
		Arguments: map[string]any{
			"name":     found.Tools[0].Reference.Name,
			"revision": found.Tools[0].Revision,
		},
	})
	if err != nil || result.IsError || !called.Load() {
		t.Fatalf("generic invocation = %#v, error = %v, component called = %t", result, err, called.Load())
	}
}

func TestCompositeUpstreamClientIdentity(t *testing.T) {
	identities := make(chan gomcp.Implementation, 2)
	server := gomcp.NewServer(&gomcp.Implementation{Name: "component", Version: "test"}, nil)
	server.AddTool(&gomcp.Tool{Name: "echo", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, req *gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if info := req.ClientInfo(); info != nil {
			identities <- *info
		}
		return &gomcp.CallToolResult{}, nil
	})
	upstream := httptest.NewServer(gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return server }, nil))
	defer upstream.Close()
	handler, err := NewHandler(t.Context(), nil, nil, nil, nil, "", "", "", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()
	cfg := &mmmcpconfig.Config{Servers: []mmmcpconfig.Server{{Name: "component", URL: upstream.URL}}}
	frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.composite.HTTPHandler().ServeHTTP(w, r.WithContext(mmmcp.ContextWithConfig(r.Context(), cfg)))
	}))
	defer frontend.Close()
	for _, want := range []gomcp.Implementation{
		{
			Name:    "first-client",
			Version: "1.2.3",
		},
		{
			Name:    "second-client",
			Version: "4.5.6",
		},
	} {
		client := gomcp.NewClient(&want, nil)
		session, err := client.Connect(t.Context(), &gomcp.StreamableClientTransport{Endpoint: frontend.URL, DisableStandaloneSSE: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		if _, err := session.CallTool(t.Context(), &gomcp.CallToolParams{Name: "echo"}); err != nil {
			t.Fatal(err)
		}
		select {
		case identity := <-identities:
			if identity.Name != want.Name || identity.Version != want.Version {
				t.Fatalf("upstream identity = %#v, want %#v", identity, want)
			}
		default:
			t.Fatal("no component client identity observed")
		}
	}
}

func TestProxyAuthorizationResponseSanitization(t *testing.T) {
	for _, tc := range []struct {
		path   string
		id     string
		status int
	}{
		{
			path:   "/mcp-connect/ms1remote",
			id:     "ms1remote",
			status: http.StatusUnauthorized,
		},
		{
			path:   "/mcp-connect/vmcp1shared",
			id:     "vmcp1shared",
			status: http.StatusUnauthorized,
		},
		{
			path:   "/mcp-connect-composite/vmcpi1legacy",
			id:     "vmcpi1legacy",
			status: http.StatusUnauthorized,
		},
		{
			path:   "/mcp-connect/ms1remote",
			id:     "ms1remote",
			status: http.StatusForbidden,
		},
	} {
		t.Run(tc.path+http.StatusText(tc.status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://upstream.example/metadata"`)
				w.Header().Set("Set-Cookie", "upstream-secret=value")
				http.Error(w, "upstream authentication details", tc.status)
			}))
			defer upstream.Close()
			u, err := url.Parse(upstream.URL)
			if err != nil {
				t.Fatal(err)
			}

			r := httptest.NewRequest(http.MethodPost, tc.path, nil)
			r.SetPathValue("mcp_id", tc.id)
			w := httptest.NewRecorder()
			ctx := api.Context{
				Request:        r,
				ResponseWriter: w,
				APIBaseURL:     "https://obot.example/api",
			}
			proxy := httputil.NewSingleHostReverseProxy(u)
			proxy.ModifyResponse = func(resp *http.Response) error {
				if resp.StatusCode == http.StatusUnauthorized {
					replaceMCPAuthResponse(resp, mcpAuthRequiredResponse(ctx, false))
				}

				return nil
			}
			proxy.ServeHTTP(w, r)
			resp := w.Result()
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}

			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.status)
			}

			if tc.status == http.StatusUnauthorized {
				want := `Bearer realm="Obot MCP Gateway", resource_metadata="https://obot.example/.well-known/oauth-protected-resource` + tc.path + `"`
				if resp.Header.Get("WWW-Authenticate") != want {
					t.Fatalf("challenge = %q, want %q", resp.Header.Get("WWW-Authenticate"), want)
				}

				if string(body) != "MCP server requires authentication\n" || resp.Header.Get("Set-Cookie") != "" {
					t.Fatalf("upstream response leaked: headers=%v body=%q", resp.Header, body)
				}
			} else if string(body) != "upstream authentication details\n" {
				t.Fatalf("non-401 response changed: %q", body)
			}
		})
	}
}

func TestProxyStripsInboundGatewayCredentials(t *testing.T) {
	tests := []struct {
		name                      string
		configuredUpstreamHeaders http.Header
		tokenSource               oauth2.TokenSource
		wantAuthorization         string
		wantAPIKey                string
	}{
		{
			name: "non-authorization upstream credential",
			configuredUpstreamHeaders: http.Header{
				"X-Filesapi-Key": {"files-api-key"},
			},
		},
		{
			name: "configured upstream authorization",
			configuredUpstreamHeaders: http.Header{
				"Authorization":  {"Bearer configured-upstream-token"},
				"X-API-Key":      {"configured-upstream-api-key"},
				"X-Filesapi-Key": {"files-api-key"},
			},
			wantAuthorization: "Bearer configured-upstream-token",
			wantAPIKey:        "configured-upstream-api-key",
		},
		{
			name: "upstream OAuth authorization",
			configuredUpstreamHeaders: http.Header{
				"X-Filesapi-Key": {"files-api-key"},
			},
			tokenSource:       oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "oauth-upstream-token"}),
			wantAuthorization: "Bearer oauth-upstream-token",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			receivedHeaders := make(chan http.Header, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				receivedHeaders <- req.Header.Clone()
				w.WriteHeader(http.StatusNoContent)
			}))
			defer upstream.Close()

			upstreamURL, err := url.Parse(upstream.URL)
			if err != nil {
				t.Fatal(err)
			}

			proxy := httptest.NewServer(&httputil.ReverseProxy{
				Transport: safehttp.NewSafeTransport(safehttp.Options{
					Headers:     tt.configuredUpstreamHeaders,
					TokenSource: tt.tokenSource,
				}),
				Rewrite: func(req *httputil.ProxyRequest) {
					rewriteProxyRequest(req, upstreamURL)
				},
			})
			defer proxy.Close()

			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, proxy.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer obot-gateway-jwt")
			request.Header.Set("Cookie", "obot_access_token=local-session-secret")
			request.Header.Set("Proxy-Authorization", "Bearer obot-proxy-token")
			request.Header.Set("X-API-Key", "obot-api-key")
			request.Header.Set("X-Obot-Api-Key", "ok1-obot-api-key")

			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != http.StatusNoContent {
				t.Fatalf("response status = %d, want %d", response.StatusCode, http.StatusNoContent)
			}

			got := <-receivedHeaders
			if got.Get("X-FilesAPI-Key") != "files-api-key" {
				t.Fatalf("X-FilesAPI-Key = %q, want files-api-key", got.Get("X-FilesAPI-Key"))
			}
			if got.Get("Authorization") != tt.wantAuthorization {
				t.Fatalf("Authorization = %q, want %q", got.Get("Authorization"), tt.wantAuthorization)
			}
			if got.Get("Cookie") != "" {
				t.Fatalf("Cookie = %q, want empty", got.Get("Cookie"))
			}
			if got.Get("Proxy-Authorization") != "" {
				t.Fatalf("Proxy-Authorization = %q, want empty", got.Get("Proxy-Authorization"))
			}
			if got.Get("X-API-Key") != tt.wantAPIKey {
				t.Fatalf("X-API-Key = %q, want %q", got.Get("X-API-Key"), tt.wantAPIKey)
			}
			if got.Get("X-Obot-Api-Key") != "" {
				t.Fatalf("X-Obot-Api-Key = %q, want empty", got.Get("X-Obot-Api-Key"))
			}
		})
	}
}

func TestSanitizedMCPHeadersRedactsObotAPIKey(t *testing.T) {
	got := sanitizedMCPHeaders(http.Header{"X-Obot-Api-Key": {"ok1-secret"}, "Accept": {"application/json"}})
	if got.Get("X-Obot-Api-Key") != "[REDACTED]" || got.Get("Accept") != "application/json" {
		t.Fatalf("headers = %v, want the Obot API key redacted", got)
	}
}

func TestProxyForwardedHeaders(t *testing.T) {
	tests := []struct {
		name        string
		inboundHost string
		wantHost    string
		wantProto   string
	}{
		{
			name:        "loopback",
			inboundHost: "localhost:8080",
		},
		{
			name:        "uppercase loopback",
			inboundHost: "LOCALHOST:8080",
		},
		{
			name:        "loopback IPv4",
			inboundHost: "127.0.0.2:8080",
		},
		{
			name:        "loopback IPv6",
			inboundHost: "[::1]:8080",
		},
		{
			name:        "loopback IPv4-mapped IPv6",
			inboundHost: "[::ffff:127.0.0.1]:8080",
		},
		{
			name:        "loopback without port",
			inboundHost: "localhost",
		},
		{
			name:        "loopback IPv4 without port",
			inboundHost: "127.0.0.2",
		},
		{
			name:        "loopback IPv6 without port",
			inboundHost: "[::1]",
		},
		{
			name:        "loopback IPv4-mapped IPv6 without port",
			inboundHost: "[::ffff:127.0.0.1]",
		},
		{
			name:        "loopback with trailing dot",
			inboundHost: "localhost.:8080",
		},
		{
			name:        "public host",
			inboundHost: "obot.example.com",
			wantHost:    "obot.example.com",
			wantProto:   "https",
		},
		{
			name:        "public host starting with localhost",
			inboundHost: "localhost.example.com",
			wantHost:    "localhost.example.com",
			wantProto:   "https",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			receivedHeaders := make(chan http.Header, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				receivedHeaders <- req.Header.Clone()
				w.WriteHeader(http.StatusNoContent)
			}))
			defer upstream.Close()

			upstreamURL, err := url.Parse(upstream.URL)
			if err != nil {
				t.Fatal(err)
			}

			proxy := httptest.NewServer(&httputil.ReverseProxy{
				Rewrite: func(req *httputil.ProxyRequest) {
					rewriteProxyRequest(req, upstreamURL)
				},
			})
			defer proxy.Close()

			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, proxy.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Host = tt.inboundHost

			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()

			got := <-receivedHeaders
			if got.Get("X-Forwarded-Host") != tt.wantHost {
				t.Fatalf("X-Forwarded-Host = %q, want %q", got.Get("X-Forwarded-Host"), tt.wantHost)
			}
			if got.Get("X-Forwarded-Proto") != tt.wantProto {
				t.Fatalf("X-Forwarded-Proto = %q, want %q", got.Get("X-Forwarded-Proto"), tt.wantProto)
			}
			if got.Get("X-Forwarded-For") == "" {
				t.Fatal("X-Forwarded-For is missing")
			}
		})
	}
}

func TestMCPJSONRPCErrorPropagatesThroughTransport(t *testing.T) {
	deploymentErr := errors.New("MCP server is not healthy: container repeatedly crashed (exit code 1, 4 restarts)")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if response := mcpJSONRPCErrorResponse(req, deploymentErr); response != nil {
			response.write(w, nil)
		} else {
			http.Error(w, deploymentErr.Error(), http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	client := gomcp.NewClient(&gomcp.Implementation{Name: "test", Version: "test"}, nil)
	_, err := client.Connect(t.Context(), &gomcp.StreamableClientTransport{
		Endpoint:             server.URL,
		HTTPClient:           server.Client(),
		DisableStandaloneSSE: true,
	}, nil)
	if err == nil {
		t.Fatal("Connect() error = nil, want deployment health error")
	}
	if !strings.Contains(err.Error(), deploymentErr.Error()) {
		t.Fatalf("Connect() error = %q, want it to contain %q", err, deploymentErr)
	}
}

func TestDeploymentErrorSaysWhyThePlanRefused(t *testing.T) {
	const reason = "There isn't room on the plan's hosted MCP server memory for this. Free some up, or ask an owner to change the plan."
	refused := fmt.Errorf("failed to create vMCP connection: %w", &apierrors.StatusError{ErrStatus: metav1.Status{Code: http.StatusPaymentRequired, Message: reason}})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if response := mcpJSONRPCErrorResponse(req, deploymentError(refused)); response != nil {
			response.write(w, nil)
		}
	}))
	defer server.Close()

	client := gomcp.NewClient(&gomcp.Implementation{Name: "test", Version: "test"}, nil)
	_, err := client.Connect(t.Context(), &gomcp.StreamableClientTransport{
		Endpoint:             server.URL,
		HTTPClient:           server.Client(),
		DisableStandaloneSSE: true,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), reason) || strings.Contains(err.Error(), "failed to") || strings.Contains(err.Error(), "402") {
		t.Fatalf("Connect() error = %v, want the plan's reason alone", err)
	}

	if got := deploymentError(errors.New("container crashed")).Error(); got != "failed to ensure server is deployed: container crashed" {
		t.Fatalf("deploymentError() = %q, want other failures explained as before", got)
	}
}

func TestCompositeLoopbackURLsUsesBackendTargetAndPublicAudience(t *testing.T) {
	const (
		serverURL       = "https://obot.example.com/"
		mcpServerName   = "mcp-composite"
		internalBaseURL = "http://obot.obot-system.svc.cluster.local"
	)

	var transformedURL string
	audienceURL, targetURL := compositeLoopbackURLs(serverURL, mcpServerName, func(rawURL string) string {
		transformedURL = rawURL
		return internalBaseURL + "/mcp-connect-composite/" + mcpServerName
	})

	wantAudienceURL := "https://obot.example.com/mcp-connect-composite/mcp-composite"
	if audienceURL != wantAudienceURL {
		t.Fatalf("audience URL = %q, want %q", audienceURL, wantAudienceURL)
	}
	if transformedURL != wantAudienceURL {
		t.Fatalf("URL passed to backend transform = %q, want %q", transformedURL, wantAudienceURL)
	}
	wantTargetURL := "http://obot.obot-system.svc.cluster.local/mcp-connect-composite/mcp-composite"
	if targetURL != wantTargetURL {
		t.Fatalf("target URL = %q, want %q", targetURL, wantTargetURL)
	}
}

func TestProxyCompositeRefusesUnmarkedRequests(t *testing.T) {
	// A scoped composite token reaches the route, but only the owner's loopback and tunnel mark internal traffic.
	composite := &user.DefaultInfo{
		UID:    "1",
		Groups: []string{types.GroupCompositeMCP},
		Extra:  map[string][]string{"authorized_mcp_ids": {"vmcpi1test"}},
	}
	// So is a handoff: a token captured in transit cannot be replayed at the owner without coming through its tunnel.
	handoff := &user.DefaultInfo{
		UID:    "1",
		Groups: []string{types.GroupVMCPHandoff},
		Extra:  map[string][]string{"mcp_id": {"vmcpi1test"}, "resource": {"https://public.example/mcp-connect/vmcp1test"}},
	}
	for _, tc := range []struct {
		caller user.Info
		marker string
	}{
		{caller: composite, marker: ""},
		{caller: composite, marker: "forged"},
		{caller: handoff, marker: ""},
		{caller: handoff, marker: "forged"},
	} {
		caller, marker := tc.caller, tc.marker
		request := httptest.NewRequest(http.MethodPost, "/mcp-connect-composite/vmcpi1test", nil)
		request.SetPathValue("mcp_id", "vmcpi1test")
		if marker != "" {
			request.Header.Set("X-Obot-MCP-Composite-Owner", marker)
		}
		recorder := httptest.NewRecorder()
		if err := (&Handler{}).ProxyComposite(api.Context{Request: request, ResponseWriter: recorder, User: caller}); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("marker %q: status = %d, want %d", marker, recorder.Code, http.StatusForbidden)
		}
	}
}

func TestRestoreHandoffRequiresATokenBoundToThisConnection(t *testing.T) {
	handoff := func(mcpID, resource string) (*http.Request, user.Info) {
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp-connect-composite/vmcpi1own?x=1", nil)
		request.SetPathValue("mcp_id", "vmcpi1own")
		request.Header.Set(tunnel.HandoffClientAddrHeader, "203.0.113.9:4321")
		return request, &user.DefaultInfo{
			UID:    "42",
			Groups: []string{types.GroupVMCPHandoff},
			Extra:  map[string][]string{"mcp_id": {mcpID}, "resource": {resource}},
		}
	}

	for _, refused := range []struct {
		name     string
		mcpID    string
		resource string
	}{
		{name: "another connection", mcpID: "vmcpi1other", resource: "https://public.example/mcp-connect/vmcp1records"},
		{name: "a path below the connect URL", mcpID: "vmcpi1own", resource: "https://public.example/mcp-connect/vmcp1records/extra"},
		{name: "another route", mcpID: "vmcpi1own", resource: "https://public.example/api/me"},
		{name: "no host", mcpID: "vmcpi1own", resource: "/mcp-connect/vmcp1records"},
	} {
		request, caller := handoff(refused.mcpID, refused.resource)
		if _, _, err := restoreHandoff(request, caller); err == nil {
			t.Errorf("%s: a handoff token for %s was accepted", refused.name, refused.resource)
		}
	}

	request, caller := handoff("vmcpi1own", "https://public.example/mcp-connect/vmcp1records")
	public, restored, err := restoreHandoff(request, caller)
	if err != nil {
		t.Fatal(err)
	}
	if public.Host != "public.example" || public.URL.Path != "/mcp-connect/vmcp1records" || public.URL.RawQuery != "x=1" ||
		public.PathValue("mcp_id") != "vmcp1records" || handoffInstance(public) != "vmcpi1own" ||
		public.RemoteAddr != "203.0.113.9:4321" || public.Header.Get(tunnel.HandoffClientAddrHeader) != "" {
		t.Fatalf("restored request = host %q, URL %q, mcp_id %q, instance %q", public.Host, public.URL, public.PathValue("mcp_id"), handoffInstance(public))
	}
	if !slices.Equal(restored.GetGroups(), []string{types.GroupMCP, types.GroupAuthenticated}) || restored.GetUID() != "42" {
		t.Fatalf("restored caller = %+v", restored)
	}
}

func TestGenericToolCallErrorLeavesUnsupportedRequestsToCaller(t *testing.T) {
	for _, tt := range []struct {
		name   string
		method string
		body   string
	}{
		{
			name:   "notification",
			method: http.MethodPost,
			body:   `{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		},
		{
			name:   "malformed request",
			method: http.MethodPost,
			body:   `{`,
		},
		{
			name:   "get",
			method: http.MethodGet,
			body:   `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		},
		{
			name:   "empty body",
			method: http.MethodPost,
		},
		{
			name:   "oversized body",
			method: http.MethodPost,
			body:   strings.Repeat(" ", maxJSONRPCErrorRequestBody+1),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, "/mcp-connect/vmcp", strings.NewReader(tt.body))
			if handleGenericToolCallError(api.Context{Request: req, ResponseWriter: w}, nil, errors.New("discovery failed")) {
				t.Fatal("unsupported request was handled")
			}
			if w.Body.Len() != 0 || len(w.Header()) != 0 || w.Flushed {
				t.Fatalf("fallback wrote a response: headers=%v body=%q", w.Header(), w.Body.String())
			}
		})
	}
}

func TestMCPTextResponsePreservesHTTPErrorBehavior(t *testing.T) {
	const message = "rejected request"
	previousHeaders := http.Header{
		"Content-Type":     {"application/json"},
		"Content-Length":   {"999"},
		"Content-Encoding": {"gzip"},
		"X-Request-Id":     {"request-1"},
	}
	want := httptest.NewRecorder()
	got := httptest.NewRecorder()
	for key, values := range previousHeaders {
		want.Header()[key] = append([]string(nil), values...)
		got.Header()[key] = append([]string(nil), values...)
	}
	http.Error(want, message, http.StatusBadRequest)
	mcpTextResponse(http.StatusBadRequest, message).write(got, nil)
	if got.Code != want.Code || got.Body.String() != want.Body.String() || !reflect.DeepEqual(got.Header(), want.Header()) {
		t.Fatalf("response differs from http.Error: got=%d %v %q want=%d %v %q", got.Code, got.Header(), got.Body.String(), want.Code, want.Header(), want.Body.String())
	}
}

func TestDeploymentErrorSaysWhyTheVMCPIsUnavailable(t *testing.T) {
	const reason = "vMCP is unavailable because a catalog entry it uses is missing"
	unavailable := fmt.Errorf("resolve vMCP: %w", types.NewErrHTTP(http.StatusServiceUnavailable, reason))

	err := deploymentError(unavailable)
	if err.Error() != reason {
		t.Fatalf("deploymentError() = %q, want the reason alone", err)
	}
	// Requests that are not JSON-RPC calls are still answered with the error's HTTP status.
	if httpErr, ok := errors.AsType[*types.ErrHTTP](err); !ok || httpErr.Code != http.StatusServiceUnavailable {
		t.Fatalf("deploymentError() = %#v, want it to keep the 503", err)
	}
}
