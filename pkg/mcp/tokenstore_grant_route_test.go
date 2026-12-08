package mcp

import (
	"testing"
	"time"

	"github.com/obot-platform/obot/pkg/principal"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// TestSharedGrantRouteBinding checks that a vMCP's preconfigured OAuth grant is used only on the route it was
// authorized for: moving a component between direct access and a tunnel, or between tunnels, needs a new
// authorization, and returning to an earlier route must not revive the grant of that route (a new route gets a new
// revision, so the earlier revision is never presented again).
func TestSharedGrantRouteBinding(t *testing.T) {
	owner, mcpID := principal.PreconfiguredOAuthOwner("vmcp1test"), "vmcp1test/component"
	conf := &oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: "https://provider.example.com/token"}}
	token := &oauth2.Token{AccessToken: "access", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)}

	for _, tt := range []struct {
		name       string
		authorized string
		connection string
		usable     bool
	}{
		{
			name:       "same tunnel route",
			authorized: "route-a",
			connection: "route-a",
			usable:     true,
		},
		{
			name:       "direct route never moved",
			authorized: "",
			connection: "",
			usable:     true,
		},
		{
			name:       "direct to tunnel",
			authorized: "",
			connection: "route-a",
		},
		{
			name:       "tunnel to direct",
			authorized: "route-a",
			connection: "",
		},
		{
			name:       "tunnel to another tunnel",
			authorized: "route-a",
			connection: "route-b",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newGrantTestGateway(t)
			require.NoError(t, gateway.ReplaceMCPOAuthGrantForRoute(t.Context(), owner, mcpID, grantTestURL, tt.authorized, "grant-1", "1", conf, token))

			source, err := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, tt.connection).TokenSource(t.Context())
			if !tt.usable {
				require.ErrorIs(t, err, ErrOAuthGrantInvalid)
				return
			}
			require.NoError(t, err)
			got, err := source.Token()
			require.NoError(t, err)
			require.Equal(t, "access", got.AccessToken)
		})
	}
}

// TestSharedGrantRouteReauthorization checks that authorizing again on the new route replaces the grant of the old one:
// the old route's connections are refused, and the new route's use the new grant.
func TestSharedGrantRouteReauthorization(t *testing.T) {
	gateway := newGrantTestGateway(t)
	owner, mcpID := principal.PreconfiguredOAuthOwner("vmcp1test"), "vmcp1test/component"
	conf := &oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: "https://provider.example.com/token"}}
	store := NewGlobalTokenStore(gateway)

	require.NoError(t, gateway.ReplaceMCPOAuthGrantForRoute(t.Context(), owner, mcpID, grantTestURL, "route-a", "grant-a", "1", conf, &oauth2.Token{AccessToken: "token-a", Expiry: time.Now().Add(time.Hour)}))
	require.NoError(t, gateway.ReplaceMCPOAuthGrantForRoute(t.Context(), owner, mcpID, grantTestURL, "route-b", "grant-b", "1", conf, &oauth2.Token{AccessToken: "token-b", Expiry: time.Now().Add(time.Hour)}))

	_, err := store.ForUserAndMCP(owner, mcpID, grantTestURL, "route-a").TokenSource(t.Context())
	require.ErrorIs(t, err, ErrOAuthGrantInvalid)

	source, err := store.ForUserAndMCP(owner, mcpID, grantTestURL, "route-b").TokenSource(t.Context())
	require.NoError(t, err)
	got, err := source.Token()
	require.NoError(t, err)
	require.Equal(t, "token-b", got.AccessToken)
}

// TestSharedGrantRefreshKeepsRoute checks that a refresh stores the refreshed token for the route of the grant, so a
// grant bound to a tunnel route is not turned into an unbound one.
func TestSharedGrantRefreshKeepsRoute(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := principal.PreconfiguredOAuthOwner("vmcp1test"), "vmcp1test/component"
	require.NoError(t, gateway.ReplaceMCPOAuthGrantForRoute(t.Context(), owner, mcpID, grantTestURL, "route-a", "grant-1", "1", &oauth2.Config{
		ClientID: "client",
		Endpoint: oauth2.Endpoint{TokenURL: endpoint.server.URL, AuthStyle: oauth2.AuthStyleInParams},
	}, &oauth2.Token{AccessToken: "access-expired", RefreshToken: endpoint.current, TokenType: "Bearer", Expiry: time.Now().Add(-time.Hour)}))

	source, err := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "route-a").TokenSource(endpointContext(t))
	require.NoError(t, err)
	refreshed, err := source.Token()
	require.NoError(t, err)
	require.NotEqual(t, "access-expired", refreshed.AccessToken)

	grants, err := gateway.MCPOAuthGrantMetadata(t.Context(), []string{owner}, []string{mcpID})
	require.NoError(t, err)
	require.Len(t, grants, 1)
	require.Equal(t, "route-a", grants[0].RouteRevision)
}

// TestPairTokenRefreshIgnoresAnAccountOfAnotherRoute checks that a connection of a user's setup through an agent, left
// open while its component moved to another route and the account was authorized again there, neither uses that
// account's token nor sends its refresh token to the provider, and leaves the account stored as it is.
func TestPairTokenRefreshIgnoresAnAccountOfAnotherRoute(t *testing.T) {
	for _, tt := range []struct {
		name  string
		valid bool
	}{
		{
			name:  "token still valid",
			valid: true,
		},
		{
			name: "token expired",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newGrantTestGateway(t)
			endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
			owner, mcpID := principal.DelegatedOwner{AgentID: 7, UserID: 9}.String(), "ms1vmcpi1pair-component"
			conf := &oauth2.Config{
				ClientID: "client",
				Endpoint: oauth2.Endpoint{TokenURL: endpoint.server.URL, AuthStyle: oauth2.AuthStyleInParams},
			}
			// The connection read this account, on the route it is still open on.
			require.NoError(t, gateway.ReplaceMCPOAuthTokenForRoute(t.Context(), owner, mcpID, grantTestURL, "", "route-one", "", conf, &oauth2.Token{
				AccessToken:  "access-expired",
				RefreshToken: endpoint.current,
				TokenType:    "Bearer",
				Expiry:       time.Now().Add(-time.Hour),
			}, "", nil))
			source, err := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "route-one").TokenSource(endpointContext(t))
			require.NoError(t, err)

			// The account was then authorized again on the route the component moved to.
			expiry := time.Now().Add(-time.Hour)
			if tt.valid {
				expiry = time.Now().Add(time.Hour)
			}
			require.NoError(t, gateway.ReplaceMCPOAuthTokenForRoute(t.Context(), owner, mcpID, grantTestURL, "", "route-two", "", conf, &oauth2.Token{
				AccessToken:  "access-of-route-two",
				RefreshToken: "refresh-of-route-two",
				TokenType:    "Bearer",
				Expiry:       expiry,
			}, "", nil))

			_, err = source.Token()
			require.ErrorIs(t, err, errOAuthRouteChanged)
			require.False(t, RefusedRefresh(err), "a route change is not the provider refusing the account")
			require.Zero(t, endpoint.refreshes.Load(), "the other route's refresh token reached the provider")

			stored, err := gateway.GetMCPOAuthTokenForRoute(t.Context(), owner, mcpID, grantTestURL, "route-two")
			require.NoError(t, err)
			require.Equal(t, "access-of-route-two", stored.AccessToken)
			require.Equal(t, "refresh-of-route-two", stored.RefreshToken)
		})
	}
}
