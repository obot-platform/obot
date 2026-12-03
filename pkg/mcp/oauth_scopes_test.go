package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQueryOAuthScopesUsesChallengeAndResourceMetadata(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mcp":
			w.Header().Set("WWW-Authenticate", `Bearer scope="read", resource_metadata="`+server.URL+`/resource"`)
			w.WriteHeader(http.StatusUnauthorized)
		case "/resource":
			_ = json.NewEncoder(w).Encode(map[string]any{"resource": server.URL + "/mcp", "authorization_servers": []string{server.URL}, "scopes_supported": []string{"send", "read"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	scopes, err := QueryOAuthScopes(t.Context(), server.Client(), ServerConfig{URL: server.URL + "/mcp"})
	require.NoError(t, err)
	require.Equal(t, []string{"read", "send"}, scopes)
}

func TestQueryOAuthScopesFallsBackToAuthorizationServer(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mcp":
			w.WriteHeader(http.StatusUnauthorized)
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                   server.URL,
				"scopes_supported":         []string{"send", "read", "read"},
				"response_types_supported": []string{"code"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	scopes, err := QueryOAuthScopes(t.Context(), server.Client(), ServerConfig{URL: server.URL + "/mcp"})
	require.NoError(t, err)
	require.Equal(t, []string{"read", "send"}, scopes)
}
