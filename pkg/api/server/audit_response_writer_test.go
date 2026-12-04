package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/server/ratelimiter"
	"github.com/stretchr/testify/require"
)

func TestAuditLogsEveryAPIRequestOnce(t *testing.T) {
	for _, tt := range []struct {
		name    string
		handler api.HandlerFunc
		panics  bool
		want    int
	}{
		{
			name:    "nothing written",
			handler: func(api.Context) error { return nil },
			want:    http.StatusOK,
		},
		{
			name: "bare write",
			handler: func(req api.Context) error {
				_, err := req.ResponseWriter.Write([]byte("ok"))
				return err
			},
			want: http.StatusOK,
		},
		{
			name: "explicit write header",
			handler: func(req api.Context) error {
				req.WriteHeader(http.StatusNoContent)
				return nil
			},
			want: http.StatusNoContent,
		},
		{
			name: "json write",
			handler: func(req api.Context) error {
				return req.Write(map[string]string{"ok": "true"})
			},
			want: http.StatusOK,
		},
		{
			name: "http error",
			handler: func(api.Context) error {
				return types.NewErrNotFound("missing")
			},
			want: http.StatusNotFound,
		},
		{
			name: "plain error",
			handler: func(api.Context) error {
				return errors.New("boom")
			},
			want: http.StatusInternalServerError,
		},
		{
			name: "error after write header",
			handler: func(req api.Context) error {
				req.WriteHeader(http.StatusAccepted)
				return errors.New("boom")
			},
			want: http.StatusAccepted,
		},
		{
			name: "double write header",
			handler: func(req api.Context) error {
				req.WriteHeader(http.StatusAccepted)
				req.WriteHeader(http.StatusInternalServerError)
				return nil
			},
			want: http.StatusAccepted,
		},
		{
			name: "write header after write",
			handler: func(req api.Context) error {
				if _, err := req.ResponseWriter.Write([]byte("ok")); err != nil {
					return err
				}
				req.WriteHeader(http.StatusInternalServerError)
				return nil
			},
			want: http.StatusOK,
		},
		{
			name: "flush only",
			handler: func(req api.Context) error {
				return http.NewResponseController(req.ResponseWriter).Flush()
			},
			want: http.StatusOK,
		},
		{
			name: "panic",
			handler: func(api.Context) error {
				panic("boom")
			},
			panics: true,
			want:   http.StatusInternalServerError,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			limiter, err := ratelimiter.New(ratelimiter.Options{UnauthenticatedRateLimit: 1000})
			require.NoError(t, err)
			logger := &recordingAuditLogger{}
			s := &Server{
				authenticator: authn.NewAuthenticator(authn.Anonymous{}),
				authorizer:    authz.NewAuthorizer(nil, nil, nil, false, nil, nil, &registrySettings{}),
				rateLimiter:   limiter,
				auditLogger:   logger,
			}
			handler := s.Wrap(tt.handler)
			recorder := httptest.NewRecorder()
			serve := func() { handler(recorder, httptest.NewRequest(http.MethodGet, "/api/auth-providers", nil)) }

			if tt.panics {
				require.Panics(t, serve)
			} else {
				serve()
				require.Equal(t, tt.want, recorder.Code)
			}
			entries := logger.all()
			require.Len(t, entries, 1)
			require.Equal(t, tt.want, entries[0].ResponseCode)
			require.Equal(t, "/api/auth-providers", entries[0].Path)
		})
	}
}

func TestAuditLogsHijackedRequestOnce(t *testing.T) {
	logger := &recordingAuditLogger{}
	recorder := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
	rw := &responseWriter{ResponseWriter: &headersResponseWriter{ResponseWriter: recorder}, auditLogger: logger}

	_, _, err := http.NewResponseController(rw).Hijack()
	require.NoError(t, err)
	rw.finish()

	entries := logger.all()
	require.Len(t, entries, 1)
	require.Equal(t, http.StatusSwitchingProtocols, entries[0].ResponseCode)
}
