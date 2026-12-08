package auth

import (
	"net/http"
	"time"
)

const (
	// recoverySessionCookie holds a support recovery session's token. It is separate from obot_access_token, which a
	// provider-switch verification overwrites. Over https it carries the __Host- prefix, as the setup login cookie
	// does.
	recoverySessionCookie = "obot_recovery_session"
)

// RecoverySessionCookieName returns the name of the support recovery session cookie. secure is whether Obot's server
// URL is https. Neither name is ever accepted in place of the other.
func RecoverySessionCookieName(secure bool) string {
	return hostCookieName(recoverySessionCookie, secure)
}

// NewRecoverySessionCookie returns the cookie that carries a support recovery session's token until expiresAt.
func NewRecoverySessionCookie(token string, expiresAt time.Time, secure bool) *http.Cookie {
	c := recoverySessionCookieFor(token, secure)
	c.Expires = expiresAt
	return c
}

// RecoverySessionToken returns the support recovery session token that r carries, or "" when it carries none.
func RecoverySessionToken(r *http.Request, secure bool) string {
	c, err := r.Cookie(RecoverySessionCookieName(secure))
	if err != nil {
		return ""
	}
	return c.Value
}

// ClearRecoverySessionCookie removes the support recovery session cookie.
func ClearRecoverySessionCookie(w http.ResponseWriter, secure bool) {
	c := recoverySessionCookieFor("", secure)
	c.MaxAge = -1
	http.SetCookie(w, c)
}

func recoverySessionCookieFor(value string, secure bool) *http.Cookie {
	c := hostCookie(recoverySessionCookie, value, secure)
	c.SameSite = http.SameSiteStrictMode
	return c
}
