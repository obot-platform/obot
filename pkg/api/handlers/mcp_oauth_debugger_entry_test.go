package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

func newOAuthDebuggerTestEntry(name string, scope oauthDebuggerRouteScope, remoteConfig types.RemoteCatalogConfig) *v1.MCPServerCatalogEntry {
	return &v1.MCPServerCatalogEntry{
		Name:      name,
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName:       scope.catalogID,
			PowerUserWorkspaceID: scope.workspaceID,
			Manifest: types.MCPServerCatalogEntryManifest{
				Name:         name,
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &remoteConfig,
			},
		},
	}
}

func (h oauthDebuggerRequestHarness) doEntry(t *testing.T, handler func(*MCPHandler, api.Context) error, userID, entryID string, scope oauthDebuggerRouteScope, body types.OAuthDebuggerEntryRequest) (*httptest.ResponseRecorder, error) {
	t.Helper()
	return h.doAt(t, handler, userID, "entry_id", entryID, scope, body)
}

func registerOAuthDebuggerEntryClient(t *testing.T, h oauthDebuggerRequestHarness, entryID string, scope oauthDebuggerRouteScope, body types.OAuthDebuggerEntryRequest) (string, types.OAuthClient, *httptest.ResponseRecorder) {
	t.Helper()
	recorder, err := h.doEntry(t, (*MCPHandler).RegisterOAuthDebuggerEntryClient, oauthDebuggerTestUserID, entryID, scope, body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, recorder.Code)

	var registered struct {
		State  string            `json:"state"`
		Client types.OAuthClient `json:"client"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &registered))
	require.NotEmpty(t, registered.State)
	return registered.State, registered.Client, recorder
}

func TestOAuthDebuggerEntryFlow(t *testing.T) {
	for _, tt := range []struct {
		name  string
		scope oauthDebuggerRouteScope
	}{
		{
			name: "catalog",
			scope: oauthDebuggerRouteScope{
				catalogID: system.DefaultCatalog,
			},
		},
		{
			name: "workspace",
			scope: oauthDebuggerRouteScope{
				workspaceID: "workspace1",
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			authServer := newOAuthDebuggerAuthServer(t)
			deploymentAuthServer := newOAuthDebuggerAuthServer(t)
			entry := newOAuthDebuggerTestEntry("entry1", tt.scope, types.RemoteCatalogConfig{
				Hostname: "127.0.0.1",
			})
			// Someone else's deployment of the entry, at another URL, must play no part.
			deployment := newOAuthDebuggerTestServer(t, "ms1deployment", oauthDebuggerRouteScope{}, deploymentAuthServer)
			deployment.Spec.MCPServerCatalogEntryName = entry.Name
			deployment.Spec.UserID = "other-user"
			h := newOAuthDebuggerRequestHarness(t, entry, deployment)
			body := types.OAuthDebuggerEntryRequest{URL: authServer.URL + "/mcp"}

			recorder, err := h.doEntry(t, (*MCPHandler).DiscoverOAuthDebuggerEntryMetadata, oauthDebuggerTestUserID, entry.Name, tt.scope, body)
			require.NoError(t, err)
			var metadata types.OAuthMetadata
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &metadata))
			assert.Equal(t, authServer.URL+"/.well-known/oauth-authorization-server", metadata.AuthorizationServerURL)
			assert.Contains(t, string(metadata.AuthorizationServerMetadata), authServer.URL+"/token")

			state, client, _ := registerOAuthDebuggerEntryClient(t, h, entry.Name, tt.scope, body)
			assert.Equal(t, "debugger-client", client.ClientID)
			assert.EqualValues(t, 1, authServer.registrations.Load())
			assert.Zero(t, deploymentAuthServer.registrations.Load())

			pendingState, err := h.gatewayClient.GetMCPOAuthPendingState(t.Context(), state)
			require.NoError(t, err)
			assert.Equal(t, oauthDebuggerTestUserID, pendingState.UserID)
			assert.True(t, strings.HasPrefix(pendingState.MCPID, "oauth-debugger-"), pendingState.MCPID)
			assert.Equal(t, authServer.URL+"/mcp", pendingState.URL)
			assert.Equal(t, OAuthDebuggerPendingStateMarker, pendingState.OAuthAuthRequestID)

			body.State = state
			recorder, err = h.doEntry(t, (*MCPHandler).GetOAuthDebuggerEntryAuthorizationURL, oauthDebuggerTestUserID, entry.Name, tt.scope, body)
			require.NoError(t, err)
			var authorization types.OAuthDebuggerAuthorizationURL
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &authorization))
			authorizationURL, err := url.Parse(authorization.OAuthURL)
			require.NoError(t, err)
			assert.Equal(t, authServer.URL+"/authorize", authorizationURL.Scheme+"://"+authorizationURL.Host+authorizationURL.Path)
			assert.Equal(t, state, authorizationURL.Query().Get("state"))

			body.Code = "authorization-code"
			recorder, err = h.doEntry(t, (*MCPHandler).ExchangeOAuthDebuggerEntryToken, oauthDebuggerTestUserID, entry.Name, tt.scope, body)
			require.NoError(t, err)
			var token types.OAuthToken
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &token))
			assert.Equal(t, "acces...", token.AccessToken)
			assert.Equal(t, pendingState.Verifier, authServer.lastTokenForm(t).Get("code_verifier"))

			// The token is not stored for a temporary instance.
			_, err = h.gatewayClient.GetMCPOAuthToken(t.Context(), oauthDebuggerTestUserID, pendingState.MCPID, authServer.URL+"/mcp", "")
			assert.Error(t, err)

			_, err = h.gatewayClient.GetMCPOAuthPendingState(t.Context(), state)
			assert.Error(t, err, "pending state should be deleted after the token exchange")

			_, err = h.doEntry(t, (*MCPHandler).ExchangeOAuthDebuggerEntryToken, oauthDebuggerTestUserID, entry.Name, tt.scope, body)
			assertOAuthDebuggerNotFound(t, err)
		})
	}
}

func TestOAuthDebuggerEntryStaticClient(t *testing.T) {
	authServer := newOAuthDebuggerAuthServer(t)
	// Static OAuth entries are assumed to need OAuth even if initialize succeeds.
	authServer.withoutOAuth.Store(true)
	scope := oauthDebuggerRouteScope{
		catalogID: system.DefaultCatalog,
	}
	entry := newOAuthDebuggerTestEntry("entry1", scope, types.RemoteCatalogConfig{
		FixedURL:            authServer.URL + "/mcp",
		StaticOAuthRequired: true,
	})
	h := newOAuthDebuggerRequestHarness(t, entry)
	require.NoError(t, h.gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: system.MCPOAuthCredentialName(entry.Name),
		Name:    system.StaticOAuthCredentialName,
		Secrets: map[string]string{"CLIENT_ID": "static-client", "CLIENT_SECRET": "static-secret"},
	}))

	state, client, recorder := registerOAuthDebuggerEntryClient(t, h, entry.Name, scope, types.OAuthDebuggerEntryRequest{})
	assert.True(t, client.Static)
	assert.Equal(t, "static-client", client.ClientID)
	assert.NotContains(t, recorder.Body.String(), "static-secret")
	assert.NotContains(t, recorder.Body.String(), "client_secret")
	assert.Zero(t, authServer.registrations.Load())

	_, err := h.doEntry(t, (*MCPHandler).ExchangeOAuthDebuggerEntryToken, oauthDebuggerTestUserID, entry.Name, scope, types.OAuthDebuggerEntryRequest{
		State: state,
		Code:  "authorization-code",
	})
	require.NoError(t, err)
	tokenForm := authServer.lastTokenForm(t)
	assert.Equal(t, "static-client", tokenForm.Get("client_id"))
	assert.Equal(t, "static-secret", tokenForm.Get("client_secret"))
}

func TestOAuthDebuggerEntryDiscoveryOutcomes(t *testing.T) {
	scope := oauthDebuggerRouteScope{
		catalogID: system.DefaultCatalog,
	}

	t.Run("no OAuth", func(t *testing.T) {
		authServer := newOAuthDebuggerAuthServer(t)
		authServer.withoutOAuth.Store(true)
		entry := newOAuthDebuggerTestEntry("entry1", scope, types.RemoteCatalogConfig{FixedURL: authServer.URL + "/mcp"})
		h := newOAuthDebuggerRequestHarness(t, entry)

		recorder, err := h.doEntry(t, (*MCPHandler).DiscoverOAuthDebuggerEntryMetadata, oauthDebuggerTestUserID, entry.Name, scope, types.OAuthDebuggerEntryRequest{})
		require.NoError(t, err)
		var metadata types.OAuthMetadata
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &metadata))
		assert.Empty(t, metadata.AuthorizationServerMetadata)

		_, err = h.doEntry(t, (*MCPHandler).RegisterOAuthDebuggerEntryClient, oauthDebuggerTestUserID, entry.Name, scope, types.OAuthDebuggerEntryRequest{})
		assertOAuthDebuggerBadRequest(t, err, "does not use OAuth")
	})

	t.Run("discovery error", func(t *testing.T) {
		authServer := newOAuthDebuggerAuthServer(t)
		authServer.invalidResourceMetadata.Store(true)
		entry := newOAuthDebuggerTestEntry("entry1", scope, types.RemoteCatalogConfig{FixedURL: authServer.URL + "/mcp"})
		h := newOAuthDebuggerRequestHarness(t, entry)

		for name, handler := range map[string]func(*MCPHandler, api.Context) error{
			"metadata": (*MCPHandler).DiscoverOAuthDebuggerEntryMetadata,
			"client":   (*MCPHandler).RegisterOAuthDebuggerEntryClient,
		} {
			t.Run(name, func(t *testing.T) {
				_, err := h.doEntry(t, handler, oauthDebuggerTestUserID, entry.Name, scope, types.OAuthDebuggerEntryRequest{})
				assertOAuthDebuggerBadRequest(t, err, "failed to discover OAuth metadata")
			})
		}
		assert.Zero(t, authServer.registrations.Load())
	})
}

func TestOAuthDebuggerEntryValidatesConfiguration(t *testing.T) {
	authServer := newOAuthDebuggerAuthServer(t)
	scope := oauthDebuggerRouteScope{
		catalogID: system.DefaultCatalog,
	}
	entry := newOAuthDebuggerTestEntry("entry1", scope, types.RemoteCatalogConfig{
		Hostname: "127.0.0.1",
	})
	entry.Spec.Manifest.Config = []types.MCPConfig{
		{
			Name:     "API key",
			Key:      "X-API-Key",
			Required: true,
			Usage:    types.Header,
		},
	}
	h := newOAuthDebuggerRequestHarness(t, entry)
	valid := types.OAuthDebuggerEntryRequest{
		Config: map[string]string{"X-API-Key": "placeholder"},
		URL:    authServer.URL + "/mcp",
	}
	state, _, _ := registerOAuthDebuggerEntryClient(t, h, entry.Name, scope, valid)

	for _, tt := range []struct {
		name string
		body types.OAuthDebuggerEntryRequest
	}{
		{
			name: "missing required header",
			body: types.OAuthDebuggerEntryRequest{
				URL: authServer.URL + "/mcp",
			},
		},
		{
			name: "hostname mismatch",
			body: types.OAuthDebuggerEntryRequest{
				Config: valid.Config,
				URL:    "http://example.com/mcp",
			},
		},
	} {
		for name, handler := range map[string]func(*MCPHandler, api.Context) error{
			"metadata": (*MCPHandler).DiscoverOAuthDebuggerEntryMetadata,
			"client":   (*MCPHandler).RegisterOAuthDebuggerEntryClient,
			"token":    (*MCPHandler).ExchangeOAuthDebuggerEntryToken,
		} {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				body := tt.body
				body.State = state
				body.Code = "authorization-code"
				_, err := h.doEntry(t, handler, oauthDebuggerTestUserID, entry.Name, scope, body)
				assertOAuthDebuggerBadRequest(t, err, "failed to create temporary server and config")
			})
		}
	}
	assert.EqualValues(t, 1, authServer.registrations.Load())
}

func TestOAuthDebuggerEntryRejectsStateFromAnotherBinding(t *testing.T) {
	authServer := newOAuthDebuggerAuthServer(t)
	otherAuthServer := newOAuthDebuggerAuthServer(t)
	scope := oauthDebuggerRouteScope{
		catalogID: system.DefaultCatalog,
	}
	entry := newOAuthDebuggerTestEntry("entry1", scope, types.RemoteCatalogConfig{
		Hostname: "127.0.0.1",
	})
	otherEntry := newOAuthDebuggerTestEntry("entry2", scope, types.RemoteCatalogConfig{
		Hostname: "127.0.0.1",
	})
	server := newOAuthDebuggerTestServer(t, "ms1debugger", scope, authServer)
	h := newOAuthDebuggerRequestHarness(t, entry, otherEntry, server)
	body := types.OAuthDebuggerEntryRequest{URL: authServer.URL + "/mcp"}
	state, _, _ := registerOAuthDebuggerEntryClient(t, h, entry.Name, scope, body)
	body.State = state
	body.Code = "authorization-code"

	for _, tt := range []struct {
		name    string
		userID  string
		entryID string
		url     string
	}{
		{
			name:    "other user",
			userID:  "other-user",
			entryID: entry.Name,
			url:     body.URL,
		},
		{
			name:    "other entry",
			userID:  oauthDebuggerTestUserID,
			entryID: otherEntry.Name,
			url:     body.URL,
		},
		{
			name:    "changed URL",
			userID:  oauthDebuggerTestUserID,
			entryID: entry.Name,
			url:     otherAuthServer.URL + "/mcp",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := body
			b.URL = tt.url
			_, err := h.doEntry(t, (*MCPHandler).ExchangeOAuthDebuggerEntryToken, tt.userID, tt.entryID, scope, b)
			assertOAuthDebuggerNotFound(t, err)
		})
	}

	t.Run("server route", func(t *testing.T) {
		_, err := h.do(t, (*MCPHandler).ExchangeOAuthDebuggerToken, oauthDebuggerTestUserID, server.Name, scope, types.OAuthDebuggerTokenRequest{
			Code:  "authorization-code",
			State: state,
		})
		assertOAuthDebuggerNotFound(t, err)
	})

	t.Run("state from a server route", func(t *testing.T) {
		recorder, err := h.do(t, (*MCPHandler).RegisterOAuthDebuggerClient, oauthDebuggerTestUserID, server.Name, scope, nil)
		require.NoError(t, err)
		var registered struct {
			State string `json:"state"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &registered))

		b := body
		b.State = registered.State
		_, err = h.doEntry(t, (*MCPHandler).ExchangeOAuthDebuggerEntryToken, oauthDebuggerTestUserID, entry.Name, scope, b)
		assertOAuthDebuggerNotFound(t, err)
	})

	// The rejected attempts must not consume the state for the rightful owner.
	_, err := h.gatewayClient.GetMCPOAuthPendingState(t.Context(), state)
	require.NoError(t, err)
	assert.Empty(t, authServer.tokenForms)
	assert.Empty(t, otherAuthServer.tokenForms)
}

