package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	sservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

type staticOAuthTokenStorage struct {
	config *oauth2.Config
	token  *oauth2.Token
}

type staticOAuthGlobalTokenStore struct {
	storage mcp.TokenStorage
}

func TestStaticOAuthLookupUsesCurrentReferencedCredential(t *testing.T) {
	services, err := sservices.New(sservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())
	gw := gatewayclient.New(t.Context(), db, nil, nil, nil, time.Hour, 10, 90, 90, 90, true)
	t.Cleanup(func() { require.NoError(t, gw.Close()) })
	ref := system.MCPOAuthCredentialName("source")
	for _, secret := range []string{"first-secret", "rotated-secret"} {
		require.NoError(t, gw.UpsertCredential(t.Context(), gatewaytypes.Credential{
			Context: ref,
			Name:    system.StaticOAuthCredentialName,
			Secrets: map[string]string{"CLIENT_ID": "client", "CLIENT_SECRET": secret},
		}))
		for _, handler := range []mcpOAuthHandler{
			{
				gatewayClient:     gw,
				credentialContext: ref,
			},
			{
				gatewayClient:    gw,
				catalogEntryName: "source",
			},
		} {
			id, got, err := handler.Lookup(t.Context())
			require.NoError(t, err)
			require.Equal(t, "client", id)
			require.Equal(t, secret, got)
		}
	}
}

func TestCheckForMCPAuthDistinguishesMissingStaticCredentialsFromLookupFailure(t *testing.T) {
	services, err := sservices.New(sservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())
	gw := gatewayclient.New(t.Context(), db, nil, nil, nil, time.Hour, 10, 90, 90, 90, true)
	t.Cleanup(func() { require.NoError(t, gw.Close()) })

	server := v1.MCPServer{
		Name: "ms1remote",
		Spec: v1.MCPServerSpec{Manifest: types.MCPServerManifest{
			Runtime: types.RuntimeRemote,
			RemoteConfig: &types.RemoteRuntimeConfig{
				StaticOAuthRequired: true,
			},
		}},
	}
	config := mcp.ServerConfig{
		Runtime:             types.RuntimeRemote,
		URL:                 "https://example.com/mcp",
		TunnelName:          "test-tunnel",
		MCPCatalogEntryName: "source",
	}
	factory := NewMCPOAuthHandlerFactory("", nil, nil, gw, nil, "", false, nil)
	check := func(ctx context.Context) error {
		req := api.Context{
			Request:       httptest.NewRequest(http.MethodGet, "/oauth-url", nil).WithContext(ctx),
			GatewayClient: gw,
		}
		_, err := factory.CheckForMCPAuth(req, server, config, "user", server.Name, "")
		return err
	}

	err = check(t.Context())
	var httpErr *types.ErrHTTP
	require.ErrorAs(t, err, &httpErr)
	require.Equal(t, http.StatusBadRequest, httpErr.Code)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = check(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, errors.As(err, &httpErr), "credential-store failures must not be reported as bad requests")
}

func TestNewMCPOAuthHandlerFactoryConfiguresCIMD(t *testing.T) {
	tests := []struct {
		name               string
		baseURL            string
		forceDynamicClient bool
		want               string
	}{
		{
			name:    "enabled by default for HTTPS",
			baseURL: "https://obot.example.com",
			want:    system.OAuthClientIDMetadataURL("https://obot.example.com"),
		},
		{
			name:               "disabled when dynamic registration is forced",
			baseURL:            "https://obot.example.com",
			forceDynamicClient: true,
		},
		{
			name:    "disabled for HTTP",
			baseURL: "http://obot.example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			factory := NewMCPOAuthHandlerFactory(tt.baseURL, nil, nil, nil, nil, "", tt.forceDynamicClient, nil)
			require.Equal(t, tt.want, factory.cimdDocumentURL)
		})
	}
}

func (s *staticOAuthTokenStorage) TokenSource(context.Context) (oauth2.TokenSource, error) {
	if s.config == nil || s.token == nil {
		return nil, nil
	}
	return oauth2.StaticTokenSource(s.token), nil
}

func (s *staticOAuthTokenStorage) GetTokenConfig(context.Context) (*oauth2.Config, *oauth2.Token, error) {
	return s.config, s.token, nil
}

func (*staticOAuthTokenStorage) SetTokenConfig(context.Context, *oauth2.Config, *oauth2.Token) error {
	return nil
}

func (*staticOAuthTokenStorage) RefreshTokenConfig(context.Context, *oauth2.Config, *oauth2.Token, *oauth2.Token) error {
	return nil
}

func (*staticOAuthTokenStorage) DeleteTokenConfig(context.Context) error {
	return nil
}

func (s staticOAuthGlobalTokenStore) ForUserAndMCP(string, string, string, string) mcp.TokenStorage {
	return s.storage
}

