package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/authz/authztest"
	"github.com/stretchr/testify/require"
)

func TestWrapEnforcesTheRecoveryAllowlist(t *testing.T) {
	for _, devMode := range []bool{false, true} {
		s, logger := newRecoveryAuditTestServer(t, recoveryPrincipal(), nil)
		s.authorizer = authz.NewAuthorizer(nil, nil, nil, devMode, nil, nil, nil)
		var handled []string
		handler := func(req api.Context) error {
			handled = append(handled, req.Method+" "+req.URL.Path)
			return req.Write(map[string]string{})
		}
		s.HandleFunc("/api/", handler)
		s.HandleFunc("/oauth2/", handler)
		s.HandleFunc("/", handler)

		for _, tt := range authztest.RecoveryRoutes() {
			t.Run(fmt.Sprintf("%s %s dev=%v", tt.Method, tt.Path, devMode), func(t *testing.T) {
				handled = nil
				entries := len(logger.all())
				rec := httptest.NewRecorder()
				s.ServeHTTP(rec, httptest.NewRequest(tt.Method, tt.Path, nil))

				isAPI := strings.HasPrefix(tt.Path, "/api/")
				allowed := tt.Allowed || devMode && tt.Method == http.MethodGet && strings.HasPrefix(tt.Path, "/@vite/")
				switch {
				case allowed:
					require.Equal(t, http.StatusOK, rec.Code)
					require.Equal(t, []string{tt.Method + " " + tt.Path}, handled)
				case isAPI || strings.HasPrefix(tt.Path, "/oauth2/"):
					require.Equal(t, http.StatusForbidden, rec.Code)
					require.Empty(t, handled)
				default:
					require.Equal(t, http.StatusSeeOther, rec.Code)
					require.Equal(t, "/identity-access?view=auth-providers", rec.Header().Get("Location"))
					require.Empty(t, handled)
				}
				if isAPI {
					all := logger.all()
					require.Len(t, all, entries+1)
					require.Equal(t, "42", all[entries].UserID)
					require.Equal(t, "grant-1", all[entries].RecoveryGrantID)
					require.Equal(t, rec.Code, all[entries].ResponseCode)
				}
			})
		}
	}
}

func TestRejectCrossOriginAlwaysChecksTheRecoveryExchange(t *testing.T) {
	s := &Server{crossOrigin: newCrossOriginGuard("https://obot.example.ai")}
	for _, tt := range []struct {
		name     string
		path     string
		cookie   string
		rejected bool
	}{
		{
			name:     "exchange without cookies",
			path:     "/api/recovery/exchange",
			rejected: true,
		},
		{
			name:     "recovery session cookie",
			path:     "/api/auth-providers/x/configure",
			cookie:   "obot_recovery_session",
			rejected: true,
		},
		{
			name: "another anonymous endpoint",
			path: "/oauth/register",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "https://obot.example.ai"+tt.path, nil)
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			req.Header.Set("Origin", "https://evil.example")
			if tt.cookie != "" {
				req.AddCookie(&http.Cookie{Name: tt.cookie, Value: "value"})
			}
			require.Equal(t, tt.rejected, s.rejectCrossOrigin(req))
		})
	}
}
