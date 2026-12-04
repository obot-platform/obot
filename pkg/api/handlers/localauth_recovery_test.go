package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	apitypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/localauth"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

func recoveryUserInfo() kuser.Info {
	return &kuser.DefaultInfo{
		Name:   "obot-recovery:contact@example.com",
		UID:    "4242",
		Groups: apitypes.RoleBasic.Groups(),
		Extra: map[string][]string{
			"auth_provider_name":         {system.RecoveryAuthProviderName},
			principal.RecoveryGrantExtra: {"grant-1"},
		},
	}
}

func (f *localSetupFixture) setPasswordAs(t *testing.T, user kuser.Info, id uint, requirePasswordChange bool) error {
	t.Helper()
	body, err := json.Marshal(localAuthUserRequest{
		Password:              "a-new-local-password",
		RequirePasswordChange: &requirePasswordChange,
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/local-auth/users/"+strconv.Itoa(int(id))+"/password", strings.NewReader(string(body)))
	req.SetPathValue("id", strconv.Itoa(int(id)))
	return f.handler.SetPassword(api.Context{
		Request:        req,
		ResponseWriter: httptest.NewRecorder(),
		GatewayClient:  f.gateway,
		User:           user,
	})
}

func (f *localSetupFixture) listAs(t *testing.T, user kuser.Info) (*httptest.ResponseRecorder, error) {
	t.Helper()
	rec := httptest.NewRecorder()
	err := f.handler.List(api.Context{
		Request:        httptest.NewRequest(http.MethodGet, "/api/local-auth/users", nil),
		ResponseWriter: rec,
		GatewayClient:  f.gateway,
		User:           user,
	})
	return rec, err
}

func requireForbidden(t *testing.T, err error) {
	t.Helper()
	var httpErr *apitypes.ErrHTTP
	require.ErrorAs(t, err, &httpErr)
	require.Equal(t, http.StatusForbidden, httpErr.Code)
}

func TestLocalAuthRecoveryReset(t *testing.T) {
	f := newLocalSetupFixture(t)

	owner, err := f.provider.CreateUser(t.Context(), "owner@example.com", localSetupPassword, false, false)
	require.NoError(t, err)
	_, err = f.gateway.EnsureIdentityWithRole(t.Context(), localauth.Identity(owner.Email), "", apitypes.RoleOwner, gateway.UserLimit{Unlimited: true})
	require.NoError(t, err)

	// A Basic user cannot reset an Owner's password.
	requireForbidden(t, f.setPasswordAs(t, &kuser.DefaultInfo{Name: "member", UID: "7", Groups: apitypes.RoleBasic.Groups()}, owner.ID, true))

	rec, err := f.listAs(t, recoveryUserInfo())
	require.NoError(t, err)
	require.Contains(t, rec.Body.String(), "owner@example.com")

	// The forced change cannot be turned off by a recovery session.
	require.NoError(t, f.setPasswordAs(t, recoveryUserInfo(), owner.ID, false))
	stored, err := f.provider.GetUser(t.Context(), owner.ID)
	require.NoError(t, err)
	require.True(t, stored.RequirePasswordChange)
}

func TestLocalAuthRecoveryRefusedWhileAnotherProviderIsConfigured(t *testing.T) {
	f := newLocalSetupFixture(t)
	f.getter.name = "google-auth-provider"

	user, err := f.provider.CreateUser(t.Context(), "member@example.com", localSetupPassword, false, false)
	require.NoError(t, err)

	_, err = f.listAs(t, recoveryUserInfo())
	requireForbidden(t, err)
	requireForbidden(t, f.setPasswordAs(t, recoveryUserInfo(), user.ID, true))

	stored, err := f.provider.GetUser(t.Context(), user.ID)
	require.NoError(t, err)
	require.False(t, stored.RequirePasswordChange)
}
