package recovery

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/auth"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
)

func TestSignOutEndsTheRecoverySession(t *testing.T) {
	gw := newTestGateway(t)
	now := time.Now()
	exchangeTestGrant(t, gw, "grant-1", "live-token", now)
	s := New(nil, gw.client, "https://obot.example.com")

	resp, ok, err := s.Authenticator().AuthenticateRequest(recoveryRequest("live-token"))
	require.NoError(t, err)
	require.True(t, ok)

	rec := httptest.NewRecorder()
	signOut := httptest.NewRequest(http.MethodGet, "/oauth2/sign_out?rd=%2Fafter", nil)
	signOut.AddCookie(&http.Cookie{Name: auth.RecoverySessionCookie, Value: "live-token"})
	require.True(t, s.SignOut(rec, signOut, resp.User))
	require.Equal(t, http.StatusFound, rec.Code)
	require.Equal(t, "/after", rec.Header().Get("Location"))
	cleared := map[string]bool{}
	for _, cookie := range rec.Result().Cookies() {
		cleared[cookie.Name] = cookie.MaxAge < 0
	}
	require.True(t, cleared[auth.RecoverySessionCookie])
	require.True(t, cleared[auth.ObotAccessTokenCookie])

	_, ok, err = s.Authenticator().AuthenticateRequest(recoveryRequest("live-token"))
	require.NoError(t, err)
	require.False(t, ok)

	require.False(t, s.SignOut(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/oauth2/sign_out", nil), &user.DefaultInfo{Name: "owner"}))
}

func providerPrincipal(groups []string, providerUserID string, status types2.UserStatus) *user.DefaultInfo {
	extra := map[string][]string{}
	if providerUserID != "" {
		extra["auth_provider_user_id"] = []string{providerUserID}
	}
	principal.RecordUserStatus(extra, status)
	return &user.DefaultInfo{Name: "someone", UID: "1", Groups: groups, Extra: extra}
}

func staticAuthenticator(u user.Info) authenticator.Request {
	return authenticator.RequestFunc(func(*http.Request) (*authenticator.Response, bool, error) {
		return &authenticator.Response{User: u}, true, nil
	})
}

func TestOwnerObserver(t *testing.T) {
	for _, tt := range []struct {
		name      string
		user      user.Info
		wantEnded bool
	}{
		{
			name:      "owner through a provider session",
			user:      providerPrincipal(types2.RoleOwner.Groups(), "provider-user", types2.UserStatusActive),
			wantEnded: true,
		},
		{
			name: "admin through a provider session",
			user: providerPrincipal(types2.RoleAdmin.Groups(), "provider-user", types2.UserStatusActive),
		},
		{
			name: "basic user through a provider session",
			user: providerPrincipal(types2.RoleBasic.Groups(), "provider-user", types2.UserStatusActive),
		},
		{
			name: "owner through an API token",
			user: providerPrincipal(types2.RoleOwner.Groups(), "", types2.UserStatusActive),
		},
		{
			name: "disabled owner",
			user: providerPrincipal(types2.RoleOwner.Groups(), "provider-user", types2.UserStatusDisabled),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gw := newTestGateway(t)
			now := time.Now()
			exchangeTestGrant(t, gw, "grant-1", "live-token", now)
			s := New(nil, gw.client, "https://obot.example.com")

			_, ok, err := s.OwnerObserver(staticAuthenticator(tt.user)).AuthenticateRequest(httptest.NewRequest(http.MethodGet, "/api/me", nil))
			require.NoError(t, err)
			require.True(t, ok)

			live, err := gw.client.HasLiveRecoverySession(t.Context(), now)
			require.NoError(t, err)
			require.Equal(t, tt.wantEnded, !live)
		})
	}
}

func TestOwnerObserverNeverSeesTheStagedProvider(t *testing.T) {
	gw := newTestGateway(t)
	now := time.Now()
	exchangeTestGrant(t, gw, "grant-1", "live-token", now)
	s := New(nil, gw.client, "https://obot.example.com")
	owner := providerPrincipal(types2.RoleOwner.Groups(), "staged-user", types2.UserStatusActive)

	chain := authn.NewSessionChain(staticAuthenticator(owner), nil, s.OwnerObserver(staticAuthenticator(owner)))
	_, ok, err := chain.AuthenticateRequest(httptest.NewRequest(http.MethodGet, "/api/me", nil))
	require.NoError(t, err)
	require.True(t, ok)

	live, err := gw.client.HasLiveRecoverySession(t.Context(), now)
	require.NoError(t, err)
	require.True(t, live)
}

func TestOwnerObserverIgnoresDatabaseErrors(t *testing.T) {
	gw := newTestGateway(t)
	require.NoError(t, gw.db.Migrator().DropTable(new(gatewaytypes.RecoveryGrant)))
	s := New(nil, gw.client, "https://obot.example.com")
	owner := providerPrincipal(types2.RoleOwner.Groups(), "provider-user", types2.UserStatusActive)

	resp, ok, err := s.OwnerObserver(staticAuthenticator(owner)).AuthenticateRequest(httptest.NewRequest(http.MethodGet, "/api/me", nil))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "1", resp.User.GetUID())
}

func TestSignOutEndsTheRecoverySessionOfAnotherIdentity(t *testing.T) {
	gw := newTestGateway(t)
	now := time.Now()
	exchangeTestGrant(t, gw, "grant-1", "live-token", now)
	s := New(nil, gw.client, "https://obot.example.com")

	req := httptest.NewRequest(http.MethodGet, "/oauth2/sign_out?rd=%2F", nil)
	req.AddCookie(&http.Cookie{Name: auth.RecoverySessionCookie, Value: "live-token"})
	rec := httptest.NewRecorder()

	// The staged identity that won in the recovery browser signs out through its provider as usual.
	require.False(t, s.SignOut(rec, req, providerPrincipal(types2.RoleOwner.Groups(), "staged-user", types2.UserStatusActive)))
	live, err := gw.client.HasLiveRecoverySession(t.Context(), now)
	require.NoError(t, err)
	require.False(t, live)
	var cleared bool
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == auth.RecoverySessionCookie && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	require.True(t, cleared)
}
