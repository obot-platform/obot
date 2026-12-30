package oauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/principal/principaltest"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/rest"
)

// TestVMCPAsksToSignInAgainWhenComponentTokenExpiredWithoutRefreshToken checks that a vMCP whose remote component's
// token expired, and came with no refresh token, asks the user to sign in to the component again. Before, the token
// source failed the component's initialize before it was sent ("oauth2: token expired and refresh token is not set"),
// so the server never answered 401, the user was never asked to sign in, and the vMCP failed to connect until it was
// recreated.
//
// The server is shaped like one seen in the field: it publishes no protected resource metadata, and its authorization
// server metadata lists refresh_token in grant_types_supported but has no scopes_supported, so offline_access is never
// requested and the token it issued has no refresh token.
func TestVMCPAsksToSignInAgainWhenComponentTokenExpiredWithoutRefreshToken(t *testing.T) {
	server := gomcp.NewServer(&gomcp.Implementation{Name: "remote", Version: "test"}, nil)
	transport := gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return server }, nil)
	var providerURL string
	var anonymous, withStaleToken atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/.well-known/oauth-authorization-server"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                                providerURL + "/",
				"authorization_endpoint":                providerURL + "/authorize",
				"token_endpoint":                        providerURL + "/token",
				"registration_endpoint":                 providerURL + "/register",
				"response_types_supported":              []string{"code"},
				"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
				"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic"},
				"code_challenge_methods_supported":      []string{"S256"},
			})
		case r.URL.Path == "/register":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"client_id": "provider-client", "client_secret": "provider-secret"})
		case r.URL.Path == "/mcp":
			switch r.Header.Get("Authorization") {
			case "Bearer fresh-token":
				transport.ServeHTTP(w, r)
				return
			case "":
				anonymous.Add(1)
			default:
				withStaleToken.Add(1)
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
		default:
			// No protected resource metadata, and no OpenID configuration.
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	providerURL = provider.URL

	vmcp := vmcpComponentVMCP(false)
	vmcp.Spec.Manifest.Components[0].CatalogEntry.Manifest = types.MCPServerCatalogEntryManifest{
		Runtime:      types.RuntimeRemote,
		RemoteConfig: &types.RemoteCatalogConfig{FixedURL: providerURL + "/mcp"},
	}
	instance := syncedVMCPInstance(vmcpComponentInstance("vmcpi1expired", vmcp.Name), vmcp)
	component := vmcpComponentServer("ms1expired", "", vmcp.Name)
	component.Spec.Manifest = types.MCPServerManifest{
		Name:         "Remote",
		Runtime:      types.RuntimeRemote,
		RemoteConfig: &types.RemoteRuntimeConfig{URL: providerURL + "/mcp"},
	}
	connection := syncedVMCPConnection(&v1.MCPServerInstance{
		Name:      "msi1expired",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerInstanceSpec{
			MCPServerName:   component.Name,
			VMCPInstanceID:  instance.Name,
			VMCPComponentID: "component",
			UserID:          "42",
		},
	}, vmcp, instance)
	storage := &vmcpOAuthInitialEventsClient{WithWatch: vmcpConsentStorage(vmcp, instance, component, connection)}
	gateway := vmcpConsentGateway(t)
	tokens := mcp.NewGlobalTokenStore(gateway)
	manager, err := mcp.NewSessionManager(t.Context(), false, false, tokens, nil, "https://obot.example", 8080,
		mcp.Options{MCPRuntimeBackend: mcp.RuntimeBackendKubernetes, MCPNamespace: "mcp"}, nil,
		&rest.Config{Host: "http://kubernetes.invalid"}, storage, storage, storage, gateway, system.DefaultNamespace, nil, nil, nil)
	require.NoError(t, err)
	factory := NewMCPOAuthHandlerFactory("https://obot.example", manager, storage, gateway, tokens, "", false, nil)
	user := principaltest.AsUser(&kuser.DefaultInfo{UID: "42"})
	req := vmcpComponentRequest(storage, instance.Name, component.Name)
	req.GatewayClient = gateway
	req.User = user

	// The user signed in to the component once, and the server issued no refresh token. The token has since expired.
	connectionTokens := tokens.ForUserAndMCP("42", connection.Name, providerURL+"/mcp", "")
	require.NoError(t, connectionTokens.SetTokenConfig(t.Context(), &oauth2.Config{
		ClientID:     "provider-client",
		ClientSecret: "provider-secret",
		Endpoint:     oauth2.Endpoint{AuthURL: providerURL + "/authorize", TokenURL: providerURL + "/token"},
	}, &oauth2.Token{
		AccessToken: "expired-token",
		TokenType:   "Bearer",
		Expiry:      time.Now().Add(-time.Hour),
	}))

	aggregate, aggregateConfig, err := manager.ServerForAction(t.Context(), instance.Name, user)
	require.NoError(t, err)
	authURL, err := factory.CheckForMCPAuth(req, aggregate, aggregateConfig, "42", instance.Name, "")
	require.NoError(t, err, "an expired token with no refresh token must ask the user to sign in, not fail the vMCP")
	require.Equal(t, "https://obot.example/auth/mcp/composite/"+instance.Name, authURL)
	require.Positive(t, anonymous.Load(), "the component must be reached without the expired token")
	require.Zero(t, withStaleToken.Load(), "the expired token must not be sent")
	_, stored, err := connectionTokens.GetTokenConfig(t.Context())
	require.NoError(t, err)
	require.Nil(t, stored, "the expired token must be removed, so that nothing reports the component as signed in")

	// The setup page the user is sent to offers the component's sign-in.
	pending, err := factory.pendingVMCPAuth(req, instance.Name, "")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.True(t, strings.HasPrefix(pending[0].AuthURL, providerURL+"/authorize?"), pending[0].AuthURL)

	// Once the user signs in again, the vMCP connects.
	require.NoError(t, connectionTokens.SetTokenConfig(t.Context(), &oauth2.Config{
		ClientID:     "provider-client",
		ClientSecret: "provider-secret",
		Endpoint:     oauth2.Endpoint{AuthURL: providerURL + "/authorize", TokenURL: providerURL + "/token"},
	}, &oauth2.Token{
		AccessToken: "fresh-token",
		TokenType:   "Bearer",
		Expiry:      time.Now().Add(time.Hour),
	}))
	authURL, err = factory.CheckForMCPAuth(req, aggregate, aggregateConfig, "42", instance.Name, "")
	require.NoError(t, err)
	require.Empty(t, authURL)
}

