package handlers

import (
	"context"
	"crypto/mldsa"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	apitypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/auth"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	gtypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/recovery"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storageservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
)

// fakeNoticeReader answers LatestRecoveryGrant with grant and err.
type fakeNoticeReader struct {
	grant *gtypes.RecoveryGrant
	err   error
}

// TestRecoveryHandlerSetsAndClearsTheSessionCookie checks that an exchange sets the session cookie and a sign-out ends
// the session and clears the cookie.
func TestRecoveryHandlerSetsAndClearsTheSessionCookie(t *testing.T) {
	const serverURL = "https://obot.example.com"

	services, err := storageservices.New(storageservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())
	storageClient := newFakeStorage(t, &v1.UserDefaultRoleSetting{
		Name:      system.DefaultRoleSettingName,
		Namespace: system.DefaultNamespace,
		Spec: v1.UserDefaultRoleSettingSpec{
			Role: apitypes.RoleBasic,
		},
	})
	c := gateway.New(t.Context(), db, storageClient, nil, nil, time.Hour, 10, 0, 0, 0, false)
	t.Cleanup(func() { _ = c.Close() })

	key, err := mldsa.GenerateKey(mldsa.MLDSA44())
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(key.PublicKey())
	require.NoError(t, err)
	service, err := recovery.NewService(c, serverURL, []string{base64.StdEncoding.EncodeToString(der)})
	require.NoError(t, err)
	handler := NewRecoveryHandler(service, c, serverURL)

	issuedAt := time.Now().Add(-time.Minute)
	grant, err := jwt.NewWithClaims(jwt.SigningMethodMLDSA44, jwt.MapClaims{
		"jti": "grant-1",
		"aud": []string{serverURL},
		"sub": "admin@example.com",
		"act": map[string]any{"sub": "support@obot.ai"},
		"iat": issuedAt.Unix(),
		"exp": issuedAt.Add(time.Hour).Unix(),
	}).SignedString(key)
	require.NoError(t, err)

	exchange := httptest.NewRecorder()
	require.NoError(t, handler.Exchange(api.Context{
		Request:        httptest.NewRequest(http.MethodPost, "/api/recovery/exchange", strings.NewReader(`{"grant":"`+grant+`"}`)),
		ResponseWriter: exchange,
	}))
	set := exchange.Result().Cookies()
	require.Len(t, set, 1)
	require.Equal(t, auth.RecoverySessionCookieName(true), set[0].Name)
	require.NotEmpty(t, set[0].Value)

	authRequest := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	authRequest.AddCookie(set[0])
	_, ok, err := service.AuthenticateRequest(authRequest)
	require.NoError(t, err)
	require.True(t, ok)

	signOutRequest := httptest.NewRequest(http.MethodPost, "/api/recovery/sign-out", nil)
	signOutRequest.AddCookie(set[0])
	signOut := httptest.NewRecorder()
	require.NoError(t, handler.SignOut(api.Context{
		Request:        signOutRequest,
		ResponseWriter: signOut,
	}))
	require.Equal(t, http.StatusNoContent, signOut.Code)
	cleared := signOut.Result().Cookies()
	require.Len(t, cleared, 1)
	require.Equal(t, set[0].Name, cleared[0].Name)
	require.Negative(t, cleared[0].MaxAge)

	_, ok, err = service.AuthenticateRequest(authRequest)
	require.NoError(t, err)
	require.False(t, ok)
}

func (f fakeNoticeReader) LatestRecoveryGrant(context.Context) (*gtypes.RecoveryGrant, error) {
	return f.grant, f.err
}

// TestRecoveryHandlerNotice checks that the notice shows an exchange only within the notice window, and is empty
// otherwise.
func TestRecoveryHandlerNotice(t *testing.T) {
	exchangedAt := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	for _, tt := range []struct {
		name    string
		notices fakeNoticeReader
		want    string
	}{
		{
			name:    "none exchanged",
			notices: fakeNoticeReader{err: gateway.ErrRecoveryGrantNotFound},
			want:    `{}`,
		},
		{
			name: "exchanged before the window",
			notices: fakeNoticeReader{grant: &gtypes.RecoveryGrant{
				Subject:   "admin@example.com",
				CreatedAt: time.Now().Add(-recoveryNoticeWindow - time.Hour),
			}},
			want: `{}`,
		},
		{
			name: "exchanged in the window",
			notices: fakeNoticeReader{grant: &gtypes.RecoveryGrant{
				Subject:   "admin@example.com",
				Actor:     "support@obot.ai",
				Reason:    "TICKET-1",
				CreatedAt: exchangedAt,
			}},
			want: `{"exchangedAt":"` + exchangedAt.Format(time.RFC3339) + `","subject":"admin@example.com","actor":"support@obot.ai","reason":"TICKET-1"}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			require.NoError(t, NewRecoveryHandler(nil, tt.notices, "https://obot.example.com").Notice(api.Context{
				Request:        httptest.NewRequest(http.MethodGet, "/api/recovery/notice", nil),
				ResponseWriter: rec,
			}))
			require.Equal(t, http.StatusOK, rec.Code)
			require.JSONEq(t, tt.want, rec.Body.String())
		})
	}
}
