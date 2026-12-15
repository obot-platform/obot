package mcp

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mmmcpconfig "github.com/obot-platform/mmmcp/config"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/version"
)

func TestConstructMCPServerMMMCPYAML(t *testing.T) {
	data, err := constructMCPServerMMMCPYAML(ServerConfig{
		MCPServerName:        "test-server",
		MCPServerDisplayName: "Test/Server",
		Command:              "npx",
		Args:                 []string{"example", "${LITERAL_ARG}"},
	}, map[string][]byte{
		"TOKEN": []byte("${LITERAL_TOKEN}"),
	})
	if err != nil {
		t.Fatalf("constructMCPServerMMMCPYAML() error = %v", err)
	}

	cfg, err := mmmcpconfig.Load(data, mmmcpconfig.LoadOptions{LookupEnv: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatalf("generated mmmcp config is invalid: %v\n%s", err, data)
	}
	if len(cfg.Servers) != 1 {
		t.Fatalf("server count = %d, want 1", len(cfg.Servers))
	}
	if cfg.Name != "Test/Server" || cfg.Version != version.Get().String() {
		t.Fatalf("server identity = %q/%q, want %q/%q", cfg.Name, cfg.Version, "Test/Server", version.Get().String())
	}
	server := cfg.Servers[0]
	if server.Name != "Test-Server" || server.Command != "npx" {
		t.Fatalf("unexpected mmmcp server identity: %#v", server)
	}
	if len(server.Args) != 2 || server.Args[1] != "${LITERAL_ARG}" {
		t.Fatalf("args = %#v, want literal interpolation syntax preserved", server.Args)
	}
	if server.Env["TOKEN"] != "${LITERAL_TOKEN}" {
		t.Fatalf("TOKEN = %q, want literal interpolation syntax preserved", server.Env["TOKEN"])
	}
}

func TestConstructMCPServerMMMCPYAMLPassesStartupTimeout(t *testing.T) {
	tests := []struct {
		name           string
		runtime        types.Runtime
		startupTimeout time.Duration
	}{
		{
			name:           "npx",
			runtime:        types.RuntimeNPX,
			startupTimeout: 2 * time.Minute,
		},
		{
			name:           "uvx",
			runtime:        types.RuntimeUVX,
			startupTimeout: 5 * time.Minute,
		},
		{
			name:    "unset",
			runtime: types.RuntimeNPX,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := constructMCPServerMMMCPYAML(ServerConfig{
				Runtime:        tt.runtime,
				MCPServerName:  "test-server",
				Command:        string(tt.runtime),
				StartupTimeout: tt.startupTimeout,
			}, nil)
			if err != nil {
				t.Fatalf("constructMCPServerMMMCPYAML() error = %v", err)
			}

			cfg, err := mmmcpconfig.Load(data, mmmcpconfig.LoadOptions{LookupEnv: func(string) (string, bool) { return "", false }})
			if err != nil {
				t.Fatalf("generated mmmcp config is invalid: %v\n%s", err, data)
			}
			if got := cfg.Servers[0].Timeout; got != tt.startupTimeout {
				t.Fatalf("timeout = %s, want %s", got, tt.startupTimeout)
			}
		})
	}
}

