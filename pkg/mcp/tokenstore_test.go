package mcp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/obot-platform/obot/pkg/principal"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// TestUserTokenSourceWithoutRefreshToken checks that a user's token that expired with no refresh token gives no token
// source and is removed, as if the user had never signed in, so that requests reach the server and its 401 asks the
// user to sign in again.
// A token source would fail every request before it is sent ("token expired and refresh token is not set").
func TestUserTokenSourceWithoutRefreshToken(t *testing.T) {
	tests := []struct {
		name         string
		refreshToken string
		expiry       time.Time
		wantSource   bool
		wantToken    string
	}{
		{
			name:       "expired without refresh token",
			expiry:     time.Now().Add(-time.Hour),
			wantSource: false,
		},
		{
			name:       "valid without refresh token",
			expiry:     time.Now().Add(time.Hour),
			wantSource: true,
			wantToken:  "access-stored",
		},
		{
			name:       "no expiry without refresh token",
			wantSource: true,
			wantToken:  "access-stored",
		},
		{
			name:         "expired with refresh token",
			refreshToken: "refresh-initial",
			expiry:       time.Now().Add(-time.Hour),
			wantSource:   true,
			wantToken:    "access-b",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gateway := newGrantTestGateway(t)
			endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
			store := NewGlobalTokenStore(gateway).ForUserAndMCP("42", "msi1component", grantTestURL, "")
			require.NoError(t, store.SetTokenConfig(t.Context(), &oauth2.Config{
				ClientID: "client",
				Endpoint: oauth2.Endpoint{TokenURL: endpoint.server.URL, AuthStyle: oauth2.AuthStyleInParams},
			}, &oauth2.Token{
				AccessToken:  "access-stored",
				RefreshToken: test.refreshToken,
				TokenType:    "Bearer",
				Expiry:       test.expiry,
			}))

			source, err := store.TokenSource(endpointContext(t))
			require.NoError(t, err)
			_, stored, err := store.GetTokenConfig(t.Context())
			require.NoError(t, err)
			if !test.wantSource {
				require.Nil(t, source)
				require.Nil(t, stored, "a token that can no longer be used was kept")
				return
			}
			require.NotNil(t, stored)
			require.NotNil(t, source)
			token, err := source.Token()
			require.NoError(t, err)
			require.Equal(t, test.wantToken, token.AccessToken)
		})
	}
}

// TestForgetUnrefreshableTokenKeepsANewSignIn checks that removing a token that expired with no refresh token keeps a
// token the user stored by signing in again after it was read.
func TestForgetUnrefreshableTokenKeepsANewSignIn(t *testing.T) {
	gateway := newGrantTestGateway(t)
	store := NewGlobalTokenStore(gateway).ForUserAndMCP("42", "msi1component", grantTestURL, "")
	config := &oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: "https://provider.test/token"}}
	require.NoError(t, store.SetTokenConfig(t.Context(), config, &oauth2.Token{
		AccessToken: "access-expired",
		TokenType:   "Bearer",
		Expiry:      time.Now().Add(-time.Hour),
	}))
	_, expired, err := store.GetTokenConfig(t.Context())
	require.NoError(t, err)

	require.NoError(t, store.SetTokenConfig(t.Context(), config, &oauth2.Token{
		AccessToken: "access-new",
		TokenType:   "Bearer",
		Expiry:      time.Now().Add(time.Hour),
	}))
	store.(*tokenStore).forgetUnrefreshableToken(t.Context(), expired)

	_, stored, err := store.GetTokenConfig(t.Context())
	require.NoError(t, err)
	require.NotNil(t, stored, "the new sign-in was removed")
	require.Equal(t, "access-new", stored.AccessToken)
}

// TestPairTokenWithoutRefreshTokenIsRefused checks that an account a user connected through an agent, whose token
// expired with no refresh token, is refused as a refresh the provider refuses is, so that the agent is told to ask the
// user to connect it again rather than to retry later.
func TestPairTokenWithoutRefreshTokenIsRefused(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner := principal.DelegatedOwner{AgentID: 7, UserID: 9}.String()
	store := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, "ms1vmcpi1pair-component", grantTestURL, "")
	require.NoError(t, store.SetTokenConfig(t.Context(), &oauth2.Config{
		ClientID: "client",
		Endpoint: oauth2.Endpoint{TokenURL: endpoint.server.URL, AuthStyle: oauth2.AuthStyleInParams},
	}, &oauth2.Token{
		AccessToken: "access-expired",
		TokenType:   "Bearer",
		Expiry:      time.Now().Add(-time.Hour),
	}))

	source, err := store.TokenSource(endpointContext(t))
	require.NoError(t, err)
	require.NotNil(t, source)
	_, err = source.Token()
	require.Error(t, err)
	require.True(t, RefusedRefresh(err), "an expired token with no refresh token must read as refused: %v", err)
	require.Zero(t, endpoint.refreshes.Load())
}

