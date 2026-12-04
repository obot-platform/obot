package authn

import (
	"net/http"

	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/request/union"
)

type VerificationError struct {
	Err error
}

func (e *VerificationError) Error() string {
	return e.Err.Error()
}

func (e *VerificationError) Unwrap() error {
	return e.Err
}

// NewSessionChain tries verification, then recovery, then the rest; nil members are skipped.
func NewSessionChain(verification, recovery, rest authenticator.Request) authenticator.Request {
	var members []authenticator.Request
	if verification != nil {
		members = append(members, authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
			resp, ok, err := verification.AuthenticateRequest(req)
			if err != nil {
				return nil, false, &VerificationError{Err: err}
			}
			return resp, ok, nil
		}))
	}
	for _, member := range []authenticator.Request{recovery, rest} {
		if member != nil {
			members = append(members, member)
		}
	}
	return union.NewFailOnError(members...)
}
