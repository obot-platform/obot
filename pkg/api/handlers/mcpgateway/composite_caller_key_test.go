package mcpgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/mmmcp"
	mmmcpconfig "github.com/obot-platform/mmmcp/config"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/jwt/persistent"
	obotmcp "github.com/obot-platform/obot/pkg/mcp"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
)

// callerTransport identifies the test caller to the frontend.
type callerTransport string

func compositeTestCallerKey(t *testing.T, tokenContext persistent.TokenContext, issuedAt time.Time) string {
	t.Helper()
	tokenContext.IssuedAt = persistent.NewTime(issuedAt)
	key, ok := compositeCallerKey(t.Context(), fakeCompositeTokens{}, "Bearer "+compositeTestToken(t, tokenContext, issuedAt.Add(compositeLoopbackTokenTTL)))
	require.True(t, ok, "a composite loopback token has a caller key")
	return key
}

func TestCompositeCallerKeyIgnoresTokenTimes(t *testing.T) {
	now := time.Now()
	first := compositeTestCallerKey(t, compositeTestTokenContext(), now)
	reminted := compositeTestCallerKey(t, compositeTestTokenContext(), now.Add(time.Minute))

	require.Equal(t, first, reminted, "every loopback token the outer hop mints for one caller has the same key")
	require.True(t, strings.HasPrefix(first, "loopback:"), "key = %q", first)
}

func TestCompositeCallerKeyChangesWithEveryClaim(t *testing.T) {
	base := compositeTestCallerKey(t, compositeTestTokenContext(), time.Now())

	tests := []struct {
		name   string
		change func(*persistent.TokenContext)
	}{
		{
			name:   "user",
			change: func(c *persistent.TokenContext) { c.UserID = "user-2" },
		},
		{
			name:   "principal kind",
			change: func(c *persistent.TokenContext) { c.PrincipalKind = "agent" },
		},
		{
			name:   "audience",
			change: func(c *persistent.TokenContext) { c.Audience = "https://obot.example/mcp-connect-composite/other" },
		},
		{
			name:   "groups",
			change: func(c *persistent.TokenContext) { c.UserGroups = append(c.UserGroups, types.GroupClaudeEnvironment) },
		},
		{
			name:   "vMCP connection",
			change: func(c *persistent.TokenContext) { c.MCPID = "vmcpi1other" },
		},
		{
			name:   "authorized components",
			change: func(c *persistent.TokenContext) { c.AuthorizedMCPIDs = append(c.AuthorizedMCPIDs, "ms1other") },
		},
		{
			name:   "OAuth connection",
			change: func(c *persistent.TokenContext) { c.OAuthConnectionID = "vmcp1other" },
		},
		{
			name:   "OAuth client",
			change: func(c *persistent.TokenContext) { c.OAuthClientID = "client" },
		},
		{
			name:   "API key",
			change: func(c *persistent.TokenContext) { c.APIKeyID = "42" },
		},
		{
			name:   "auth provider",
			change: func(c *persistent.TokenContext) { c.AuthProviderName = "other" },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changed := compositeTestTokenContext()
			tt.change(&changed)
			require.NotEqual(t, base, compositeTestCallerKey(t, changed, time.Now()))
		})
	}
}

func TestCompositeCallerKeyRefusesOtherAuthorization(t *testing.T) {
	nonComposite := compositeTestTokenContext()
	nonComposite.UserGroups = []string{types.GroupMCP, types.GroupAuthenticated}

	tests := []struct {
		name          string
		authorization string
	}{
		{
			name: "missing",
		},
		{
			name:          "not bearer",
			authorization: "Basic dXNlcjpwYXNz",
		},
		{
			name:          "undecodable",
			authorization: "Bearer not-a-token",
		},
		{
			name:          "expired",
			authorization: "Bearer " + compositeTestToken(t, compositeTestTokenContext(), time.Now().Add(-time.Second)),
		},
		{
			name:          "not composite",
			authorization: "Bearer " + compositeTestToken(t, nonComposite, time.Now().Add(compositeLoopbackTokenTTL)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key, ok := compositeCallerKey(t.Context(), fakeCompositeTokens{}, tt.authorization)
			require.False(t, ok, "key = %q", key)
		})
	}
}