func TestOAuthDebuggerEntryRouteScope(t *testing.T) {
	authServer := newOAuthDebuggerAuthServer(t)
	catalogScope := oauthDebuggerRouteScope{
		catalogID: system.DefaultCatalog,
	}
	workspaceScope := oauthDebuggerRouteScope{
		workspaceID: "workspace1",
	}
	catalogEntry := newOAuthDebuggerTestEntry("entry1", catalogScope, types.RemoteCatalogConfig{FixedURL: authServer.URL + "/mcp"})
	workspaceEntry := newOAuthDebuggerTestEntry("entry2", workspaceScope, types.RemoteCatalogConfig{FixedURL: authServer.URL + "/mcp"})
	otherWorkspaceEntry := newOAuthDebuggerTestEntry("entry3", oauthDebuggerRouteScope{workspaceID: "workspace2"}, types.RemoteCatalogConfig{FixedURL: authServer.URL + "/mcp"})
	containerizedEntry := newOAuthDebuggerTestEntry("entry4", catalogScope, types.RemoteCatalogConfig{})
	containerizedEntry.Spec.Manifest.Runtime = types.RuntimeContainerized
	containerizedEntry.Spec.Manifest.RemoteConfig = nil
	h := newOAuthDebuggerRequestHarness(t, catalogEntry, workspaceEntry, otherWorkspaceEntry, containerizedEntry)

	for _, tt := range []struct {
		name    string
		entryID string
		scope   oauthDebuggerRouteScope
	}{
		{
			name:    "catalog entry on a workspace route",
			entryID: catalogEntry.Name,
			scope:   workspaceScope,
		},
		{
			name:    "workspace entry on a catalog route",
			entryID: workspaceEntry.Name,
			scope:   catalogScope,
		},
		{
			name:    "entry of another workspace",
			entryID: otherWorkspaceEntry.Name,
			scope:   workspaceScope,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := h.doEntry(t, (*MCPHandler).DiscoverOAuthDebuggerEntryMetadata, oauthDebuggerTestUserID, tt.entryID, tt.scope, types.OAuthDebuggerEntryRequest{})
			assertOAuthDebuggerNotFound(t, err)
		})
	}

	t.Run("non-remote entry", func(t *testing.T) {
		_, err := h.doEntry(t, (*MCPHandler).DiscoverOAuthDebuggerEntryMetadata, oauthDebuggerTestUserID, containerizedEntry.Name, catalogScope, types.OAuthDebuggerEntryRequest{})
		assertOAuthDebuggerBadRequest(t, err, "only supports remote MCP servers")
	})
}

