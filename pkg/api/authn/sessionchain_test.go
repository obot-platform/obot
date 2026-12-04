package authn

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
)

type chainMember struct {
	uid   string
	err   error
	calls int
}

func (s *chainMember) AuthenticateRequest(*http.Request) (*authenticator.Response, bool, error) {
	s.calls++
	if s.err != nil {
		return nil, false, s.err
	}
	if s.uid == "" {
		return nil, false, nil
	}
	return &authenticator.Response{User: &user.DefaultInfo{UID: s.uid}}, true, nil
}

func TestNewSessionChain(t *testing.T) {
	errVerification := errors.New("verification failed")
	errRest := errors.New("rest failed")

	tests := []struct {
		name                   string
		verification, recovery *chainMember
		rest                   *chainMember
		wantUID                string
		wantVerificationErr    error
		wantErr                error
		wantRecoveryCalls      int
		wantRestCalls          int
	}{
		{
			name:         "verification wins",
			verification: &chainMember{uid: "staged"},
			recovery:     &chainMember{uid: "recovery"},
			rest:         &chainMember{err: errRest},
			wantUID:      "staged",
		},
		{
			name:              "declining verification falls through",
			verification:      &chainMember{},
			recovery:          &chainMember{},
			rest:              &chainMember{uid: "configured"},
			wantUID:           "configured",
			wantRecoveryCalls: 1,
			wantRestCalls:     1,
		},
		{
			name:                "verification errors are wrapped",
			verification:        &chainMember{err: errVerification},
			recovery:            &chainMember{uid: "recovery"},
			rest:                &chainMember{uid: "configured"},
			wantVerificationErr: errVerification,
		},
		{
			name:          "rest errors are not wrapped",
			verification:  &chainMember{},
			rest:          &chainMember{err: errRest},
			wantErr:       errRest,
			wantRestCalls: 1,
		},
		{
			name:              "recovery beats a failing rest",
			verification:      &chainMember{},
			recovery:          &chainMember{uid: "recovery"},
			rest:              &chainMember{err: errRest},
			wantUID:           "recovery",
			wantRecoveryCalls: 1,
		},
		{
			name:          "nil members are skipped",
			rest:          &chainMember{uid: "configured"},
			wantUID:       "configured",
			wantRestCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var verification, recovery, rest authenticator.Request
			if tt.verification != nil {
				verification = tt.verification
			}
			if tt.recovery != nil {
				recovery = tt.recovery
			}
			if tt.rest != nil {
				rest = tt.rest
			}

			resp, ok, err := NewSessionChain(verification, recovery, rest).AuthenticateRequest(httptest.NewRequest(http.MethodGet, "/", nil))
			switch {
			case tt.wantVerificationErr != nil:
				var verr *VerificationError
				require.ErrorAs(t, err, &verr)
				require.ErrorIs(t, err, tt.wantVerificationErr)
			case tt.wantErr != nil:
				require.ErrorIs(t, err, tt.wantErr)
				var verr *VerificationError
				require.False(t, errors.As(err, &verr))
			default:
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, tt.wantUID, resp.User.GetUID())
			}
			if tt.recovery != nil {
				require.Equal(t, tt.wantRecoveryCalls, tt.recovery.calls)
			}
			if tt.rest != nil {
				require.Equal(t, tt.wantRestCalls, tt.rest.calls)
			}
		})
	}
}
