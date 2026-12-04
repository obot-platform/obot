package recovery

import (
	"context"
	"log/slog"
	"net/http"
	"slices"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/principal"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
)

func (s *Service) End(ctx context.Context, reason string, jti ...string) error {
	ended, err := s.gatewayClient.EndRecoverySessions(ctx, s.now(), jti...)
	if err != nil {
		return err
	}
	if ended > 0 {
		slog.Info("Ended support recovery sessions", "reason", reason, "count", ended, "grantIDs", jti)
	}
	return nil
}

// EndSession goes by the cookie, since a staged sign-in may now own the browser.
func (s *Service) EndSession(r *http.Request, reason string) (bool, error) {
	cookie, err := r.Cookie(auth.RecoverySessionCookie)
	if err != nil || cookie.Value == "" {
		return false, nil
	}
	grant, err := s.gatewayClient.LiveRecoveryGrant(r.Context(), SessionHash(cookie.Value), s.now())
	if err != nil {
		return true, err
	}
	if grant == nil {
		return true, nil
	}
	return true, s.End(r.Context(), reason, grant.JTI)
}

// Finish also clears a staged sign-in's access token for a recovery principal.
func (s *Service) Finish(w http.ResponseWriter, r *http.Request, u user.Info, reason string) (bool, error) {
	recoveryPrincipal := principal.IsRecovery(u)
	hadCookie, err := s.EndSession(r, reason)
	if hadCookie || recoveryPrincipal {
		s.ClearSessionCookie(w)
	}
	if recoveryPrincipal {
		clearAccessTokenCookie(w)
	}
	return hadCookie, err
}

// SignOut returns true when it handled a recovery principal's sign-out.
func (s *Service) SignOut(w http.ResponseWriter, r *http.Request, u user.Info) bool {
	if _, err := s.Finish(w, r, u, "signed out"); err != nil {
		slog.Error("Failed to end a support recovery session on sign-out", "error", err)
	}
	if !principal.IsRecovery(u) {
		return false
	}
	http.Redirect(w, r, auth.SafeRedirectPath(r.URL.Query().Get("rd")), http.StatusFound)
	return true
}

// OwnerObserver ends recovery once an Owner signs in through the configured provider.
func (s *Service) OwnerObserver(next authenticator.Request) authenticator.Request {
	return authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
		resp, ok, err := next.AuthenticateRequest(req)
		if err != nil || !ok || !isActiveProviderOwner(resp.User) {
			return resp, ok, err
		}

		live, lookupErr := s.gatewayClient.HasLiveRecoverySession(req.Context(), s.now())
		if lookupErr != nil {
			slog.Error("Failed to check for live support recovery sessions", "error", lookupErr)
		} else if live {
			if endErr := s.End(req.Context(), "an owner signed in through the configured provider"); endErr != nil {
				slog.Error("Failed to end support recovery sessions for an owner's request", "error", endErr)
			}
		}
		return resp, ok, err
	})
}

// Only provider sessions carry a provider user ID.
func isActiveProviderOwner(u user.Info) bool {
	if len(u.GetExtra()["auth_provider_user_id"]) == 0 || !slices.Contains(u.GetGroups(), types.GroupOwner) {
		return false
	}
	status, ok := principal.UserStatus(u)
	return ok && status == types.UserStatusActive
}