// TestInvalidClientRefreshPromptsReauthWithoutDeletingStoredToken checks that when a provider refuses a refresh with
// invalid_client:
//   - a user's token source maps invalid_client to invalid_grant (so go-sdk triggers 401 -> Authorize) while keeping the
//     stored refresh token intact in case the refusal was transient;
//   - a pair (delegated) token refresher returns an error that satisfies both RefusedRefresh and InvalidClientRefresh;
//   - a shared preconfigured grant returns ErrOAuthGrantInvalid without permanently marking InvalidatedAt, so once the
//     provider stops returning invalid_client, a subsequent refresh succeeds.
func TestInvalidClientRefreshPromptsReauthWithoutDeletingStoredToken(t *testing.T) {
	var failInvalidClient atomic.Bool
	failInvalidClient.Store(true)
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if failInvalidClient.Load() {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_client","error_description":"client metadata fetch timed out"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"access-recovered","refresh_token":"refresh-recovered","token_type":"Bearer","expires_in":3600}`))
	}))
	t.Cleanup(tokenServer.Close)

	t.Run("user token maps to invalid_grant and preserves stored token", func(t *testing.T) {
		gateway := newGrantTestGateway(t)
		store := NewGlobalTokenStore(gateway).ForUserAndMCP("42", "msi1invalidclient", grantTestURL, "")
		require.NoError(t, store.SetTokenConfig(t.Context(), &oauth2.Config{
			ClientID: "client",
			Endpoint: oauth2.Endpoint{TokenURL: tokenServer.URL, AuthStyle: oauth2.AuthStyleInParams},
		}, &oauth2.Token{
			AccessToken:  "access-expired",
			RefreshToken: "refresh-keep",
			TokenType:    "Bearer",
			Expiry:       time.Now().Add(-time.Hour),
		}))

		source, err := store.TokenSource(endpointContext(t))
		require.NoError(t, err)
		_, err = source.Token()
		require.Error(t, err)
		retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
		require.True(t, ok, "expected RetrieveError, got %T: %v", err, err)
		require.Equal(t, "invalid_grant", retrieveErr.ErrorCode)
		require.Contains(t, retrieveErr.ErrorDescription, "invalid_client")

		_, stored, err := store.GetTokenConfig(t.Context())
		require.NoError(t, err)
		require.NotNil(t, stored, "stored token must be kept on invalid_client")
		require.Equal(t, "refresh-keep", stored.RefreshToken)
	})

	t.Run("pair token reads as refused and invalid_client", func(t *testing.T) {
		gateway := newGrantTestGateway(t)
		owner := principal.DelegatedOwner{AgentID: 7, UserID: 9}.String()
		store := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, "ms1vmcpi1pair-invalidclient", grantTestURL, "")
		require.NoError(t, store.SetTokenConfig(t.Context(), &oauth2.Config{
			ClientID: "client",
			Endpoint: oauth2.Endpoint{TokenURL: tokenServer.URL, AuthStyle: oauth2.AuthStyleInParams},
		}, &oauth2.Token{
			AccessToken:  "access-expired",
			RefreshToken: "refresh-keep",
			TokenType:    "Bearer",
			Expiry:       time.Now().Add(-time.Hour),
		}))

		source, err := store.TokenSource(endpointContext(t))
		require.NoError(t, err)
		_, err = source.Token()
		require.Error(t, err)
		require.True(t, RefusedRefresh(err))
		require.True(t, InvalidClientRefresh(err))
	})

	t.Run("shared grant returns ErrOAuthGrantInvalid without permanent invalidation and recovers", func(t *testing.T) {
		gateway := newGrantTestGateway(t)
		owner, mcpID := principal.PreconfiguredOAuthOwner("vmcp1invalidclient"), "vmcp1invalidclient/component"
		require.NoError(t, gateway.ReplaceMCPOAuthGrant(t.Context(), owner, mcpID, grantTestURL, "", "grant-1", "1", &oauth2.Config{
			ClientID: "client",
			Endpoint: oauth2.Endpoint{TokenURL: tokenServer.URL, AuthStyle: oauth2.AuthStyleInParams},
		}, &oauth2.Token{
			AccessToken:  "access-expired",
			RefreshToken: "refresh-keep",
			TokenType:    "Bearer",
			Expiry:       time.Now().Add(-time.Hour),
		}))

		store := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "")
		source, err := store.TokenSource(endpointContext(t))
		require.NoError(t, err)
		_, err = source.Token()
		require.ErrorIs(t, err, ErrOAuthGrantInvalid)

		stored, err := gateway.GetMCPOAuthToken(t.Context(), owner, mcpID, grantTestURL, "")
		require.NoError(t, err)
		require.Nil(t, stored.InvalidatedAt, "transient invalid_client must not permanently invalidate the shared grant")

		// Once the provider recovers, the preserved grant refreshes normally.
		failInvalidClient.Store(false)
		t.Cleanup(func() { failInvalidClient.Store(true) })
		source, err = store.TokenSource(endpointContext(t))
		require.NoError(t, err)
		tok, err := source.Token()
		require.NoError(t, err)
		require.Equal(t, "access-recovered", tok.AccessToken)
	})
}
