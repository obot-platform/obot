package recovery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	storageservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestNewServiceWithoutKeys checks that support recovery stays off without a key to verify grants with.
func TestNewServiceWithoutKeys(t *testing.T) {
	service, err := NewService(nil, testAudience, []string{" "})
	require.NoError(t, err)
	require.Nil(t, service)
}

// TestServiceSession walks a recovery session through exchange, authentication, replacement and sign-out.
func TestServiceSession(t *testing.T) {
	gatewayClient := newTestGateway(t)
	pub, priv := newTestKey(t)
	service, err := NewService(gatewayClient, testAudience, []string{encodeKey(t, pub)})
	require.NoError(t, err)
	require.NotNil(t, service)

	now := time.Now().Add(-time.Minute)
	grant := func(jti string, issuedAt time.Time) string {
		return sign(t, jwt.SigningMethodMLDSA44, priv, jwt.MapClaims{
			"jti": jti,
			"aud": []string{testAudience},
			"sub": "Admin@Example.com",
			"act": map[string]any{"sub": "support@obot.ai"},
			"iat": issuedAt.Unix(),
			"exp": issuedAt.Add(time.Hour).Unix(),
		})
	}
	request := func(path string, cookie *http.Cookie) *http.Request {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		return req
	}

	// Without a cookie, the service declines.
	_, ok, err := service.AuthenticateRequest(request("/api/me", nil))
	require.NoError(t, err)
	require.False(t, ok)

	token, expiresAt, err := service.Exchange(t.Context(), grant("grant-1", now), "203.0.113.7")
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(sessionDuration), expiresAt, time.Minute)
	cookie := auth.NewRecoverySessionCookie(token, expiresAt, true)

	resp, ok, err := service.AuthenticateRequest(request("/api/me", cookie))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "obot-recovery:admin@example.com", resp.User.GetName())
	require.Empty(t, resp.User.GetGroups())
	require.True(t, principal.IsRecoverySession(resp.User))

	// The same subject signs in as the same user every time.
	again, ok, err := service.AuthenticateRequest(request("/api/me", cookie))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, resp.User.GetUID(), again.User.GetUID())

	recoveryUsers, err := gatewayClient.RecoveryUsers(t.Context())
	require.NoError(t, err)
	require.Len(t, recoveryUsers, 1)

	// The staged provider's callback is left to the authenticators behind this one.
	_, ok, err = service.AuthenticateRequest(request("/api/oauth/redirect/default/github-auth-provider", cookie))
	require.NoError(t, err)
	require.False(t, ok)

	// Exchanging the same grant again is refused, and the session survives.
	_, _, err = service.Exchange(t.Context(), grant("grant-1", now), "203.0.113.7")
	require.ErrorIs(t, err, ErrInvalidGrant)
	_, ok, err = service.AuthenticateRequest(request("/api/me", cookie))
	require.NoError(t, err)
	require.True(t, ok)

	// A newer grant replaces the session, and an older one is refused.
	newerToken, newerExpiresAt, err := service.Exchange(t.Context(), grant("grant-2", now.Add(time.Second)), "203.0.113.7")
	require.NoError(t, err)
	newer := auth.NewRecoverySessionCookie(newerToken, newerExpiresAt, true)
	_, ok, err = service.AuthenticateRequest(request("/api/me", cookie))
	require.NoError(t, err)
	require.False(t, ok)
	_, _, err = service.Exchange(t.Context(), grant("grant-0", now.Add(-time.Second)), "203.0.113.7")
	require.ErrorIs(t, err, ErrInvalidGrant)

	// Signing out with a stale token ends nothing, and with the session's token ends the session.
	require.NoError(t, service.SignOut(t.Context(), token))
	_, ok, err = service.AuthenticateRequest(request("/api/me", newer))
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, service.SignOut(t.Context(), newerToken))
	_, ok, err = service.AuthenticateRequest(request("/api/me", newer))
	require.NoError(t, err)
	require.False(t, ok)
}

// newTestGateway returns a gateway client on an in-memory SQLite database.
func newTestGateway(t *testing.T) *client.Client {
	t.Helper()
	services, err := storageservices.New(storageservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	database, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate())
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	// Creating a user records a role change for the default role setting.
	storageClient := fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithObjects(&v1.UserDefaultRoleSetting{
			Name:      system.DefaultRoleSettingName,
			Namespace: system.DefaultNamespace,
			Spec: v1.UserDefaultRoleSettingSpec{
				Role: types.RoleBasic,
			},
		}).
		Build()
	gatewayClient := client.New(ctx, database, storageClient, nil, nil, time.Hour, 10, 0, 0, 0, false)
	t.Cleanup(func() { _ = gatewayClient.Close() })
	return gatewayClient
}