func TestMMMCPConfigTreatsVMCPAsAggregate(t *testing.T) {
	config := MMMCPConfig(ServerConfig{
		Runtime:                types.RuntimeVMCP,
		MCPServerName:          "vmcp-server",
		MCPServerDisplayName:   "VMCP Server",
		PassthroughHeaderNames: []string{"X-Tenant"},
		Components: []ComponentServer{
			{
				DisplayName: "search",
				URL:         "http://127.0.0.1:8080/mcp-connect/search",
				ToolPrefix:  "search_",
				Tools: []types.ToolOverride{
					{
						Name:                "find",
						OverrideName:        "find_documents",
						Description:         "find a document",
						OverrideDescription: "find documents",
						Enabled:             true,
					},
				},
			},
		},
	}, nil)

	if config.Name != "VMCP Server" || len(config.Servers) != 1 {
		t.Fatalf("vMCP config = %#v, want one aggregate component", config)
	}
	server := config.Servers[0]
	if server.Name != "search" || server.URL != "http://127.0.0.1:8080/mcp-connect/search" || server.Prefix != "search_" {
		t.Fatalf("vMCP component = %#v, want preserved name, URL, and prefix", server)
	}
	// The gateway authenticates components itself; forwarding the frontend
	// Authorization header would pin pooled sessions to an expiring token.
	wantPassthrough := []string{
		"X-Tenant",
		"X-Obot-Api-Key-Name",
		"X-Obot-Api-Key-Id",
		"X-Obot-User-Id",
		"X-Obot-User-Name",
		"X-Obot-User-Email",
		"X-Obot-IDP-User-Id",
		"X-Obot-IDP-Groups",
		"X-Obot-On-Behalf-Of-User-Id",
		"X-Obot-On-Behalf-Of-User-Name",
		"X-Obot-On-Behalf-Of-User-Email",
	}
	if !slices.Equal(server.PassthroughHeaders, wantPassthrough) {
		t.Fatalf("vMCP passthrough headers = %#v, want configured and trusted attribution headers", server.PassthroughHeaders)
	}
	if len(server.Tools) != 1 {
		t.Fatalf("vMCP tool overrides = %#v, want one", server.Tools)
	}
	tool := server.Tools[0]
	if tool.Name != "find" || tool.OverrideName != "find_documents" || tool.Description != "find a document" || tool.OverrideDescription != "find documents" || !tool.Enabled {
		t.Fatalf("vMCP tool override = %#v, want preserved override", tool)
	}
}

func TestMMMCPConfigServerNameFallsBackToName(t *testing.T) {
	config := MMMCPConfig(ServerConfig{
		MCPServerName: "fallback-server",
		URL:           "http://127.0.0.1:8080/mcp",
	}, nil)

	if config.Name != "fallback-server" || config.Version != version.Get().String() {
		t.Fatalf("server identity = %q/%q, want %q/%q", config.Name, config.Version, "fallback-server", version.Get().String())
	}
}

func TestServerHookConfigBuildsScopedHooks(t *testing.T) {
	hooks, servers := ServerHookConfig(ServerConfig{UserID: "user-1", Audiences: []string{"https://obot.example"}, Webhooks: []Webhook{
		{
			Name: "policy/resource", DisplayName: "Shared Display Name", URL: "https://policy.example/mcp", ToolName: "validate",
			Audience: "https://obot.example/mcp-connect/sms1policy-resource",
			Definitions: types.MCPSelectors{
				{Method: "tools/list"},
				{Method: "tools/call", Identifiers: []string{"echo"}},
				{Method: "resources/read", Identifiers: []string{"*"}},
			},
			MutateAllowed: true,
		},
	}})

	server, ok := servers["policy-resource"]
	if !ok {
		t.Fatalf("hook server did not use stable resource name: %#v", servers)
	}
	if server.MCPServerName != system.SystemMCPServerPrefix+"policy/resource" || server.URL != "https://policy.example/mcp" || server.UserID != "user-1" || !server.SystemMCPServer {
		t.Fatalf("unexpected native hook server config: %#v", server)
	}
	if len(server.Audiences) != 1 || server.Audiences[0] != "https://obot.example/mcp-connect/sms1policy-resource" {
		t.Fatalf("hook server did not use the webhook audience: %#v", server.Audiences)
	}
	if len(hooks) != 3 {
		t.Fatalf("got %d hook mappings, want 3: %#v", len(hooks), hooks)
	}
	if !hooks[0].Matches("tools/list", map[string]string{"name": "", "direction": "request"}) {
		t.Fatal("tools/list method selector did not match")
	}
	if !hooks[1].Matches("tools/call", map[string]string{"name": "echo"}) || hooks[1].Matches("tools/call", map[string]string{"name": "search"}) {
		t.Fatal("tools/call identifier selector did not scope by tool name")
	}
	if !hooks[2].Matches("resources/read", map[string]string{"name": "file:///readme"}) {
		t.Fatal("wildcard identifier did not match resource URI")
	}
	for _, hook := range hooks {
		if hook.Targets[0].Target != "policy-resource/validate" || hook.Targets[0].MutateDisallowed {
			t.Fatalf("unexpected hook target: %#v", hook.Targets[0])
		}
	}
}

