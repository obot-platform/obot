package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/server/audit"
	"github.com/obot-platform/obot/pkg/api/server/ratelimiter"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
)

func recoveryPrincipal() user.Info {
	return &user.DefaultInfo{
		Name:   "obot-recovery:contact@example.com",
		UID:    "42",
		Groups: types2.RoleBasic.Groups(),
		Extra: map[string][]string{
			"auth_provider_name":         {system.RecoveryAuthProviderName},
			principal.RecoveryGrantExtra: {"grant-1"},
			principal.UserStatusExtra:    {string(types2.UserStatusActive)},
		},
	}
}

func newRecoveryAuditTestServer(t *testing.T, u user.Info, handler api.HandlerFunc) (*Server, *recordingAuditLogger) {
	t.Helper()
	limiter, err := ratelimiter.New(ratelimiter.Options{
		UnauthenticatedRateLimit: 1000,
		AuthenticatedRateLimit:   1000,
	})
	require.NoError(t, err)
	logger := &recordingAuditLogger{}
	s := &Server{
		authenticator: authn.NewAuthenticator(authenticator.RequestFunc(func(*http.Request) (*authenticator.Response, bool, error) {
			return &authenticator.Response{User: u}, true, nil
		})),
		authorizer:  authz.NewAuthorizer(nil, nil, nil, false, nil, nil, nil),
		auditLogger: logger,
		rateLimiter: limiter,
		mux:         http.NewServeMux(),
	}
	s.otelHandler = traced(s.mux)
	if handler != nil {
		s.HandleFunc("GET /api/version", handler)
	}
	return s, logger
}

func TestWrapTagsRecoveryRequestsWithTheGrant(t *testing.T) {
	var pending *audit.LogEntry
	s, logger := newRecoveryAuditTestServer(t, recoveryPrincipal(), func(req api.Context) error {
		pending = audit.EntryFromContext(req.Context())
		return req.Write(map[string]string{})
	})

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/version", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	require.NotNil(t, pending)
	require.Equal(t, "grant-1", pending.RecoveryGrantID)
	entries := logger.all()
	require.Len(t, entries, 1)
	require.Equal(t, "42", entries[0].UserID)
	require.Equal(t, "grant-1", entries[0].RecoveryGrantID)
}

func TestWrapLeavesOrdinaryAuditEntriesUnchanged(t *testing.T) {
	s, logger := newRecoveryAuditTestServer(t, &user.DefaultInfo{
		UID:    "anonymous",
		Name:   "anonymous",
		Groups: []string{authz.UnauthenticatedGroup},
	}, func(req api.Context) error {
		return req.Write(map[string]string{})
	})

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/version", nil))

	entries := logger.all()
	require.Len(t, entries, 1)
	data, err := json.Marshal(entries[0])
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(data, &fields))
	require.ElementsMatch(t, []string{"time", "userID", "method", "path", "userAgent", "sourceIP", "responseCode", "host"}, slices.Collect(maps.Keys(fields)))
}