// TestVMCPAsksToSignInAgainWhenComponentRefreshReturnsInvalidClient checks that when a component's stored token has
// expired with a refresh token, and the upstream /token endpoint answers invalid_client, the vMCP asks the user to
// sign in again (rather than failing initialize before sending the request), while preserving the stored token until
// a new sign-in succeeds.
func TestVMCPAsksToSignInAgainWhenComponentRefreshReturnsInvalidClient(t *testing.T) {
	server := gomcp.NewServer(&gomcp.Implementation{Name: "remote", Version: "test"}, nil)
	transport := gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return server }, nil)
	var providerURL string
	var tokenRefreshes, anonymous, withStaleToken atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/.well-known/oauth-authorization-server"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                                providerURL + "/",
				"authorization_endpoint":                providerURL + "/authorize",
				"token_endpoint":                        providerURL + "/token",
				"registration_endpoint":                 providerURL + "/register",
				"response_types_supported":              []string{"code"},
				"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
				"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic"},
				"code_challenge_methods_supported":      []string{"S256"},
			})
		case r.URL.Path == "/register":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"client_id": "provider-client", "client_secret": "provider-secret"})
		case r.URL.Path == "/token":
			tokenRefreshes.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_client","error_description":"unknown client"}`))
		case r.URL.Path == "/mcp":
			switch r.Header.Get("Authorization") {
			case "Bearer fresh-token":
				transport.ServeHTTP(w, r)
				return
			case "":
				anonymous.Add(1)
			default:
				withStaleToken.Add(1)
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	providerURL = provider.URL

	vmcp := vmcpComponentVMCP(false)
	vmcp.Spec.Manifest.Components[0].CatalogEntry.Manifest = types.MCPServerCatalogEntryManifest{
		Runtime:      types.RuntimeRemote,
		RemoteConfig: &types.RemoteCatalogConfig{FixedURL: providerURL + "/mcp"},
	}
	instance := syncedVMCPInstance(vmcpComponentInstance("vmcpi1invalidclient", vmcp.Name), vmcp)
	component := vmcpComponentServer("ms1invalidclient", "", vmcp.Name)
	component.Spec.Manifest = types.MCPServerManifest{
		Name:         "Remote",
		Runtime:      types.RuntimeRemote,
		RemoteConfig: &types.RemoteRuntimeConfig{URL: providerURL + "/mcp"},
	}
	connection := syncedVMCPConnection(&v1.MCPServerInstance{
		Name:      "msi1invalidclient",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerInstanceSpec{
			MCPServerName:   component.Name,
			VMCPInstanceID:  instance.Name,
			VMCPComponentID: "component",
			UserID:          "42",
		},
	}, vmcp, instance)
	storage := &vmcpOAuthInitialEventsClient{WithWatch: vmcpConsentStorage(vmcp, instance, component, connection)}
	gateway := vmcpConsentGateway(t)
	tokens := mcp.NewGlobalTokenStore(gateway)
	manager, err := mcp.NewSessionManager(t.Context(), false, false, tokens, nil, "https://obot.example", 8080,
		mcp.Options{MCPRuntimeBackend: mcp.RuntimeBackendKubernetes, MCPNamespace: "mcp"}, nil,
		&rest.Config{Host: "http://kubernetes.invalid"}, storage, storage, storage, gateway, system.DefaultNamespace, nil, nil, nil)
	require.NoError(t, err)
	factory := NewMCPOAuthHandlerFactory("https://obot.example", manager, storage, gateway, tokens, "", false, nil)
	user := principaltest.AsUser(&kuser.DefaultInfo{UID: "42"})
	req := vmcpComponentRequest(storage, instance.Name, component.Name)
	req.GatewayClient = gateway
	req.User = user

	// The user signed in once and received a refresh token, but the access token has expired and /token refuses with invalid_client.
	connectionTokens := tokens.ForUserAndMCP("42", connection.Name, providerURL+"/mcp", "")
	require.NoError(t, connectionTokens.SetTokenConfig(t.Context(), &oauth2.Config{
		ClientID:     "provider-client",
		ClientSecret: "provider-secret",
		Endpoint:     oauth2.Endpoint{AuthURL: providerURL + "/authorize", TokenURL: providerURL + "/token"},
	}, &oauth2.Token{
		AccessToken:  "expired-token",
		RefreshToken: "refresh-token-1",
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(-time.Hour),
	}))

	aggregate, aggregateConfig, err := manager.ServerForAction(t.Context(), instance.Name, user)
	require.NoError(t, err)
	authURL, err := factory.CheckForMCPAuth(req, aggregate, aggregateConfig, "42", instance.Name, "")
	require.NoError(t, err, "invalid_client on refresh must ask the user to sign in, not fail the vMCP")
	require.Equal(t, "https://obot.example/auth/mcp/composite/"+instance.Name, authURL)
	require.Positive(t, tokenRefreshes.Load(), "the refresh endpoint must be attempted first")
	require.Positive(t, anonymous.Load(), "the component must be reached without the expired token after invalid_client")
	require.Zero(t, withStaleToken.Load(), "the expired token must not be sent")

	// Stored token is preserved until the new sign-in succeeds (in case invalid_client was transient).
	_, stored, err := connectionTokens.GetTokenConfig(t.Context())
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Equal(t, "refresh-token-1", stored.RefreshToken)

	// Once the user signs in again, the vMCP connects cleanly.
	require.NoError(t, connectionTokens.SetTokenConfig(t.Context(), &oauth2.Config{
		ClientID:     "provider-client",
		ClientSecret: "provider-secret",
		Endpoint:     oauth2.Endpoint{AuthURL: providerURL + "/authorize", TokenURL: providerURL + "/token"},
	}, &oauth2.Token{
		AccessToken:  "fresh-token",
		RefreshToken: "refresh-token-2",
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(time.Hour),
	}))
	authURL, err = factory.CheckForMCPAuth(req, aggregate, aggregateConfig, "42", instance.Name, "")
	require.NoError(t, err)
	require.Empty(t, authURL)
}