func TestStaticOAuthPendingUsesStoredAuthentication(t *testing.T) {
	storage := &staticOAuthTokenStorage{}
	factory := MCPOAuthHandlerFactory{tokenStore: staticOAuthGlobalTokenStore{storage: storage}}
	handler := &mcpOAuthHandler{userID: "user", mcpID: "server", mcpURL: "https://example.com/mcp"}
	server := v1.MCPServer{
		Spec: v1.MCPServerSpec{
			Manifest: types.MCPServerManifest{
				Runtime: types.RuntimeRemote,
				RemoteConfig: &types.RemoteRuntimeConfig{
					StaticOAuthRequired: true,
				},
			},
		},
	}

	pending, err := factory.staticOAuthPending(t.Context(), server, handler)
	require.NoError(t, err)
	require.True(t, pending)

	storage.config = &oauth2.Config{ClientID: "client"}
	storage.token = &oauth2.Token{}
	pending, err = factory.staticOAuthPending(t.Context(), server, handler)
	require.NoError(t, err)
	require.True(t, pending)

	storage.token = &oauth2.Token{AccessToken: "token"}
	pending, err = factory.staticOAuthPending(t.Context(), server, handler)
	require.NoError(t, err)
	require.False(t, pending)
}

// TestStaticOAuthPendingFollowsTheStoredToken checks that the token the user's connection would send decides whether
// the user must sign in, not Status.UserHasAuthenticated, which lags a token that is removed or expires.
func TestStaticOAuthPendingFollowsTheStoredToken(t *testing.T) {
	expired := time.Now().Add(-time.Hour)
	tests := []struct {
		name              string
		userAuthenticated bool
		token             *oauth2.Token
		pending           bool
	}{
		{
			name:              "removed after the status recorded the sign-in",
			userAuthenticated: true,
			pending:           true,
		},
		{
			name:              "expired with no refresh token, after the user signed in",
			userAuthenticated: true,
			token:             &oauth2.Token{AccessToken: "token", Expiry: expired},
			pending:           true,
		},
		{
			name:    "expired with no refresh token, before the status records the sign-in",
			token:   &oauth2.Token{AccessToken: "token", Expiry: expired},
			pending: true,
		},
		{
			name:              "expired with a refresh token",
			userAuthenticated: true,
			token:             &oauth2.Token{AccessToken: "token", RefreshToken: "refresh", Expiry: expired},
			pending:           false,
		},
		{
			name:              "not expired",
			userAuthenticated: true,
			token:             &oauth2.Token{AccessToken: "token", Expiry: time.Now().Add(time.Hour)},
			pending:           false,
		},
		{
			name:              "no expiry",
			userAuthenticated: true,
			token:             &oauth2.Token{AccessToken: "token"},
			pending:           false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage := &staticOAuthTokenStorage{}
			if tt.token != nil {
				storage.config = &oauth2.Config{ClientID: "client"}
				storage.token = tt.token
			}
			factory := MCPOAuthHandlerFactory{tokenStore: staticOAuthGlobalTokenStore{storage: storage}}
			handler := &mcpOAuthHandler{userID: "user", mcpID: "server", mcpURL: "https://example.com/mcp"}
			server := v1.MCPServer{
				Spec: v1.MCPServerSpec{
					Manifest: types.MCPServerManifest{
						Runtime: types.RuntimeRemote,
						RemoteConfig: &types.RemoteRuntimeConfig{
							StaticOAuthRequired: true,
						},
					},
				},
				Status: v1.MCPServerStatus{UserHasAuthenticated: tt.userAuthenticated},
			}

			pending, err := factory.staticOAuthPending(t.Context(), server, handler)
			require.NoError(t, err)
			require.Equal(t, tt.pending, pending)
		})
	}
}

func TestNewMCPOAuthHandlerCarriesCatalogEntry(t *testing.T) {
	factory := &MCPOAuthHandlerFactory{}

	// Tool preview servers are never written to storage, so the catalog entry name is the
	// only thing tying them back to the credentials the admin configured.
	handler := factory.newMCPOAuthHandler(nil, "user", "tool-preview-63cb5f4336ed0dcf", "https://example.com/mcp", "", "", "slack-entry")
	require.Equal(t, "slack-entry", handler.catalogEntryName)
}

func TestStaticOAuthMetadataDefaultsMissingClientRegistration(t *testing.T) {
	authorizationServer := mcp.AuthorizationServerMetadata{
		Issuer:                            "https://auth.example.com",
		AuthorizationEndpoint:             "https://auth.example.com/authorize",
		TokenEndpoint:                     "https://auth.example.com/token",
		GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
		ResponseTypesSupported:            []string{"code"},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_post"},
	}
	authorizationServerJSON, err := json.Marshal(authorizationServer)
	require.NoError(t, err)

	parsedAuthorizationServer, registration, err := staticOAuthMetadata(mcp.OAuthMetadata{
		AuthorizationServerMetadata: authorizationServerJSON,
	}, "https://obot.example.com/oauth/mcp/callback")
	require.NoError(t, err)
	require.Equal(t, authorizationServer, parsedAuthorizationServer)
	require.Equal(t, mcp.ClientRegistrationMetadata{
		RedirectURIs:            []string{"https://obot.example.com/oauth/mcp/callback"},
		TokenEndpointAuthMethod: "client_secret_post",
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		ClientName:              "Obot MCP Gateway",
	}, registration)
}

func TestStaticOAuthMetadataReportsMissingAuthorizationServer(t *testing.T) {
	_, _, err := staticOAuthMetadata(mcp.OAuthMetadata{}, "https://obot.example.com/oauth/mcp/callback")
	require.EqualError(t, err, "static OAuth is required but authorization server metadata was not found")
}