func assertOAuthDebuggerBadRequest(t *testing.T, err error, message string) {
	t.Helper()
	var httpErr *types.ErrHTTP
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusBadRequest, httpErr.Code)
	assert.Contains(t, httpErr.Message, message)
}

// TestOAuthDebuggerEntryUsesTunnelAssignment checks that the debugger runs on the route tool previews and vMCPs deploy,
// which includes a Git entry's approved tunnel assignment, and refuses an assignment the tunnel no longer allows.
func TestOAuthDebuggerEntryUsesTunnelAssignment(t *testing.T) {
	for _, tt := range []struct {
		name       string
		fixedURL   string
		wantTunnel string
		wantStatus int
	}{
		{
			name:       "allowed assignment",
			fixedURL:   "https://1.1.1.1/mcp",
			wantTunnel: "mt1office",
		},
		{
			name:       "invalid assignment",
			fixedURL:   "https://2.2.2.2/mcp",
			wantStatus: http.StatusBadRequest,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			storage := newTunnelAssignmentStorage(t, tt.fixedURL)
			var objects []kclient.Object
			var entries v1.MCPServerCatalogEntryList
			require.NoError(t, storage.List(t.Context(), &entries))
			for i := range entries.Items {
				objects = append(objects, &entries.Items[i])
			}
			var catalog v1.MCPCatalog
			require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: "catalog"}, &catalog))
			var tunnel v1.MCPTunnel
			require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: "mt1office"}, &tunnel))
			objects = append(objects, &catalog, &tunnel)
			h := newOAuthDebuggerRequestHarness(t, objects...)

			var gotTunnel string
			_, err := h.doEntry(t, func(m *MCPHandler, req api.Context) error {
				_, serverConfig, _, err := m.oauthDebuggerEntry(req)
				gotTunnel = serverConfig.TunnelName
				return err
			}, oauthDebuggerTestUserID, "entry0", oauthDebuggerRouteScope{catalogID: "catalog"}, types.OAuthDebuggerEntryRequest{})

			if tt.wantStatus != 0 {
				httpErr, ok := errors.AsType[*types.ErrHTTP](err)
				require.True(t, ok, "error = %v", err)
				require.Equal(t, tt.wantStatus, httpErr.Code)
				require.Contains(t, httpErr.Message, "tunnel assignment")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantTunnel, gotTunnel)
		})
	}
}
