package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/auth"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/proxy"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"k8s.io/apiserver/pkg/authentication/authenticator"
)

type failingAuthenticator struct {
	err error
}

func (f failingAuthenticator) AuthenticateRequest(*http.Request) (*authenticator.Response, bool, error) {
	return nil, false, f.err
}

func TestWrapRefusesInactiveAndUnverifiableUsers(t *testing.T) {
	denied := &gclient.UserAccessDeniedError{
		UserID: 7,
		Status: types2.UserStatusDisabled,
	}
	lookup := &gclient.UserAccessLookupError{
		UserID: 7,
		Err:    errors.New("database unavailable"),
	}
	agentDenied := &gclient.AgentAccessDeniedError{
		AgentID: 7,
		Status:  types2.UserStatusDisabled,
	}
	agentLookup := &gclient.AgentAccessLookupError{
		AgentID: 7,
		Err:     errors.New("database unavailable"),
	}

	const pageAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

	for _, tt := range []struct {
		name string
		err  error
		// path is the request's path, /api/me unless set, and accept its Accept header.
		path            string
		accept          string
		wantStatus      int
		wantBody        string
		wantLocation    string
		wantCookieReset bool
		// wantInactiveCookie is set when the response tells the login page that the account is not active.
		wantInactiveCookie bool
	}{
		{
			name:            "denied by the admission check",
			err:             denied,
			wantStatus:      http.StatusForbidden,
			wantBody:        gclient.AccountNotActiveMessage,
			wantCookieReset: true,
		},
		{
			name:            "denied by an authenticator inside the chain",
			err:             utilerrors.NewAggregate([]error{utilerrors.NewAggregate([]error{errors.New("declined"), denied})}),
			wantStatus:      http.StatusForbidden,
			wantBody:        gclient.AccountNotActiveMessage,
			wantCookieReset: true,
		},
		{
			name:               "a page load denied by the admission check goes to the login page, which says why",
			err:                denied,
			path:               "/mcp-servers",
			accept:             pageAccept,
			wantStatus:         http.StatusFound,
			wantLocation:       accountInactiveLoginPath,
			wantCookieReset:    true,
			wantInactiveCookie: true,
		},
		{
			name:            "the login page is refused as text rather than redirected again",
			err:             denied,
			path:            accountInactiveLoginPath,
			accept:          pageAccept,
			wantStatus:      http.StatusForbidden,
			wantBody:        gclient.AccountNotActiveMessage,
			wantCookieReset: true,
		},
		{
			name:            "an asset load denied by the admission check",
			err:             denied,
			path:            "/_app/immutable/entry/app.js",
			accept:          "*/*",
			wantStatus:      http.StatusForbidden,
			wantBody:        gclient.AccountNotActiveMessage,
			wantCookieReset: true,
		},
		{
			name:            "an API call from a page denied by the admission check",
			err:             denied,
			accept:          pageAccept,
			wantStatus:      http.StatusForbidden,
			wantBody:        gclient.AccountNotActiveMessage,
			wantCookieReset: true,
		},
		{
			name:       "user status could not be read",
			err:        utilerrors.NewAggregate([]error{lookup}),
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   "Unable to verify account status",
		},
		{
			name:       "agent denied by an authenticator inside the chain",
			err:        utilerrors.NewAggregate([]error{utilerrors.NewAggregate([]error{errors.New("declined"), agentDenied})}),
			path:       "/mcp-connect/vmcp1",
			wantStatus: http.StatusForbidden,
			wantBody:   gclient.AgentNotActiveMessage,
		},
		{
			// An agent has no browser session or login page, so it is refused as text, whatever it accepts.
			name:       "agent denied on a page load",
			err:        agentDenied,
			path:       "/mcp-servers",
			accept:     pageAccept,
			wantStatus: http.StatusForbidden,
			wantBody:   gclient.AgentNotActiveMessage,
		},
		{
			name:       "agent status could not be read",
			err:        utilerrors.NewAggregate([]error{agentLookup}),
			path:       "/api/llm-proxy/v1/models",
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   "Unable to verify agent status",
		},
		{
			name:       "other authentication failure",
			err:        errors.New("bad credentials"),
			wantStatus: http.StatusUnauthorized,
			wantBody:   "bad credentials",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{
				authenticator: authn.NewAuthenticator(failingAuthenticator{
					err: tt.err,
				}),
			}
			handler := s.Wrap(func(api.Context) error {
				t.Fatal("the handler ran for an unauthenticated request")
				return nil
			})

			path := tt.path
			if path == "" {
				path = "/api/me"
			}
			req := httptest.NewRequest(http.MethodGet, path, nil)
			if tt.accept != "" {
				req.Header.Set("Accept", tt.accept)
			}
			rec := httptest.NewRecorder()
			handler(rec, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("body = %q, want it to contain %q", rec.Body.String(), tt.wantBody)
			}
			if location := rec.Header().Get("Location"); location != tt.wantLocation {
				t.Errorf("Location = %q, want %q", location, tt.wantLocation)
			}

			var cookieReset, inactiveCookie bool
			for _, cookie := range rec.Result().Cookies() {
				if cookie.Name == proxy.ObotAccessTokenCookie && cookie.MaxAge < 0 {
					cookieReset = true
				}
				if cookie.Name == accountInactiveCookie && cookie.Value == "true" && cookie.MaxAge > 0 {
					inactiveCookie = true
				}
			}
			if cookieReset != tt.wantCookieReset {
				t.Errorf("session cookie cleared = %v, want %v", cookieReset, tt.wantCookieReset)
			}
			if inactiveCookie != tt.wantInactiveCookie {
				t.Errorf("account inactive cookie set = %v, want %v", inactiveCookie, tt.wantInactiveCookie)
			}
		})
	}
}

