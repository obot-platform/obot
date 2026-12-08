package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/server/audit"
	"github.com/obot-platform/obot/pkg/api/server/ratelimiter"
	"github.com/obot-platform/obot/pkg/proxy"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
)

// newRecoveryTestServer returns a server that authenticates every request with authn, and whose handlers can run.
func newRecoveryTestServer(t *testing.T, authn *authn.Authenticator, recoveryEnabled bool) *Server {
	t.Helper()
	limiter, err := ratelimiter.New(ratelimiter.Options{UnauthenticatedRateLimit: 1000, AuthenticatedRateLimit: 1000})
	require.NoError(t, err)
	auditLogger, err := audit.New(t.Context(), audit.Options{AuditLogsMode: audit.ModeOff})
	require.NoError(t, err)
	return &Server{
		authenticator:   authn,
		authorizer:      authz.NewAuthorizer(nil, nil, nil, false, nil, nil, nil),
		rateLimiter:     limiter,
		auditLogger:     auditLogger,
		recoveryEnabled: recoveryEnabled,
	}
}

// TestWrapRedeemsRecoveryLinksDespiteAFailedSignIn checks that a browser whose sign-in fails, because the configured
// provider is broken or its session is stale, can still load /recover and exchange a grant as an anonymous caller, and
// that every other request still fails.
func TestWrapRedeemsRecoveryLinksDespiteAFailedSignIn(t *testing.T) {
	for _, tt := range []struct {
		name            string
		err             error
		method          string
		path            string
		recoveryEnabled bool
		wantHandled     bool
		wantStatus      int
	}{
		{
			name:            "the exchange, when the provider fails",
			err:             errors.New("auth provider is unavailable"),
			method:          http.MethodPost,
			path:            "/api/recovery/exchange",
			recoveryEnabled: true,
			wantHandled:     true,
		},
		{
			name:            "the exchange, when the provider rejects a stale session",
			err:             proxy.ErrInvalidSession,
			method:          http.MethodPost,
			path:            "/api/recovery/exchange",
			recoveryEnabled: true,
			wantHandled:     true,
		},
		{
			name:            "the recovery page",
			err:             errors.New("auth provider is unavailable"),
			method:          http.MethodGet,
			path:            "/recover",
			recoveryEnabled: true,
			wantHandled:     true,
		},
		{
			name:            "the recovery page's assets",
			err:             errors.New("auth provider is unavailable"),
			method:          http.MethodGet,
			path:            "/_app/immutable/entry/app.js",
			recoveryEnabled: true,
			wantHandled:     true,
		},
		{
			name:            "any other route",
			err:             errors.New("auth provider is unavailable"),
			method:          http.MethodGet,
			path:            "/api/me",
			recoveryEnabled: true,
			wantStatus:      http.StatusUnauthorized,
		},
		{
			name:            "a GET of the exchange",
			err:             errors.New("auth provider is unavailable"),
			method:          http.MethodGet,
			path:            "/api/recovery/exchange",
			recoveryEnabled: true,
			wantStatus:      http.StatusUnauthorized,
		},
		{
			name:        "the exchange, when support recovery is off",
			err:         errors.New("auth provider is unavailable"),
			method:      http.MethodPost,
			path:        "/api/recovery/exchange",
			wantStatus:  http.StatusUnauthorized,
			wantHandled: false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newRecoveryTestServer(t, authn.NewAuthenticator(failingAuthenticator{err: tt.err}), tt.recoveryEnabled)

			req := httptest.NewRequest(tt.method, tt.path, nil)
			if !strings.HasPrefix(tt.path, "/api/") {
				// The UI is served by the mux's "/" fallback, which the authorizer checks for.
				req.Pattern = "/"
			}
			var handled bool
			rec := httptest.NewRecorder()
			s.Wrap(func(req api.Context) error {
				handled = true
				require.Contains(t, req.User.GetGroups(), authz.UnauthenticatedGroup, "the request should be anonymous")
				req.WriteHeader(http.StatusOK)
				return nil
			})(rec, req)

			require.Equal(t, tt.wantHandled, handled)
			if !tt.wantHandled {
				require.Equal(t, tt.wantStatus, rec.Code)
			}
		})
	}
}

// TestWrapLetsAPasswordChangeSessionOpenARecoveryLink checks that a Local session that must change its password can
// still open a recovery link while support recovery is on, and that its other page loads are still sent to the
// password page.
func TestWrapLetsAPasswordChangeSessionOpenARecoveryLink(t *testing.T) {
	session := stubAgentAuthenticator{resp: &authenticator.Response{User: &user.DefaultInfo{
		Name:   "alice",
		UID:    "7",
		Groups: []string{types.GroupBasic, types.GroupAuthenticated},
		Extra: map[string][]string{
			"password_change_required": {"true"},
		},
	}}}

	for _, tt := range []struct {
		name            string
		path            string
		recoveryEnabled bool
		wantHandled     bool
		wantLocation    string
	}{
		{
			name:            "the recovery page",
			path:            "/recover",
			recoveryEnabled: true,
			wantHandled:     true,
		},
		{
			name:         "the recovery page, when support recovery is off",
			path:         "/recover",
			wantLocation: "/change-password?rd=%2Frecover",
		},
		{
			name:            "any other page",
			path:            "/mcp-servers",
			recoveryEnabled: true,
			wantLocation:    "/change-password?rd=%2Fmcp-servers",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newRecoveryTestServer(t, authn.NewAuthenticator(session), tt.recoveryEnabled)
			var handled bool
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.Pattern = "/"
			s.Wrap(func(req api.Context) error {
				handled = true
				req.WriteHeader(http.StatusOK)
				return nil
			})(rec, req)

			require.Equal(t, tt.wantHandled, handled)
			require.Equal(t, tt.wantLocation, rec.Header().Get("Location"))
		})
	}
}
