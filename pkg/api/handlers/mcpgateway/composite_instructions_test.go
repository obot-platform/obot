package mcpgateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/mmmcp"
	"github.com/obot-platform/obot/apiclient/types"
	obotmcp "github.com/obot-platform/obot/pkg/mcp"
)

func TestVMCPInitializeForwardsComponentInstructions(t *testing.T) {
	for _, test := range []struct {
		name            string
		components      []instructionsTestComponent
		protocolVersion string
		expected        string
	}{
		{
			name: "single component passes instructions through",
			components: []instructionsTestComponent{{
				name:         "Alpha",
				instructions: "Read the guide before publishing.",
			}},
			expected: "Read the guide before publishing.",
		},
		{
			name: "initialize passes instructions through",
			components: []instructionsTestComponent{{
				name:         "Alpha",
				instructions: "Read the guide before publishing.",
			}},
			protocolVersion: "2025-11-25",
			expected:        "Read the guide before publishing.",
		},
		{
			name: "multiple components are concatenated under headings",
			components: []instructionsTestComponent{
				{name: "Alpha", instructions: "Alpha rules."},
				{name: "Beta", instructions: "Beta rules."},
			},
			expected: "## Alpha\n\nAlpha rules.\n\n## Beta\n\nBeta rules.",
		},
		{
			name: "components without instructions are omitted",
			components: []instructionsTestComponent{
				{name: "Alpha"},
				{name: "Beta", instructions: "Beta rules."},
			},
			expected: "Beta rules.",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler, err := NewHandler(t.Context(), nil, nil, nil, nil, "", "", "", nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer handler.Close()

			serverConfig := obotmcp.ServerConfig{
				Runtime:              types.RuntimeVMCP,
				MCPServerName:        "vmcpi1instructions",
				MCPServerDisplayName: "Instructions",
			}
			for i := range test.components {
				component := &test.components[i]
				upstream := instructionsTestServer(t, component.name, component.instructions)
				defer upstream.Close()
				serverConfig.Components = append(serverConfig.Components, obotmcp.ComponentServer{
					Name:        "ms1" + component.name,
					DisplayName: component.name,
					URL:         upstream.URL,
				})
			}
			cfg := obotmcp.MMMCPConfig(serverConfig, nil)

			frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := context.WithValue(r.Context(), upstreamCaptureConfigKey{}, serverConfig)
				ctx = mmmcp.ContextWithConfig(ctx, cfg)
				handler.composite.HTTPHandler().ServeHTTP(w, r.WithContext(ctx))
			}))
			defer frontend.Close()

			client := gomcp.NewClient(&gomcp.Implementation{Name: "test", Version: "1"}, nil)
			var sessionOptions *gomcp.ClientSessionOptions
			if test.protocolVersion != "" {
				sessionOptions = &gomcp.ClientSessionOptions{ProtocolVersion: test.protocolVersion}
			}
			session, err := client.Connect(t.Context(), &gomcp.StreamableClientTransport{
				Endpoint:             frontend.URL,
				DisableStandaloneSSE: true,
			}, sessionOptions)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()

			got := session.InitializeResult().Instructions
			if test.expected != "" && got != test.expected {
				t.Fatalf("initialize instructions = %q, want %q", got, test.expected)
			}
		})
	}
}

type instructionsTestComponent struct {
	name         string
	instructions string
}

func instructionsTestServer(t *testing.T, name, instructions string) *httptest.Server {
	t.Helper()
	server := gomcp.NewServer(&gomcp.Implementation{Name: name, Version: "1"}, &gomcp.ServerOptions{Instructions: instructions})
	return httptest.NewServer(gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server {
		return server
	}, nil))
}