func TestServerHookConfigRunsGuardrailFiltersInProcess(t *testing.T) {
	config := types.MCPGuardrailFilterConfig{GuardrailIDs: []string{"secrets"}, Action: types.MCPGuardrailActionRedact}
	hooks, servers := ServerHookConfig(ServerConfig{UserID: "user-1", Webhooks: []Webhook{
		{
			Name: "mwv1a", DisplayName: "Policy", URL: "https://policy.example/mcp", ToolName: "validate",
		},
		{
			Name: "mwv1b", DisplayName: "No secrets", Guardrail: &config,
			Definitions: types.MCPSelectors{{Method: "tools/call", Identifiers: []string{"echo"}}},
		},
	}})

	if _, ok := servers["mwv1b"]; ok || len(servers) != 1 {
		t.Fatalf("a guardrail filter must not have a hook server: %#v", servers)
	}
	if len(hooks) != 2 || !hooks.HasGuardrails() {
		t.Fatalf("unexpected hooks: %#v", hooks)
	}
	if target := hooks[0].Targets[0]; target.Guardrail != nil || target.Name != "Policy" || target.Target != "mwv1a/validate" {
		t.Fatalf("unexpected webhook target: %#v", target)
	}
	target := hooks[1].Targets[0]
	if target.Guardrail == nil || target.Guardrail.FilterName != "mwv1b" || target.Name != "No secrets" || target.MutateDisallowed || target.Guardrail.Config.Action != types.MCPGuardrailActionRedact {
		t.Fatalf("unexpected guardrail target: %#v", target)
	}
	if !hooks[1].Matches("tools/call", map[string]string{"name": "echo"}) || hooks[1].Matches("tools/call", map[string]string{"name": "search"}) {
		t.Fatal("guardrail filter selectors did not scope by tool name")
	}
	if only := hooks.GuardrailsOnly(); len(only) != 1 || only[0].Targets[0].Guardrail == nil {
		t.Fatalf("GuardrailsOnly = %#v", only)
	}
}

func TestEnsureServerReadyUsesHealthzPath(t *testing.T) {
	var healthzCalls, mcpCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Port discovery sends HEAD / independently of the readiness check.
		if r.Method == http.MethodHead && r.URL.Path == "/" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/ready":
			healthzCalls++
			if r.Method != http.MethodGet {
				t.Fatalf("expected healthz check to use GET, got %s", r.Method)
			}
			w.WriteHeader(http.StatusOK)
		case "/mcp":
			mcpCalls++
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	host, err := ensureServerReady(ctx, server.URL, ServerConfig{
		Runtime:       types.RuntimeContainerized,
		ContainerPort: 8000,
		ContainerPath: "/mcp",
		HealthzPath:   "/ready",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if host != "" {
		t.Fatalf("expected the dialed Host, got %q", host)
	}

	if healthzCalls != 1 {
		t.Fatalf("expected exactly one healthz call, got %d", healthzCalls)
	}
	// The MCP endpoint is probed only to choose the Host; its 500 does not affect readiness.
	if mcpCalls != 1 {
		t.Fatalf("expected the MCP endpoint to be probed once, got %d calls", mcpCalls)
	}
}

func TestEnsureServerReadyHealthzPathDecidesReadiness(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ready" {
			// Nanobot's answer when tool listing permanently fails: the health check fails at once.
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	_, err := ensureServerReady(ctx, server.URL, ServerConfig{
		Runtime:       types.RuntimeContainerized,
		ContainerPort: 8000,
		ContainerPath: "/mcp",
		HealthzPath:   "/ready",
	})
	if !errors.Is(err, ErrHealthCheckFailed) {
		t.Fatalf("ensureServerReady() error = %v, want the failed health check even with a working MCP endpoint", err)
	}
}

func TestEnsureServerReadyCancelledDuringHostProbe(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		// The caller goes away while the MCP endpoint is probed for its Host.
		cancel()
		http.Error(w, "Invalid Host header", http.StatusMisdirectedRequest)
	}))
	defer server.Close()

	host, err := ensureServerReady(ctx, server.URL, ServerConfig{
		Runtime:       types.RuntimeContainerized,
		ContainerPort: 8000,
		ContainerPath: "/mcp",
		HealthzPath:   "/health",
	})
	// An error keeps callers from caching a Host the probe never finished choosing.
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ensureServerReady() = %q, %v, want a context.Canceled error", host, err)
	}
}

