package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/auth"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/stretchr/testify/require"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
)

func TestWrapClearsTheVerifyCookieForAFailedVerification(t *testing.T) {
	lookup := &gclient.UserAccessLookupError{
		UserID: 7,
		Err:    errors.New("database unavailable"),
	}
	denied := &gclient.UserAccessDeniedError{
		UserID: 7,
		Status: types2.UserStatusDisabled,
	}

	tests := []struct {
		name            string
		err             error
		wantStatus      int
		wantVerifyClear bool
	}{
		{
			name:            "verification lookup failure",
			err:             &authn.VerificationError{Err: lookup},
			wantStatus:      http.StatusServiceUnavailable,
			wantVerifyClear: true,
		},
		{
			name:            "verification denied inside an aggregate",
			err:             utilerrors.NewAggregate([]error{&authn.VerificationError{Err: denied}}),
			wantStatus:      http.StatusForbidden,
			wantVerifyClear: true,
		},
		{
			name:            "verification provider failure",
			err:             &authn.VerificationError{Err: errors.New("auth provider failed to get session state (status 500)")},
			wantStatus:      http.StatusUnauthorized,
			wantVerifyClear: true,
		},
		{
			name:       "configured provider failure",
			err:        errors.New("auth provider failed to get session state (status 500)"),
			wantStatus: http.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{authenticator: authn.NewAuthenticator(failingAuthenticator{err: tt.err})}
			handler := s.Wrap(func(api.Context) error {
				t.Fatal("the handler ran for an unauthenticated request")
				return nil
			})

			rec := httptest.NewRecorder()
			handler(rec, httptest.NewRequest(http.MethodGet, "/api/me", nil))

			require.Equal(t, tt.wantStatus, rec.Code)
			var verifyCleared bool
			for _, cookie := range rec.Result().Cookies() {
				if cookie.Name == auth.AuthProviderVerifyCookie && cookie.MaxAge < 0 {
					verifyCleared = true
				}
			}
			require.Equal(t, tt.wantVerifyClear, verifyCleared)
		})
	}
}
