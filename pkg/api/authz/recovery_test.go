package authz

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/obot-platform/obot/pkg/system"
	"k8s.io/apiserver/pkg/authentication/user"
)

func TestRecoveryAuthorization(t *testing.T) {
	type test struct {
		pattern  string
		path     string
		wantCode int
	}
	tests := []test{
		{
			pattern:  "/oauth2/",
			path:     "/oauth2/sign_out",
			wantCode: http.StatusOK,
		},
		{
			pattern:  "/",
			path:     "/_app/immutable/entry/app.js",
			wantCode: http.StatusOK,
		},
		{
			pattern:  "/",
			path:     "/identity-access",
			wantCode: http.StatusOK,
		},
		{
			pattern:  "/",
			path:     "/recover",
			wantCode: http.StatusOK,
		},

		{
			pattern:  "POST /api/api-keys",
			path:     "/api/api-keys",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "POST /api/token-request",
			path:     "/api/token-request",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "GET /api/users",
			path:     "/api/users",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "GET /api/mcp-servers",
			path:     "/api/mcp-servers",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "POST /api/auth-providers/{id}/reveal",
			path:     "/api/auth-providers/github-auth-provider/reveal",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "POST /api/auth-providers/{id}/deconfigure",
			path:     "/api/auth-providers/github-auth-provider/deconfigure",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "GET /api/auth-providers/{id}/residual-group-data",
			path:     "/api/auth-providers/github-auth-provider/residual-group-data",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "POST /api/local-auth/users",
			path:     "/api/local-auth/users",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "DELETE /api/local-auth/users/{id}",
			path:     "/api/local-auth/users/1",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "/api/oauth/redirect/{namespace}/{name}",
			path:     "/api/oauth/redirect/default/github-auth-provider",
			wantCode: http.StatusForbidden,
		},
		{
			pattern:  "GET /oauth/authorize",
			path:     "/oauth/authorize",
			wantCode: http.StatusForbidden,
		},

		{
			pattern:  "/",
			path:     "/",
			wantCode: http.StatusOK,
		},
		{
			pattern:  "/",
			path:     "/dashboard",
			wantCode: http.StatusOK,
		},
	}
	for _, pattern := range RecoveryRoutes {
		tests = append(tests, test{
			pattern:  pattern,
			path:     pattern[strings.Index(pattern, "/"):],
			wantCode: http.StatusOK,
		})
	}

	authorizer := NewAuthorizer(nil, nil, nil, false, nil, nil, nil)
	recovery := &user.DefaultInfo{
		Name:  "obot-recovery:admin@example.com",
		UID:   "1",
		Extra: map[string][]string{"auth_provider_name": {system.RecoveryAuthProvider}},
	}
	for _, tt := range tests {
		t.Run(tt.pattern+" "+tt.path, func(t *testing.T) {
			method, _, hasMethod := strings.Cut(tt.pattern, " ")
			if !hasMethod {
				method = http.MethodGet
			}
			req := httptest.NewRequest(method, tt.path, nil)
			req.Pattern = tt.pattern
			// Wrap refuses an authenticated caller that authorization refuses with a 403.
			code := http.StatusOK
			if !authorizer.Authorize(req, recovery) {
				code = http.StatusForbidden
			}

			if code != tt.wantCode {
				t.Fatalf("got %d, want %d", code, tt.wantCode)
			}
		})
	}
}

// TestRecoverySignOutAuthorization checks that a browser whose recovery session already ended can still sign out, so
// Finish recovery clears its cookie.
func TestRecoverySignOutAuthorization(t *testing.T) {
	authorizer := NewAuthorizer(nil, nil, nil, false, nil, nil, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/recovery/sign-out", nil)
	if !authorizer.Authorize(req, &user.DefaultInfo{Name: "anonymous", Groups: []string{UnauthenticatedGroup}}) {
		t.Fatal("Authorize(POST /api/recovery/sign-out, unauthenticated) = false, want true")
	}
}
