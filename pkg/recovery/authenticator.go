package recovery

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/system"
	"gorm.io/gorm"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
)

// Authenticator always grants Basic groups; the allowlist decides access.
func (s *Service) Authenticator() authenticator.Request {
	return authenticator.RequestFunc(s.authenticate)
}

func (s *Service) authenticate(req *http.Request) (*authenticator.Response, bool, error) {
	// Recovery sessions are cookie-only.
	if auth.HasHeaderCredential(req) {
		return nil, false, nil
	}
	cookie, err := req.Cookie(auth.RecoverySessionCookie)
	if err != nil || cookie.Value == "" {
		return s.anonymousEntry(req)
	}

	grant, err := s.gatewayClient.LiveRecoveryGrant(req.Context(), SessionHash(cookie.Value), s.now())
	if err != nil {
		return nil, false, fmt.Errorf("failed to look up the recovery session: %w", err)
	}
	if grant == nil {
		return s.anonymousEntry(req)
	}

	recoveryUser, err := s.gatewayClient.UserByID(req.Context(), fmt.Sprint(grant.UserID))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Deleting the recovery user ends its session.
		return s.anonymousEntry(req)
	} else if err != nil {
		return nil, false, fmt.Errorf("failed to read the recovery user: %w", err)
	}

	groups := types.RoleBasic.Groups()
	extra := map[string][]string{
		"auth_provider_name":             {system.RecoveryAuthProviderName},
		"email":                          {recoveryUser.Email},
		"obot_groups":                    groups,
		principal.RecoveryGrantExtra:     {grant.JTI},
		principal.RecoveryExpiresAtExtra: {grant.SessionExpiresAt.UTC().Format(time.RFC3339)},
	}
	principal.RecordUserStatus(extra, recoveryUser.Status())

	return &authenticator.Response{
		User: &user.DefaultInfo{
			Name:   recoveryUser.Username,
			UID:    fmt.Sprint(recoveryUser.ID),
			Groups: groups,
			Extra:  extra,
		},
	}, true, nil
}

// anonymousEntry lets /recover work despite a broken provider's cookie.
func (s *Service) anonymousEntry(req *http.Request) (*authenticator.Response, bool, error) {
	switch {
	case (req.Method == http.MethodGet || req.Method == http.MethodHead) && (req.URL.Path == "/recover" || authz.IsStaticAssetPath(req.URL.Path)):
	case IsExchangeRequest(req):
	default:
		return nil, false, nil
	}
	return authn.Anonymous{}.AuthenticateRequest(req)
}