// TestWrapClearsTheRecoverySessionOfADisabledUser checks that refusing a disabled user also clears the support recovery
// cookie under the name, and with the attributes, that the server URL gives it, so that the browser deletes it.
func TestWrapClearsTheRecoverySessionOfADisabledUser(t *testing.T) {
	const pageAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

	for _, tt := range []struct {
		name         string
		baseURL      string
		path         string
		accept       string
		wantStatus   int
		wantCookie   string
		wantSecure   bool
		wantLocation string
	}{
		{
			name:       "an API call over https",
			baseURL:    "https://obot.example.ai",
			path:       "/api/me",
			wantStatus: http.StatusForbidden,
			wantCookie: auth.RecoverySessionCookieName(true),
			wantSecure: true,
		},
		{
			name:         "a page load over https",
			baseURL:      "https://obot.example.ai",
			path:         "/identity-access",
			accept:       pageAccept,
			wantStatus:   http.StatusFound,
			wantCookie:   auth.RecoverySessionCookieName(true),
			wantSecure:   true,
			wantLocation: accountInactiveLoginPath,
		},
		{
			name:       "an API call over http",
			baseURL:    "http://localhost:8080",
			path:       "/api/me",
			wantStatus: http.StatusForbidden,
			wantCookie: auth.RecoverySessionCookieName(false),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{
				baseURL: tt.baseURL,
				authenticator: authn.NewAuthenticator(failingAuthenticator{
					err: &gclient.UserAccessDeniedError{
						UserID: 7,
						Status: types2.UserStatusDisabled,
					},
				}),
			}
			handler := s.Wrap(func(api.Context) error {
				t.Fatal("the handler ran for a disabled user")
				return nil
			})

			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.accept != "" {
				req.Header.Set("Accept", tt.accept)
			}
			rec := httptest.NewRecorder()
			handler(rec, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if location := rec.Header().Get("Location"); location != tt.wantLocation {
				t.Errorf("Location = %q, want %q", location, tt.wantLocation)
			}

			var cleared *http.Cookie
			for _, cookie := range rec.Result().Cookies() {
				if cookie.Name == tt.wantCookie {
					cleared = cookie
				}
			}
			if cleared == nil {
				t.Fatalf("no %s cookie was set, want it cleared", tt.wantCookie)
			}
			if cleared.MaxAge >= 0 || cleared.Value != "" {
				t.Errorf("%s cookie MaxAge = %d, value = %q; want it cleared", tt.wantCookie, cleared.MaxAge, cleared.Value)
			}
			if cleared.Path != "/" || cleared.Secure != tt.wantSecure {
				t.Errorf("%s cookie Path = %q, Secure = %v; want /, %v", tt.wantCookie, cleared.Path, cleared.Secure, tt.wantSecure)
			}
		})
	}
}

