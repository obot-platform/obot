package recovery

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"time"

	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/gateway/client"
)

type Session struct {
	Token     string
	Claims    Claims
	ExpiresAt time.Time
}

// Exchange never stores the grant itself.
func (s *Service) Exchange(ctx context.Context, grant, sourceIP string) (Session, error) {
	now := s.now()
	claims, err := s.verifier.Verify(grant, now)
	if err != nil {
		return Session{}, err
	}

	token, err := newSessionToken()
	if err != nil {
		return Session{}, err
	}
	stored, err := s.gatewayClient.ExchangeRecoveryGrant(ctx, client.ExchangeRequest{
		ID:          claims.ID,
		Subject:     claims.Subject,
		Actor:       claims.Actor,
		Reason:      claims.Reason,
		IssuedAt:    claims.IssuedAt,
		Expiry:      claims.Expiry,
		SourceIP:    sourceIP,
		SessionHash: SessionHash(token),
		Now:         now,
	})
	if err != nil {
		return Session{}, err
	}

	return Session{
		Token:     token,
		Claims:    claims,
		ExpiresAt: stored.SessionExpiresAt,
	}, nil
}

// SetSessionCookie also clears any stale provider session.
func (s *Service) SetSessionCookie(w http.ResponseWriter, token string) {
	s.setSessionCookie(w, token, int(client.RecoverySessionDuration/time.Second))
	clearAccessTokenCookie(w)
}

func (s *Service) ClearSessionCookie(w http.ResponseWriter) {
	s.setSessionCookie(w, "", -1)
}

func (s *Service) setSessionCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.RecoverySessionCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.secureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

func clearAccessTokenCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:   auth.ObotAccessTokenCookie,
		Value:  "",
		Path:   "/",
		MaxAge: -1,
	})
}

func IsExchangeRequest(req *http.Request) bool {
	return req.Method == http.MethodPost && req.URL.Path == ExchangePath
}

func newSessionToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate a recovery session token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
