package oauth

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	sservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
	"k8s.io/apiserver/pkg/authentication/user"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestOAuthCallbackComponentCompletion(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"token","token_type":"Bearer"}`))
	}))
	defer tokenServer.Close()
	services, err := sservices.New(sservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())
	client := gatewayclient.New(t.Context(), db, nil, nil, nil, time.Hour, 10, 90, 90, 90, true)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	state := newStateManager(client, fixedTokenClient(tokenServer.Client()))
	h := handler{oauthChecker: &MCPOAuthHandlerFactory{stateMgr: state}}
	for _, tt := range []struct {
		name         string
		spec         v1.MCPServerSpec
		instanceSpec *v1.MCPServerInstanceSpec
		want         string
	}{
		{
			name: "shared vmcp",
			spec: v1.MCPServerSpec{VMCPID: "vmcp1shared"},
			want: "/auth/oauth/complete",
		},
		{
			name: "dedicated vmcp",
			spec: v1.MCPServerSpec{VMCPInstanceID: "vmcpi1dedicated"},
			want: "/auth/oauth/complete",
		},
		{
			name: "legacy composite",
			spec: v1.MCPServerSpec{CompositeName: "ms1composite"},
			want: "/auth/oauth/complete",
		},
		{
			name:         "shared vmcp connection",
			spec:         v1.MCPServerSpec{VMCPID: "vmcp1shared"},
			instanceSpec: &v1.MCPServerInstanceSpec{VMCPInstanceID: "vmcpi1selected"},
			want:         "/auth/oauth/complete",
		},
		{
			name:         "legacy composite connection",
			instanceSpec: &v1.MCPServerInstanceSpec{CompositeName: "ms1composite"},
			want:         "/auth/oauth/complete",
		},
		{
			name:         "standalone connection",
			instanceSpec: &v1.MCPServerInstanceSpec{},
			want:         oauthCompletionURL("oar1request"),
		},
		{
			name: "standalone",
			want: oauthCompletionURL("oar1request"),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := &v1.MCPServer{Name: "ms1component", Namespace: system.DefaultNamespace, Spec: tt.spec}
			authRequest := &v1.OAuthAuthRequest{Name: "oar1request", Namespace: system.DefaultNamespace, Spec: v1.OAuthAuthRequestSpec{RedirectURI: "https://client.example/callback"}}
			storage := clientfake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(server, authRequest).Build()
			mcpID := server.Name
			if tt.instanceSpec != nil {
				connection := &v1.MCPServerInstance{
					Name:      "msi1connection",
					Namespace: system.DefaultNamespace,
					Spec:      *tt.instanceSpec,
				}
				connection.Spec.MCPServerName = server.Name
				connection.Spec.UserID = "1"
				require.NoError(t, storage.Create(t.Context(), connection))
				mcpID = connection.Name
			}
			require.NoError(t, state.store(t.Context(), "1", "1", mcpID, "https://upstream.example/mcp", "", authRequest.Name, "state", "verifier", "", &oauth2.Config{
				ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: tokenServer.URL, AuthStyle: oauth2.AuthStyleInParams},
			}))
			response := httptest.NewRecorder()
			require.NoError(t, h.oauthCallback(api.Context{
				Request:        httptest.NewRequest(http.MethodGet, "/oauth/mcp/callback?state=state&code=code", nil),
				ResponseWriter: response,
				Storage:        storage,
				User:           &user.DefaultInfo{UID: "1", Name: "user", Groups: []string{types.GroupAuthenticated}},
			}))
			require.Equal(t, http.StatusFound, response.Code)
			require.Equal(t, tt.want, response.Header().Get("Location"))
		})
	}
}

func TestStateManagerExchangesAuthorizationCodeWithStoredResource(t *testing.T) {
	const (
		resourceURL = "https://resource.example.com/mcp"
		mcpURL      = "https://connection.example.com/mcp"
		redirectURL = "https://obot.example.com/oauth/mcp/callback"
		clientID    = "dynamic-client"
		verifier    = "pkce-verifier"
	)

	tokenRequest := make(chan url.Values, 1)
	tokenServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if err := req.ParseForm(); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		tokenRequest <- req.Form
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"access_token":"access-token","token_type":"Bearer"}`))
	}))
	defer tokenServer.Close()

	services, err := sservices.New(sservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())

	gatewayClient := gatewayclient.New(t.Context(), db, nil, nil, nil, time.Hour, 10, 90, 90, 90, true)
	t.Cleanup(func() { require.NoError(t, gatewayClient.Close()) })
	stateManager := newStateManager(gatewayClient, fixedTokenClient(tokenServer.Client()))
	conf := &oauth2.Config{
		ClientID:    clientID,
		RedirectURL: redirectURL,
		Endpoint: oauth2.Endpoint{
			AuthURL:   "https://auth.example.com/authorize",
			TokenURL:  tokenServer.URL,
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}

	require.NoError(t, stateManager.store(t.Context(), "user", "user", "mcp", mcpURL, "", "request", "state", verifier, resourceURL, conf))
	_, _, err = stateManager.createToken(t.Context(), "state", "authorization-code", "", "")
	require.NoError(t, err)

	form := <-tokenRequest
	require.Equal(t, resourceURL, form.Get("resource"))
	require.Equal(t, clientID, form.Get("client_id"))
	require.Equal(t, redirectURL, form.Get("redirect_uri"))
	require.Equal(t, verifier, form.Get("code_verifier"))

	conf.Endpoint.AuthURL = "https://login.microsoftonline.com/tenant/oauth2/v2.0/authorize"
	require.NoError(t, stateManager.store(t.Context(), "user", "user", "mcp", mcpURL, "", "request", "entra-state", verifier, resourceURL, conf))
	_, _, err = stateManager.createToken(t.Context(), "entra-state", "authorization-code", "", "")
	require.NoError(t, err)
	require.Empty(t, (<-tokenRequest).Get("resource"))
}