func TestEnsureServerReadyHealthzPathWaitsForOK(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Port discovery sends HEAD / independently of the readiness check.
		if r.Method == http.MethodHead && r.URL.Path == "/" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/healthz" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	if _, err := ensureServerReady(ctx, server.URL+"/", ServerConfig{HealthzPath: "healthz"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if calls != 2 {
		t.Fatalf("expected two healthz calls, got %d", calls)
	}
}

// TestEnsureServerReadyHostedContainerHost covers containerized images that accept only their own loopback Host, as
// mcp-grafana does to guard against DNS rebinding. Readiness keeps the dialed Host unless the server rejects it.
// answerSlowly answers after the readiness probe client's 1s timeout, or returns once the client gives up.
func answerSlowly(w http.ResponseWriter, r *http.Request) {
	// The server notices the client going away only once the body is read.
	_, _ = io.Copy(io.Discard, r.Body)
	select {
	case <-r.Context().Done():
	case <-time.After(1500 * time.Millisecond):
		w.WriteHeader(http.StatusOK)
	}
}

func TestEnsureServerReadyHostedContainerHost(t *testing.T) {
	const loopbackHost = "localhost:8000"
	rejectUnlessLoopback := func(status int) func(http.ResponseWriter, *http.Request, int) {
		return func(w http.ResponseWriter, r *http.Request, _ int) {
			if r.Host != loopbackHost {
				http.Error(w, "forbidden: host not allowed", status)
				return
			}
			w.WriteHeader(http.StatusOK)
		}
	}

	tests := []struct {
		name string
		// The test server dials 127.0.0.1:<port>, so ContainerPort 8000 tells the loopback Host from the dialed one.
		config ServerConfig
		// handle answers request n (from 1) of the readiness check.
		handle         func(w http.ResponseWriter, r *http.Request, n int)
		timeout        time.Duration
		wantHost       string
		wantErr        bool
		wantDeleteHost string
		// wantNoLoopback means the server never rejected the dialed Host, so the loopback Host is never tried.
		wantNoLoopback bool
		// wantErrContains, when set, must appear in the error.
		wantErrContains string
		// wantRequests, when set, is the number of requests the server receives.
		wantRequests int
	}{
		{
			name: "streamable HTTP rejecting the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				if r.Host != loopbackHost {
					http.Error(w, "forbidden: host not allowed", http.StatusForbidden)
					return
				}
				if r.Method == http.MethodPost {
					w.Header().Set("Mcp-Session-Id", "probe")
				}
				w.WriteHeader(http.StatusOK)
			},
			wantHost:       loopbackHost,
			wantDeleteHost: loopbackHost,
		},
		{
			name: "SSE only, rejecting the dialed Host on the GET",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/sse",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				switch {
				case r.Method == http.MethodPost:
					w.WriteHeader(http.StatusMethodNotAllowed)
				case r.Host != loopbackHost:
					http.Error(w, "forbidden: host not allowed", http.StatusForbidden)
				default:
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte("event: endpoint\ndata: /messages\n\n"))
				}
			},
			wantHost: loopbackHost,
		},
		{
			name: "421 Misdirected Request, as the Python MCP SDK answers",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
			},
			handle:   rejectUnlessLoopback(http.StatusMisdirectedRequest),
			wantHost: loopbackHost,
		},
		{
			// Assumes the image checks Host on its healthz endpoint too, as mcp-grafana does.
			name: "healthz path rejecting the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				HealthzPath:   "/healthz",
			},
			handle:   rejectUnlessLoopback(http.StatusForbidden),
			wantHost: loopbackHost,
		},
		{
			// The Python MCP SDK checks Host in its MCP transport, so a custom health route skips the check.
			name: "open healthz path, MCP endpoint rejecting the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
				HealthzPath:   "/health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				switch {
				case r.URL.Path == "/health":
					w.WriteHeader(http.StatusOK)
				case r.Host != loopbackHost:
					http.Error(w, "Invalid Host header", http.StatusMisdirectedRequest)
				default:
					if r.Method == http.MethodPost {
						w.Header().Set("Mcp-Session-Id", "probe")
					}
					w.WriteHeader(http.StatusOK)
				}
			},
			wantHost:       loopbackHost,
			wantDeleteHost: loopbackHost,
		},
		{
			name: "open healthz path, MCP endpoint needing auth keeps the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
				HealthzPath:   "/health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				if r.URL.Path == "/health" {
					w.WriteHeader(http.StatusOK)
					return
				}
				w.WriteHeader(http.StatusUnauthorized)
			},
			wantNoLoopback: true,
		},
		{
			name: "open healthz path, MCP endpoint rejecting both Hosts keeps the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
				HealthzPath:   "/health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				if r.URL.Path == "/health" {
					w.WriteHeader(http.StatusOK)
					return
				}
				http.Error(w, "forbidden", http.StatusForbidden)
			},
		},
		{
			name: "open healthz path, MCP endpoint answering 503 before rejecting the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
				HealthzPath:   "/health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, n int) {
				switch {
				case r.URL.Path == "/health":
					w.WriteHeader(http.StatusOK)
				case n == 2:
					// The first MCP request, while the server is still starting.
					w.WriteHeader(http.StatusServiceUnavailable)
				case r.Host != loopbackHost:
					http.Error(w, "Invalid Host header", http.StatusMisdirectedRequest)
				default:
					w.WriteHeader(http.StatusOK)
				}
			},
			wantHost: loopbackHost,
		},
		{
			// A Host-routing proxy answers 502 for a Host it cannot route, which does not show the server accepts it.
			name: "open healthz path, loopback Host answering 502 keeps the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
				HealthzPath:   "/health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				switch {
				case r.URL.Path == "/health":
					w.WriteHeader(http.StatusOK)
				case r.Host != loopbackHost:
					http.Error(w, "RBAC: access denied", http.StatusForbidden)
				default:
					w.WriteHeader(http.StatusBadGateway)
				}
			},
		},
		{
			name: "open healthz path, slow answer to the loopback Host after a 421",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
				HealthzPath:   "/health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				switch {
				case r.URL.Path == "/health":
					w.WriteHeader(http.StatusOK)
				case r.Host != loopbackHost:
					http.Error(w, "Invalid Host header", http.StatusMisdirectedRequest)
				default:
					answerSlowly(w, r)
				}
			},
			wantHost:     loopbackHost,
			wantRequests: 3,
		},
		{
			name: "open healthz path, slow answer to the dialed Host is probed once",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
				HealthzPath:   "/health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				if r.URL.Path == "/health" {
					w.WriteHeader(http.StatusOK)
					return
				}
				answerSlowly(w, r)
			},
			wantNoLoopback: true,
			wantRequests:   2,
		},
		{
			name: "open healthz path, dropped connection before rejecting the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
				HealthzPath:   "/health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, n int) {
				switch {
				case r.URL.Path == "/health":
					w.WriteHeader(http.StatusOK)
				case n == 2:
					// The first MCP request: the connection drops without an answer.
					conn, _, err := w.(http.Hijacker).Hijack()
					if err == nil {
						_ = conn.Close()
					}
				case r.Host != loopbackHost:
					http.Error(w, "Invalid Host header", http.StatusMisdirectedRequest)
				default:
					w.WriteHeader(http.StatusOK)
				}
			},
			wantHost: loopbackHost,
		},
		{
			// Envoy answers 404 for a Host it has no route for, which does not show the server accepts it.
			name: "open healthz path, loopback Host answering 404 keeps the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
				HealthzPath:   "/health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				switch {
				case r.URL.Path == "/health":
					w.WriteHeader(http.StatusOK)
				case r.Host != loopbackHost:
					http.Error(w, "RBAC: access denied", http.StatusForbidden)
				default:
					http.NotFound(w, r)
				}
			},
		},
		{
			name: "wrong healthz path reports both Hosts' answers",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				HealthzPath:   "/wrong-health",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				if r.Host != loopbackHost {
					http.Error(w, "forbidden: host not allowed", http.StatusForbidden)
					return
				}
				http.NotFound(w, r)
			},
			timeout:         500 * time.Millisecond,
			wantErr:         true,
			wantErrContains: "dialed Host: unexpected status code 403: forbidden: host not allowed; Host localhost:8000: unexpected status code 404: 404 page not found",
		},
		{
			name: "wrong path reports both Hosts' answers",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/wrong",
			},
			handle: func(w http.ResponseWriter, r *http.Request, _ int) {
				if r.Host != loopbackHost {
					http.Error(w, "forbidden: host not allowed", http.StatusForbidden)
					return
				}
				http.NotFound(w, r)
			},
			timeout:         500 * time.Millisecond,
			wantErr:         true,
			wantErrContains: "dialed Host: unexpected status code [403]: forbidden: host not allowed; Host localhost:8000: unexpected status code [404]: 404 page not found",
		},
		{
			name: "server accepting any Host keeps the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
			},
			handle: func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.WriteHeader(http.StatusOK)
			},
			wantNoLoopback: true,
		},
		{
			name: "503 while starting never tries the loopback Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
			},
			handle: func(w http.ResponseWriter, _ *http.Request, n int) {
				// Requests 1 and 2 are the first attempt's POST and SSE fallback.
				if n <= 2 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.WriteHeader(http.StatusOK)
			},
			wantNoLoopback: true,
		},
		{
			name: "transient rejection keeps the dialed Host",
			config: ServerConfig{
				Runtime:       types.RuntimeContainerized,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
			},
			handle: func(w http.ResponseWriter, r *http.Request, n int) {
				switch {
				case r.Method == http.MethodGet:
					w.WriteHeader(http.StatusMethodNotAllowed)
				case n == 1:
					http.Error(w, "RBAC: access denied", http.StatusForbidden)
				case r.Host == loopbackHost:
					// A Host-routing proxy in front of the server matches no route for the loopback Host.
					w.WriteHeader(http.StatusBadGateway)
				default:
					w.WriteHeader(http.StatusOK)
				}
			},
		},
		{
			name: "runtime without a container Host never sends the loopback Host",
			config: ServerConfig{
				Runtime:       types.RuntimeNPX,
				ContainerPort: 8000,
				ContainerPath: "/mcp",
			},
			handle:         rejectUnlessLoopback(http.StatusForbidden),
			timeout:        500 * time.Millisecond,
			wantErr:        true,
			wantNoLoopback: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				mu          sync.Mutex
				requests    int
				hosts       []string
				deleteHosts []string
			)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				requests++
				n := requests
				hosts = append(hosts, r.Host)
				if r.Method == http.MethodDelete {
					deleteHosts = append(deleteHosts, r.Host)
				}
				mu.Unlock()
				tt.handle(w, r, n)
			}))
			defer server.Close()
			dialedHost := strings.TrimPrefix(server.URL, "http://")

			ctx, cancel := context.WithTimeout(t.Context(), cmp.Or(tt.timeout, 2*time.Second))
			defer cancel()

			host, err := ensureServerReady(ctx, server.URL, tt.config)
			if tt.wantErr != (err != nil) {
				t.Fatalf("ensureServerReady() error = %v, want error %t", err, tt.wantErr)
			}
			if tt.wantErrContains != "" && !strings.Contains(err.Error(), tt.wantErrContains) {
				t.Fatalf("ensureServerReady() error = %v, want it to contain %q", err, tt.wantErrContains)
			}
			if host != tt.wantHost {
				t.Fatalf("ensureServerReady() host = %q, want %q", host, tt.wantHost)
			}

			mu.Lock()
			defer mu.Unlock()
			if hosts[0] != dialedHost {
				t.Fatalf("first request Host = %q, want the dialed %q", hosts[0], dialedHost)
			}
			if tt.wantNoLoopback && slices.Contains(hosts, loopbackHost) {
				t.Fatalf("request Hosts = %v, want none to be %q", hosts, loopbackHost)
			}
			if tt.wantRequests != 0 && requests != tt.wantRequests {
				t.Fatalf("server received %d requests (Hosts %v), want %d", requests, hosts, tt.wantRequests)
			}
			if tt.wantDeleteHost != "" && !slices.Equal(deleteHosts, []string{tt.wantDeleteHost}) {
				t.Fatalf("probe session DELETE Hosts = %v, want [%q]", deleteHosts, tt.wantDeleteHost)
			}
		})
	}
}

