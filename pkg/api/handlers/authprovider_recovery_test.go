package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	clienttypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

func (s *authProviderSCIMTest) contextAs(method, path string, u kuser.Info) (api.Context, *httptest.ResponseRecorder) {
	request := httptest.NewRequest(method, path, bytes.NewBufferString(""))
	request.SetPathValue("id", s.provider.Name)
	rec := httptest.NewRecorder()
	return api.Context{
		ResponseWriter: rec,
		Request:        request,
		Storage:        s.storage,
		GatewayClient:  s.gateway,
		User:           u,
	}, rec
}

func TestAuthProviderListDisclosesTheSwitchToRecoverySessions(t *testing.T) {
	s := newAuthProviderSCIMTest(t)
	require.NoError(t, s.gateway.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: system.ReplacementAuthProviderCredentialContext,
		Name:    s.provider.Name,
		Secrets: map[string]string{oktaIssuerParam: "https://example.okta.com"},
	}))
	require.NoError(t, s.gateway.SetTempUserCache(t.Context(), &gatewaytypes.User{ID: 9, Email: "verifier@example.com"}, s.provider.Name, s.provider.Namespace))

	list := func(u kuser.Info) clienttypes.AuthProvider {
		t.Helper()
		req, rec := s.contextAs(http.MethodGet, "/api/auth-providers", u)
		require.NoError(t, s.handler().List(req))
		var resp clienttypes.AuthProviderList
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 1)
		return resp.Items[0]
	}

	recovery := list(recoveryUserInfo())
	assert.True(t, recovery.Staged)
	assert.Equal(t, "verifier@example.com", recovery.VerifiedEmail)

	basic := list(&kuser.DefaultInfo{Name: "member", UID: "7", Groups: clienttypes.RoleBasic.Groups()})
	assert.False(t, basic.Staged)
	assert.Empty(t, basic.VerifiedEmail)
}

func TestAuthProviderServesEffectiveParametersToRecoverySessions(t *testing.T) {
	s := newAuthProviderSCIMTest(t)
	s.storeCredential(map[string]string{
		oktaIssuerParam:            "https://example.okta.com",
		oktaServiceClientIDParam:   "client",
		oktaServicePrivateKeyParam: "key",
	})
	s.connect()

	req, rec := s.contextAs(http.MethodGet, "/api/auth-providers/okta-auth-provider", recoveryUserInfo())
	require.NoError(t, s.handler().ByID(req))
	var provider clienttypes.AuthProvider
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &provider))
	require.Len(t, provider.RequiredConfigurationParameters, 1)
	assert.Equal(t, oktaIssuerParam, provider.RequiredConfigurationParameters[0].Name)
	assert.Equal(t, string(gatewaytypes.SCIMConnectionStateConnected), provider.SCIMState)
}