func fixedTokenClient(client *http.Client) tokenClientFunc {
	return func(string) (*http.Client, error) {
		return client, nil
	}
}

func TestOAuthCallbackExchangeUsesStoredTunnel(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"access_token":"access-token","token_type":"Bearer"}`))
	}))
	defer tokenServer.Close()

	services, err := sservices.New(sservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())
	gatewayClient := gatewayclient.New(t.Context(), db, nil, nil, nil, time.Hour, 10, 90, 90, 90, true)
	t.Cleanup(func() { require.NoError(t, gatewayClient.Close()) })

	var tunnels []string
	stateManager := newStateManager(gatewayClient, func(tunnelName string) (*http.Client, error) {
		tunnels = append(tunnels, tunnelName)
		return tokenServer.Client(), nil
	})
	conf := &oauth2.Config{
		ClientID: "client",
		Endpoint: oauth2.Endpoint{TokenURL: tokenServer.URL, AuthStyle: oauth2.AuthStyleInParams},
	}

	require.NoError(t, stateManager.store(t.Context(), "user", "user", "tunneled", "https://private.example/mcp", "private-tunnel", "request", "tunneled-state", "verifier", "", conf))
	_, _, err = stateManager.createToken(t.Context(), "tunneled-state", "authorization-code", "", "")
	require.NoError(t, err)

	require.NoError(t, stateManager.store(t.Context(), "user", "user", "direct", "https://public.example/mcp", "", "request", "direct-state", "verifier", "", conf))
	_, _, err = stateManager.createToken(t.Context(), "direct-state", "authorization-code", "", "")
	require.NoError(t, err)

	require.Equal(t, []string{"private-tunnel", ""}, tunnels)
}

func TestStateManagerRejectsOverlappingScopeReplacement(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"` + r.Form.Get("code") + `","token_type":"Bearer"}`))
	}))
	defer tokenServer.Close()

	gateway := vmcpConsentGateway(t)
	state := newStateManager(gateway, fixedTokenClient(tokenServer.Client()))
	conf := &oauth2.Config{
		ClientID: "client",
		Endpoint: oauth2.Endpoint{
			AuthURL:   "https://provider.test/authorize",
			TokenURL:  tokenServer.URL,
			AuthStyle: oauth2.AuthStyleInParams,
		},
		Scopes: []string{"read"},
	}

	// Both browser flows start before either callback stores its new grant.
	require.NoError(t, state.store(t.Context(), "user", "user", "mcp", "https://provider.test/mcp", "", "first-request", "first-state", "verifier", "", conf))
	conf.Scopes = []string{"write"}
	require.NoError(t, state.store(t.Context(), "user", "user", "mcp", "https://provider.test/mcp", "", "second-request", "second-state", "verifier", "", conf))

	_, _, err := state.createToken(t.Context(), "first-state", "first-token", "", "")
	require.NoError(t, err)
	requestID, mcpID, err := state.createToken(t.Context(), "second-state", "second-token", "", "")
	require.ErrorContains(t, err, "start a new authorization")
	require.Equal(t, "second-request", requestID)
	require.Equal(t, "mcp", mcpID)

	stored, err := gateway.GetMCPOAuthToken(t.Context(), "user", "mcp", "https://provider.test/mcp")
	require.NoError(t, err)
	require.Equal(t, "first-token", stored.AccessToken)
	require.Equal(t, "read", stored.Scopes)

	conf.Scopes = []string{"write", "read"}
	require.NoError(t, state.store(t.Context(), "user", "user", "mcp", "https://provider.test/mcp", "", "retry-request", "retry-state", "verifier", "", conf))
	_, _, err = state.createToken(t.Context(), "retry-state", "retry-token", "", "")
	require.NoError(t, err)

	stored, err = gateway.GetMCPOAuthToken(t.Context(), "user", "mcp", "https://provider.test/mcp")
	require.NoError(t, err)
	require.Equal(t, "retry-token", stored.AccessToken)
	require.Equal(t, "write read", stored.Scopes)
}