func TestWrapSignsOutRestrictedUsers(t *testing.T) {
	const pageAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

	for _, tt := range []struct {
		name         string
		path         string
		accept       string
		wantStatus   int
		wantLocation string
	}{
		{
			name:       "an API call is refused, and its page follows the cookie to the login page",
			path:       "/api/me",
			wantStatus: http.StatusPaymentRequired,
		},
		{
			name:         "a page load goes to the login page, which says why",
			path:         "/mcp-servers",
			accept:       pageAccept,
			wantStatus:   http.StatusFound,
			wantLocation: restrictedLoginPath,
		},
		{
			name:       "the login page is refused as text rather than redirected again",
			path:       restrictedLoginPath,
			accept:     pageAccept,
			wantStatus: http.StatusPaymentRequired,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{
				authenticator: authn.NewAuthenticator(failingAuthenticator{
					err: utilerrors.NewAggregate([]error{authn.ErrRestricted}),
				}),
			}
			handler := s.Wrap(func(api.Context) error {
				t.Fatal("the handler ran for a restricted user")
				return nil
			})

			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.accept != "" {
				req.Header.Set("Accept", tt.accept)
			}
			rec := httptest.NewRecorder()
			handler(rec, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if location := rec.Header().Get("Location"); location != tt.wantLocation {
				t.Errorf("Location = %q, want %q", location, tt.wantLocation)
			}
			if tt.wantStatus == http.StatusPaymentRequired && !strings.Contains(rec.Body.String(), authn.ErrRestricted.Message) {
				t.Errorf("body = %q, want it to say why", rec.Body.String())
			}

			var cookieReset, restricted bool
			for _, cookie := range rec.Result().Cookies() {
				if cookie.Name == proxy.ObotAccessTokenCookie && cookie.MaxAge < 0 {
					cookieReset = true
				}
				if cookie.Name == restrictedCookie && cookie.Value == "true" && cookie.MaxAge > 0 {
					restricted = true
				}
			}
			if !cookieReset || !restricted {
				t.Errorf("session cookie cleared = %v, restricted cookie set = %v, want both", cookieReset, restricted)
			}
		})
	}
}

// LLM API clients only understand errors in their API's format, so failures on the LLM proxy
// are written in the format of the request, OpenAI's or Anthropic's.
func TestWrapWritesLLMProxyErrorsInTheRequestFormat(t *testing.T) {
	s := &Server{
		authenticator: authn.NewAuthenticator(failingAuthenticator{err: errors.New("bad credentials")}),
	}
	handler := s.Wrap(func(api.Context) error {
		t.Fatal("the handler ran for an unauthenticated request")
		return nil
	})
	for path, want := range map[string]string{
		"/api/llm-proxy/v1/chat/completions": `{"error":{"code":null,"message":"bad credentials","param":null,"type":"authentication_error"}}`,
		"/api/llm-proxy/v1/messages":         `{"error":{"message":"bad credentials","type":"authentication_error"},"type":"error"}`,
	} {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: got %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		if got := strings.TrimSpace(rec.Body.String()); got != want {
			t.Errorf("%s: body %s, want %s", path, got, want)
		}
	}
}
