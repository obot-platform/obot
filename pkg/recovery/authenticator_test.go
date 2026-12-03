package recovery

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	storageservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type testGateway struct {
	client *client.Client
	db     *gorm.DB
}

func newTestGateway(t *testing.T) testGateway {
	t.Helper()
	services, err := storageservices.New(storageservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())
	storageClient := fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithObjects(&v1.UserDefaultRoleSetting{
			Name:      system.DefaultRoleSettingName,
			Namespace: system.DefaultNamespace,
			Spec: v1.UserDefaultRoleSettingSpec{
				Role: types2.RoleBasic,
			},
		}).
		Build()
	c := client.New(t.Context(), db, storageClient, nil, nil, time.Hour, 10, 0, 0, 0, false)
	t.Cleanup(func() { _ = c.Close() })
	return testGateway{client: c, db: services.DB.DB}
}

func exchangeTestGrant(t *testing.T, gw testGateway, id, token string, now time.Time) *gatewaytypes.RecoveryGrant {
	t.Helper()
	grant, err := gw.client.ExchangeRecoveryGrant(t.Context(), client.ExchangeRequest{
		ID:          id,
		Subject:     "contact@example.com",
		Actor:       "support@example.com",
		Reason:      "Restore access",
		IssuedAt:    now,
		Expiry:      now.Add(time.Hour),
		SessionHash: SessionHash(token),
		Now:         now,
	})
	require.NoError(t, err)
	return grant
}

func recoveryRequest(token string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: auth.RecoverySessionCookie, Value: token})
	}
	return req
}

func TestAuthenticatorDeclinesWithoutTheGateway(t *testing.T) {
	s := &Service{now: time.Now}

	_, ok, err := s.Authenticator().AuthenticateRequest(recoveryRequest(""))
	require.NoError(t, err)
	require.False(t, ok)

	req := recoveryRequest("token")
	req.Header.Set("Authorization", "Bearer some-token")
	_, ok, err = s.Authenticator().AuthenticateRequest(req)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestAuthenticator(t *testing.T) {
	gw := newTestGateway(t)
	now := time.Now().Truncate(time.Second)
	exchangeTestGrant(t, gw, "grant-ended", "ended-token", now.Add(-time.Minute))
	grant := exchangeTestGrant(t, gw, "grant-1", "live-token", now)

	// The stored role does not matter: the session always has Basic authority.
	require.NoError(t, gw.db.Model(new(gatewaytypes.User)).Where("id = ?", grant.UserID).Update("role", types2.RoleOwner).Error)

	s := New(nil, gw.client, "https://obot.example.com")
	s.now = func() time.Time { return now }

	resp, ok, err := s.Authenticator().AuthenticateRequest(recoveryRequest("live-token"))
	require.NoError(t, err)
	require.True(t, ok)
	u := resp.User
	require.Equal(t, fmt.Sprint(grant.UserID), u.GetUID())
	require.Equal(t, "obot-recovery:contact@example.com", u.GetName())
	require.Equal(t, types2.RoleBasic.Groups(), u.GetGroups())
	require.Equal(t, types2.RoleBasic.Groups(), u.GetExtra()["obot_groups"])
	require.Equal(t, []string{system.RecoveryAuthProviderName}, u.GetExtra()["auth_provider_name"])
	require.Empty(t, u.GetExtra()["auth_provider_namespace"])
	require.Equal(t, []string{"contact@example.com"}, u.GetExtra()["email"])
	require.True(t, principal.IsRecovery(u))
	require.Equal(t, "grant-1", principal.RecoveryGrantID(u))
	expiresAt, ok := principal.RecoveryExpiresAt(u)
	require.True(t, ok)
	require.True(t, expiresAt.Equal(now.Add(time.Hour)))
	status, ok := principal.UserStatus(u)
	require.True(t, ok)
	require.Equal(t, types2.UserStatusActive, status)

	for _, token := range []string{"unknown-token", "ended-token"} {
		_, ok, err := s.Authenticator().AuthenticateRequest(recoveryRequest(token))
		require.NoError(t, err)
		require.False(t, ok, token)
	}

	s.now = func() time.Time { return now.Add(time.Hour) }
	_, ok, err = s.Authenticator().AuthenticateRequest(recoveryRequest("live-token"))
	require.NoError(t, err)
	require.False(t, ok)
}

func TestAuthenticatorAdmitsAnonymousRecoveryEntries(t *testing.T) {
	gw := newTestGateway(t)
	now := time.Now()
	exchangeTestGrant(t, gw, "grant-ended", "ended-token", now.Add(-time.Minute))
	_, err := gw.client.EndRecoverySessions(t.Context(), now)
	require.NoError(t, err)
	s := New(nil, gw.client, "https://obot.example.com")

	for _, tt := range []struct {
		method   string
		path     string
		wantAnon bool
	}{
		{
			method:   http.MethodGet,
			path:     "/recover",
			wantAnon: true,
		},
		{
			method:   http.MethodHead,
			path:     "/recover",
			wantAnon: true,
		},
		{
			method:   http.MethodGet,
			path:     "/_app/immutable/entry/app.js",
			wantAnon: true,
		},
		{
			method:   http.MethodPost,
			path:     ExchangePath,
			wantAnon: true,
		},
		{
			method: http.MethodGet,
			path:   ExchangePath,
		},
		{
			method: http.MethodPost,
			path:   "/recover",
		},
		{
			method: http.MethodGet,
			path:   "/api/me",
		},
		{
			method: http.MethodGet,
			path:   "/identity-access",
		},
	} {
		for _, token := range []string{"", "ended-token"} {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			if token != "" {
				req.AddCookie(&http.Cookie{Name: auth.RecoverySessionCookie, Value: token})
			}
			resp, ok, err := s.Authenticator().AuthenticateRequest(req)
			require.NoError(t, err)
			require.Equal(t, tt.wantAnon, ok, "%s %s with %q", tt.method, tt.path, token)
			if ok {
				require.Equal(t, "anonymous", resp.User.GetUID())
			}
		}
	}
}

func TestAuthenticatorTreatsADeletedRecoveryUserLikeNoSession(t *testing.T) {
	gw := newTestGateway(t)
	now := time.Now()
	grant := exchangeTestGrant(t, gw, "grant-1", "live-token", now)
	require.NoError(t, gw.db.Model(new(gatewaytypes.User)).Where("id = ?", grant.UserID).Update("deleted_at", now).Error)
	s := New(nil, gw.client, "https://obot.example.com")

	for _, tt := range []struct {
		method   string
		path     string
		wantAnon bool
	}{
		{
			method:   http.MethodGet,
			path:     "/recover",
			wantAnon: true,
		},
		{
			method:   http.MethodGet,
			path:     "/_app/immutable/entry/app.js",
			wantAnon: true,
		},
		{
			method:   http.MethodPost,
			path:     ExchangePath,
			wantAnon: true,
		},
		{
			method: http.MethodGet,
			path:   "/api/me",
		},
	} {
		req := httptest.NewRequest(tt.method, tt.path, nil)
		req.AddCookie(&http.Cookie{Name: auth.RecoverySessionCookie, Value: "live-token"})
		resp, ok, err := s.Authenticator().AuthenticateRequest(req)
		require.NoError(t, err)
		require.Equal(t, tt.wantAnon, ok, "%s %s", tt.method, tt.path)
		if ok {
			require.Equal(t, "anonymous", resp.User.GetUID())
		}
	}
}