func TestOAuthCallbackRejectsSupersededRoute(t *testing.T) {
	ctx := t.Context()
	const (
		serverName = "ms1route-test"
		upstream   = "https://provider.test/mcp"
	)
	server := &v1.MCPServer{
		Name:      serverName,
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerSpec{
			OAuthRouteRevision: "route-one",
			Manifest: types.MCPServerManifest{
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteRuntimeConfig{URL: upstream, TunnelName: "mt1office"},
			},
		},
	}
	storage := clientfake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(server).Build()
	gateway := vmcpConsentGateway(t)
	factory := &MCPOAuthHandlerFactory{client: storage}
	var exchanges int
	var nextRoute string
	conf := &oauth2.Config{
		ClientID: "client",
		Endpoint: oauth2.Endpoint{TokenURL: "https://provider.test/token", AuthStyle: oauth2.AuthStyleInParams},
	}
	tokenClient := &http.Client{Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		exchanges++
		if nextRoute != "" {
			server.Spec.OAuthRouteRevision = nextRoute
			if err := storage.Update(ctx, server); err != nil {
				return nil, err
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"access_token":"token","token_type":"Bearer"}`)),
		}, nil
	})}
	state := newStateManager(gateway, fixedTokenClient(tokenClient))
	state.validateRoute = factory.validatePendingRoute
	store := func(key, revision string) {
		t.Helper()
		require.NoError(t, state.storeForRoute(ctx, "user", "user", serverName, upstream, "mt1office", revision, "request", key, "verifier", "", conf))
	}

	store("legacy", "")
	_, _, err := state.createToken(ctx, "legacy", "code", "", "")
	require.ErrorContains(t, err, "upstream OAuth route changed")
	require.Zero(t, exchanges)

	store("old", "route-one")
	_, _, err = state.createToken(ctx, "old", "code", "", "")
	require.NoError(t, err)
	grant, err := gateway.GetMCPOAuthTokenForRoute(ctx, "user", serverName, upstream, "route-one")
	require.NoError(t, err)
	require.Equal(t, "token", grant.AccessToken)
	_, err = gateway.GetMCPOAuthTokenForRoute(ctx, "user", serverName, upstream, "route-two")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	store("in-flight", "route-one")
	nextRoute = "route-two"
	_, _, err = state.createToken(ctx, "in-flight", "code", "", "")
	require.ErrorContains(t, err, "upstream OAuth route changed")
	require.Equal(t, 2, exchanges)

	nextRoute = ""
	store("fresh", "route-two")
	_, _, err = state.createToken(ctx, "fresh", "code", "", "")
	require.NoError(t, err)
	require.ErrorContains(t, gateway.ReplaceMCPOAuthTokenForRoute(ctx, "user", serverName, upstream, "", "route-one", grant.GrantID, conf, &oauth2.Token{AccessToken: "old"}, "", nil), "route grant changed")
	current, err := gateway.GetMCPOAuthTokenForRoute(ctx, "user", serverName, upstream, "route-two")
	require.NoError(t, err)
	require.Equal(t, "token", current.AccessToken)
}

// TestChallengeUnmetUsesTheRouteOfTheChallenge checks that a token authorized for another route of a component does not
// meet a requirement issued for the route the component uses now, even when it differs from the one held when the
// challenge was issued.
func TestChallengeUnmetUsesTheRouteOfTheChallenge(t *testing.T) {
	gateway := vmcpConsentGateway(t)
	const (
		connectID = "ms1route-test"
		upstream  = "https://provider.test/mcp"
	)
	conf := &oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: "https://provider.test/token"}}
	require.NoError(t, gateway.ReplaceMCPOAuthTokenForRoute(t.Context(), "user", connectID, upstream, "", "route-one", "", conf, &oauth2.Token{AccessToken: "authorized-for-route-one"}, "", nil))

	req := api.Context{Request: httptest.NewRequest(http.MethodGet, "/", nil), GatewayClient: gateway}
	challenge := func(revision string) gatewaytypes.MCPOAuthChallenge {
		return gatewaytypes.MCPOAuthChallenge{Requirements: []v1.UpstreamOAuthRequirement{{ConnectID: connectID, URL: upstream, RouteRevision: revision}}}
	}

	unmet, err := challengeUnmet(req, challenge("route-two"), "user")
	require.NoError(t, err)
	require.True(t, unmet, "a token of another route met the requirement")

	unmet, err = challengeUnmet(req, challenge("route-one"), "user")
	require.NoError(t, err)
	require.False(t, unmet, "a token of the requirement's route did not meet it")
}