// TestStatelessCompositeRequestsShareComponentConnections checks that the loopback tokens the outer hop mints for each
// request of one caller, which differ only in their times, let the composite run that caller's tool calls on one
// component connection, and that another caller gets its own.
func TestStatelessCompositeRequestsShareComponentConnections(t *testing.T) {
	tokens := fakeCompositeTokens{}
	gatewayClient := newLocalAgentAuditLogTestGatewayClient(t)

	server := gomcp.NewServer(&gomcp.Implementation{Name: "component", Version: "test"}, nil)
	server.AddTool(&gomcp.Tool{Name: "whoami", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		return &gomcp.CallToolResult{}, nil
	})
	mcpHandler := gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return server }, nil)
	var (
		mu sync.Mutex
		// callSessions are the component sessions each caller's tool calls arrived on.
		callSessions = map[string]map[string]bool{}
	)
	componentGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		claims, err := tokens.DecodeToken(r.Context(), bearer)
		if err != nil {
			http.Error(w, "invalid internal token", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			var msg struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(body, &msg)
			if msg.Method == "tools/call" {
				mu.Lock()
				if callSessions[claims.UserID] == nil {
					callSessions[claims.UserID] = map[string]bool{}
				}
				callSessions[claims.UserID][r.Header.Get("Mcp-Session-Id")] = true
				mu.Unlock()
			}
		}
		mcpHandler.ServeHTTP(w, r)
	}))
	defer componentGateway.Close()

	composite, err := mmmcp.New(t.Context(), &mmmcpconfig.Config{}, mmmcp.Options{
		OAuth: compositeComponentAuth{ctx: t.Context(), tokens: tokens},
	})
	require.NoError(t, err)
	defer composite.Close()
	serverConfig := obotmcp.ServerConfig{
		Runtime:       types.RuntimeVMCP,
		MCPServerName: "vmcp",
		Components: []obotmcp.ComponentServer{
			{
				DisplayName: "component",
				URL:         componentGateway.URL,
			},
		},
	}

	var minted int
	frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller := &user.DefaultInfo{UID: r.Header.Get("X-Test-Caller"), Name: "caller"}
		// The outer hop mints a token per request; a later issue time makes each one differ.
		mu.Lock()
		minted++
		now := time.Now().Add(time.Duration(minted) * time.Second)
		mu.Unlock()
		token, _, err := newCompositeLoopbackToken(r.Context(), tokens, compositeLoopbackTokenContext(caller, "https://obot.example/vmcp", "vmcp", []string{"component"}, "vmcpi1connection", now), now)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		r.Header.Set("Authorization", "Bearer "+token)
		cfg, err := compositeConfig(api.Context{Request: r, GatewayClient: gatewayClient, User: caller}, serverConfig)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		ctx := mmmcp.ContextWithConfig(r.Context(), cfg)
		if key, ok := compositeCallerKey(r.Context(), tokens, r.Header.Get("Authorization")); ok {
			ctx = mmmcp.ContextWithCallerKey(ctx, key)
		}
		composite.HTTPHandler().ServeHTTP(w, r.WithContext(ctx))
	}))
	defer frontend.Close()

	for _, caller := range []string{"user-1", "user-2"} {
		session, err := gomcp.NewClient(&gomcp.Implementation{Name: "client", Version: "test"}, nil).Connect(t.Context(), &gomcp.StreamableClientTransport{
			Endpoint:             frontend.URL,
			HTTPClient:           &http.Client{Transport: callerTransport(caller)},
			DisableStandaloneSSE: true,
		}, nil)
		require.NoError(t, err)
		require.Empty(t, session.ID(), "exercise the stateless protocol")
		for range 3 {
			result, err := session.CallTool(t.Context(), &gomcp.CallToolParams{Name: "whoami"})
			require.NoError(t, err)
			require.False(t, result.IsError, "tool error: %v", result.Content)
		}
		require.NoError(t, session.Close())
	}

	mu.Lock()
	defer mu.Unlock()
	// Catalog discovery still opens connections of its own; only operations share them.
	require.Len(t, callSessions, 2)
	var sessions []string
	for caller, ids := range callSessions {
		require.Len(t, ids, 1, "%s's tool calls used one component session", caller)
		for id := range ids {
			require.NotEmpty(t, id, "the component session is stateful")
			sessions = append(sessions, id)
		}
	}
	require.NotEqual(t, sessions[0], sessions[1], "callers never share a component session")
}

func (c callerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Test-Caller", string(c))
	return http.DefaultTransport.RoundTrip(r)
}