func TestMMMCPConfigDisablesNPXAudit(t *testing.T) {
	tests := []struct {
		name    string
		runtime types.Runtime
		// want is the expected NPM_CONFIG_AUDIT value, empty when it should not be set at all.
		want string
	}{
		{
			name:    "npx",
			runtime: types.RuntimeNPX,
			want:    "false",
		},
		{
			name:    "uvx",
			runtime: types.RuntimeUVX,
			want:    "",
		},
		{
			name:    "containerized",
			runtime: types.RuntimeContainerized,
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := MMMCPConfig(ServerConfig{
				MCPServerName: "test-server",
				Runtime:       tt.runtime,
			}, nil)

			if got := config.Servers[0].Env["NPM_CONFIG_AUDIT"]; got != tt.want {
				t.Fatalf("NPM_CONFIG_AUDIT = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHostedContainerHostSkipsProxiedServers(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.example.com:3128")
	t.Setenv("http_proxy", "")
	t.Setenv("REQUEST_METHOD", "")

	server := ServerConfig{Runtime: types.RuntimeContainerized, ContainerPort: 8000}
	for _, tt := range []struct {
		name    string
		url     string
		noProxy string
		want    string
	}{
		{
			name: "Service reached through the proxy",
			url:  "http://srv.obot-mcp.svc.cluster.local/mcp",
			want: "",
		},
		{
			name:    "Service excluded by NO_PROXY",
			url:     "http://srv.obot-mcp.svc.cluster.local/mcp",
			noProxy: ".svc.cluster.local",
			want:    "localhost:8000",
		},
		{
			name: "loopback address, never proxied",
			url:  "http://127.0.0.1:32768/mcp",
			want: "localhost:8000",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("NO_PROXY", tt.noProxy)
			t.Setenv("no_proxy", "")
			if got := hostedContainerHost(server, tt.url); got != tt.want {
				t.Fatalf("hostedContainerHost() = %q, want %q", got, tt.want)
			}
		})
	}
}
