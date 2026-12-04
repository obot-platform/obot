package authz

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/authz/authztest"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/system"
	"k8s.io/apiserver/pkg/authentication/user"
)

func recoveryUser() user.Info {
	return &user.DefaultInfo{
		Name:   "obot-recovery:contact@example.com",
		UID:    "42",
		Groups: types.RoleBasic.Groups(),
		Extra: map[string][]string{
			"auth_provider_name":         {system.RecoveryAuthProviderName},
			principal.RecoveryGrantExtra: {"grant-1"},
		},
	}
}

func TestRecoveryAllowlist(t *testing.T) {
	authorizer := NewAuthorizer(nil, nil, nil, false, nil, nil, nil)
	for _, tt := range authztest.RecoveryRoutes() {
		t.Run(tt.Method+" "+tt.Path, func(t *testing.T) {
			req := httptest.NewRequest(tt.Method, tt.Path, nil)
			if got := RecoveryAllowed(req, false); got != tt.Allowed {
				t.Errorf("RecoveryAllowed() = %v, want %v", got, tt.Allowed)
			}
			if got := authorizer.Authorize(req, recoveryUser()); got != tt.Allowed {
				t.Errorf("Authorize() = %v, want %v", got, tt.Allowed)
			}
		})
	}
}

func TestRecoveryAllowlistDevPaths(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/@vite/client", nil)
	if !RecoveryAllowed(req, true) {
		t.Error("RecoveryAllowed() = false in dev mode, want true")
	}
	if !NewAuthorizer(nil, nil, nil, true, nil, nil, nil).Authorize(req, recoveryUser()) {
		t.Error("Authorize() = false in dev mode, want true")
	}
	if RecoveryAllowed(httptest.NewRequest(http.MethodPost, "/@vite/client", nil), true) {
		t.Error("RecoveryAllowed() = true for a POST in dev mode, want false")
	}
}

// Recovery skips role rules: no Basic routes, but the Owner-only switch routes.
func TestRecoveryPrincipalIsNotAuthorizedAsBasic(t *testing.T) {
	authorizer := NewAuthorizer(nil, nil, nil, false, nil, nil, nil)
	basic := &user.DefaultInfo{Name: "member", UID: "7", Groups: types.RoleBasic.Groups()}

	for _, tt := range []struct {
		method    string
		path      string
		recovery  bool
		basicUser bool
	}{
		{
			method:   http.MethodPost,
			path:     "/api/auth-providers/okta-auth-provider/stage",
			recovery: true,
		},
		{
			method:   http.MethodPost,
			path:     "/api/auth-providers/okta-auth-provider/activate",
			recovery: true,
		},
		{
			method:    http.MethodPost,
			path:      "/api/token-request",
			basicUser: true,
		},
		{
			method:    http.MethodGet,
			path:      "/api/bootstrap",
			basicUser: true,
		},
		{
			method:    http.MethodPatch,
			path:      "/api/me",
			basicUser: true,
		},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			if got := authorizer.Authorize(req, recoveryUser()); got != tt.recovery {
				t.Errorf("Authorize(recovery) = %v, want %v", got, tt.recovery)
			}
			if got := authorizer.Authorize(req, basic); got != tt.basicUser {
				t.Errorf("Authorize(basic) = %v, want %v", got, tt.basicUser)
			}
		})
	}
}
