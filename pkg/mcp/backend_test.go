package mcp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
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

	if err := ensureServerReady(ctx, server.URL, ServerConfig{
		Runtime:       types.RuntimeContainerized,
		ContainerPath: "/mcp",
		HealthzPath:   "/ready",
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if healthzCalls != 1 {
		t.Fatalf("expected exactly one healthz call, got %d", healthzCalls)
	}
	if mcpCalls != 0 {
		t.Fatalf("expected MCP endpoint not to be probed, got %d calls", mcpCalls)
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

	if err := ensureServerReady(ctx, server.URL+"/", ServerConfig{HealthzPath: "healthz"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if calls != 2 {
		t.Fatalf("expected two healthz calls, got %d", calls)
	}
}

// TestEnsureServerReadySendsLoopbackHostForContainerizedServer covers HTTP MCP images that
// enforce a Host allowlist, such as mcp-grafana's DNS-rebinding protection. Obot reaches a
// Kubernetes-hosted container through its Service name, but the image only allows the loopback
// address it was told to listen on. The readiness check must send that loopback Host.
func TestEnsureServerReadySendsLoopbackHostForContainerizedServer(t *testing.T) {
	var (
		wantHost string
		gotHost  string
	)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && r.URL.Path == "/" {
			http.NotFound(w, r)
			return
		}
		gotHost = r.Host
		if r.URL.Path != "/mcp" {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Host != wantHost {
			http.Error(w, "forbidden: host not allowed", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}
	_, portString, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("failed to parse test server port: %v", err)
	}
	port, err := strconv.Atoi(portString)
	if err != nil {
		t.Fatalf("failed to parse test server port: %v", err)
	}
	wantHost = net.JoinHostPort("localhost", portString)

	if err := ensureServerReady(ctx, server.URL, ServerConfig{
		Runtime:       types.RuntimeContainerized,
		ContainerPath: "/mcp",
		ContainerPort: port,
	}); err != nil {
		t.Fatalf("ensureServerReady() error = %v, want nil (Host was %q, want %q)", err, gotHost, wantHost)
	}
	if gotHost != wantHost {
		t.Fatalf("readiness Host = %q, want %q", gotHost, wantHost)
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
