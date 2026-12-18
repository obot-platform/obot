package mcp

import (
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
