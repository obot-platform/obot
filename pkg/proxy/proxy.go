package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/obot-platform/obot/pkg/accesstoken"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/gateway/server/dispatcher"
	"github.com/obot-platform/obot/pkg/system"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
)

const (
	CurrentAuthProviderCookie  = "current_auth_provider"
	ObotAccessTokenCookie      = "obot_access_token"
	ObotAuthProviderQueryParam = "obot-auth-provider"
	// loginRestartedCookie marks a login that was restarted because its callback arrived without
	// CurrentAuthProviderCookie, so that a second such callback fails instead of restarting again.
	loginRestartedCookie = "obot_login_restarted"
)

var (
	ErrInvalidSession = errors.New("invalid session")
)

type authProviderDispatcher interface {
	GetConfiguredAuthProvider(ctx context.Context) (string, error)
	GetStagedAuthProvider(ctx context.Context) (string, error)
	LoginableAuthProvider(ctx context.Context, r *http.Request, name string) (bool, error)
	URLForAuthProvider(ctx context.Context, namespace, authProviderName string) (url.URL, error)
	GroupIDPrefixForAuthProvider(ctx context.Context, namespace, authProviderName string) (string, error)
}

type Manager struct {
	dispatcher authProviderDispatcher
	// trustedOrigins are the origins of Obot's server and UI URLs, whose pages may send a user to sign out.
	trustedOrigins map[string]bool
	// secureCookies matches the Secure attribute of the cookies that Obot sets, so that clearing one replaces it.
	secureCookies   bool
	recoverySignOut func(http.ResponseWriter, *http.Request, user.Info) bool
}

type Proxy struct {
	proxy                               *httputil.ReverseProxy
	url, name, namespace, groupIDPrefix string
}

// serializableRequest represents an HTTP request that can be serialized for authentication flows
type serializableRequest struct {
	Method string              `json:"method"`
	URL    string              `json:"url"`
	Header map[string][]string `json:"header"`
}

// serializableState represents the authentication state returned from auth providers
type serializableState struct {
	ExpiresOn             *time.Time `json:"expiresOn"`
	AccessToken           string     `json:"accessToken"`
	PreferredUsername     string     `json:"preferredUsername"`
	User                  string     `json:"user"`
	Email                 string     `json:"email"`
	SetCookies            []string   `json:"setCookies"`
	RequirePasswordChange bool       `json:"requirePasswordChange"`
}

// NewProxyManager returns a Manager that serves the auth providers' /oauth2/ routes. A sign-out that another site
// starts is refused unless it comes from serverURL or uiURL.
func NewProxyManager(dispatcher *dispatcher.Dispatcher, serverURL, uiURL string) *Manager {
	m := &Manager{
		dispatcher:     dispatcher,
		trustedOrigins: make(map[string]bool, 2),
		secureCookies:  strings.HasPrefix(serverURL, "https://"),
	}
	for _, origin := range auth.TrustedOrigins(serverURL, uiURL) {
		m.trustedOrigins[origin] = true
	}

	return m
}

// forgedSignOut reports whether r is a sign-out that a page outside Obot made the browser send. Sign-out is a GET, so
// the cross-origin check on state-changing requests does not cover it, and a browser sends the session cookie when any
// site navigates to it, or, for a same-site page, even from a fetch.
//
// Sec-Fetch-Site tells these apart: "same-origin" comes from Obot's own pages, and "none" from the user typing or
// bookmarking the URL. A same-site or cross-site request is still allowed when its Referer is one of Obot's own URLs,
// such as a UI served from its own hostname, or when it ends a setup login (see auth.SetupLoginCookieName), whose
// redirects began at the identity provider. A request without Sec-Fetch-Site is allowed, because an older browser or a
// non-browser client cannot be told apart from a forged one.
func (pm *Manager) forgedSignOut(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-site", "cross-site":
	default:
		return false
	}
	if auth.HasSetupLoginCookie(r, pm.secureCookies) {
		return false
	}
	// TrustedOrigins never contains "", so a missing or invalid Referer is not trusted.
	return !pm.trustedOrigins[auth.OriginOf(r.Header.Get("Referer"))]
}

func (pm *Manager) SetRecoverySignOut(signOut func(http.ResponseWriter, *http.Request, user.Info) bool) {
	pm.recoverySignOut = signOut
}

func (pm *Manager) AuthenticateRequest(req *http.Request) (*authenticator.Response, bool, error) {
	// Check for the access token cookie.
	// This authenticator requires the cookie in order to authenticate any users.
	if _, err := req.Cookie(ObotAccessTokenCookie); errors.Is(err, http.ErrNoCookie) {
		return nil, false, nil
	}

	configuredProvider, err := pm.dispatcher.GetConfiguredAuthProvider(req.Context())
	if err != nil {
		return nil, false, err
	} else if configuredProvider == "" {
		// No provider is configured, but the user has a session cookie.
		// Probably the old provider was deconfigured.
		return nil, false, ErrInvalidSession
	}

	proxy, err := pm.createProxy(req.Context(), system.DefaultNamespace+"/"+configuredProvider)
	if err != nil {
		return nil, false, err
	}

	return proxy.authenticateRequest(req)
}

// VerificationLegs sends the round trip's /oauth2/ requests straight to the staged provider.
func (pm *Manager) VerificationLegs() authenticator.Request {
	return authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
		if !strings.HasPrefix(req.URL.Path, "/oauth2/") || req.URL.Path == "/oauth2/sign_out" {
			return nil, false, nil
		}
		if pm.verificationRequest(req) == "" {
			return nil, false, nil
		}
		return authn.Anonymous{}.AuthenticateRequest(req)
	})
}

// VerificationAuthenticator checks the session against the staged provider first.
func (pm *Manager) VerificationAuthenticator() authenticator.Request {
	return authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
		if _, err := req.Cookie(ObotAccessTokenCookie); err != nil {
			return nil, false, nil
		}
		staged := pm.verificationRequest(req)
		if staged == "" {
			return nil, false, nil
		}

		proxy, err := pm.createProxy(req.Context(), staged)
		if err != nil {
			return nil, false, err
		}

		resp, ok, err := proxy.authenticateRequest(req)
		if errors.Is(err, ErrInvalidSession) {
			return nil, false, nil
		} else if err != nil && !strings.HasPrefix(req.URL.Path, "/oauth2/") {
			// Don't let a broken staged provider break other requests.
			slog.Warn("Staged auth provider failed to authenticate a verification request; falling back to the configured provider", "path", req.URL.Path, "error", err)
			return nil, false, nil
		}
		return resp, ok, err
	})
}

func (pm *Manager) verificationRequest(req *http.Request) string {
	if auth.HasHeaderCredential(req) {
		return ""
	}
	return pm.stagedVerificationProvider(req)
}

func overridesVerificationPin(r *http.Request, verification string) bool {
	if verification == "" || r.URL.Path != "/oauth2/start" {
		return false
	}

	requested := r.URL.Query().Get(ObotAuthProviderQueryParam)
	return requested != "" && requested != verification
}

func (pm *Manager) HandlerFunc(ctx api.Context) error {
	pm.ServeHTTP(ctx.User, ctx.ResponseWriter, ctx.Request)
	return nil
}

// stagedVerificationProvider returns the staged provider when this request belongs to a
// verification round trip, and "" otherwise. The round trip is identified by the verify cookie
// rather than a query parameter because a provider's own login pages redirect through paths that
// name no provider of their own.
func (pm *Manager) stagedVerificationProvider(r *http.Request) string {
	if cookie, err := r.Cookie(auth.AuthProviderVerifyCookie); err != nil || cookie.Value == "" {
		return ""
	}

	staged, err := pm.dispatcher.GetStagedAuthProvider(r.Context())
	if err != nil || staged == "" {
		return ""
	}

	// LoginableAuthProvider re-checks that cookie against an open verification, so a stale or
	// forged one cannot turn the staged provider into a login path of its own.
	loginable, err := pm.dispatcher.LoginableAuthProvider(r.Context(), r, staged)
	if err != nil || !loginable {
		return ""
	}

	return system.DefaultNamespace + "/" + staged
}

func clearCurrentAuthProviderCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:   CurrentAuthProviderCookie,
		Value:  "",
		Path:   "/",
		MaxAge: -1,
	})
}

func clearLoginRestartedCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:   loginRestartedCookie,
		Value:  "",
		Path:   "/oauth2/callback",
		MaxAge: -1,
	})
}

func (pm *Manager) ServeHTTP(user user.Info, w http.ResponseWriter, r *http.Request) {
	// If the proxy manager is not set up, just redirect the user.
	// This can happen when auth is disabled.
	if pm == nil {
		http.Redirect(w, r, auth.SafeRedirectPath(r.URL.Query().Get("rd")), http.StatusFound)
		return
	}

	if r.URL.Path == "/oauth2/sign_out" {
		if pm.forgedSignOut(r) {
			slog.Warn("Rejected a sign-out that another site started",
				"secFetchSite", r.Header.Get("Sec-Fetch-Site"), "referer", auth.OriginOf(r.Header.Get("Referer")))
			http.Error(w, "Sign-out must be started from Obot. Use the Log out button instead.", http.StatusForbidden)
			return
		}
		// Signing out ends any setup login, so its marker must not outlive it and let a later sign-out through.
		if auth.HasSetupLoginCookie(r, pm.secureCookies) {
			auth.ClearSetupLoginCookie(w, pm.secureCookies)
		}
		if pm.recoverySignOut != nil && pm.recoverySignOut(w, r, user) {
			return
		}
	}

	// Determine which auth provider to use.
	var (
		provider string
		err      error
	)
	verification := pm.stagedVerificationProvider(r)

	if overridesVerificationPin(r, verification) {
		auth.ClearAuthProviderVerifyCookie(w)
		verification = ""
	}

	if verification != "" {
		// A verification deliberately signs in through a provider other than the caller's, so it is
		// the only case where the provider a request names beats the one its session uses.
		provider = verification
		if r.URL.Path == "/oauth2/callback" {
			clearCurrentAuthProviderCookie(w)
		}
	} else if len(user.GetExtra()["auth_provider_name"]) > 0 && len(user.GetExtra()["auth_provider_namespace"]) > 0 {
		provider = fmt.Sprintf("%s/%s", user.GetExtra()["auth_provider_namespace"][0], user.GetExtra()["auth_provider_name"][0])
	} else if r.URL.Path == "/oauth2/callback" {
		// Check for the current auth provider cookie.
		if cookie, err := r.Cookie(CurrentAuthProviderCookie); err == nil {
			provider = cookie.Value

			// Now delete the current auth provider cookie so that it doesn't interfere with anything.
			clearCurrentAuthProviderCookie(w)
			clearLoginRestartedCookie(w)
		} else if cookie, err := r.Cookie(loginRestartedCookie); err != nil || cookie.Value != "true" {
			// The callback belongs to no login that Obot started here: one the identity provider
			// started itself, such as from an app tile, one that outlived the cookie, or one finished
			// in another browser. Restart the login from Obot, so that it can complete.
			http.SetCookie(w, &http.Cookie{
				Name:     loginRestartedCookie,
				Value:    "true",
				Path:     "/oauth2/callback",
				MaxAge:   60 * 15,
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
			})
			http.Redirect(w, r, "/oauth2/start?rd=%2F", http.StatusFound)
			return
		} else {
			// The login was already restarted once and still came back without the cookie.
			clearLoginRestartedCookie(w)
			http.Error(w, "Login could not be completed. Please start again from the Obot login page.", http.StatusUnauthorized)
			return
		}
	} else if param := r.URL.Query().Get(ObotAuthProviderQueryParam); param != "" {
		// If the provider is set in the query params, use that.
		provider = param
	}

	// Keep fallback sign-out redirects within Obot when no provider can handle the request.
	rdParam := auth.SafeRedirectPath(r.URL.Query().Get("rd"))

	// If no provider is set, just use the alphabetically first provider.
	if provider == "" {
		configuredProvider, err := pm.dispatcher.GetConfiguredAuthProvider(r.Context())
		if err != nil {
			http.Error(w, fmt.Sprintf("failed to get configured auth provider: %v", err), http.StatusInternalServerError)
			return
		}
		if configuredProvider == "" {
			// There aren't any auth providers configured. Return an error, unless the user is signing out, in which case, just redirect.
			if r.URL.Path == "/oauth2/sign_out" {
				http.Redirect(w, r, rdParam, http.StatusFound)
				return
			}

			http.Error(w, "no auth providers configured", http.StatusBadRequest)
			return
		}

		provider = system.DefaultNamespace + "/" + configuredProvider
	} else {
		namespace, name, _ := strings.Cut(provider, "/")
		if namespace == "" || name == "" {
			http.Error(w, "invalid auth provider:"+provider, http.StatusBadRequest)
			return
		}

		// Check if the provider is configured.
		loginable, err := pm.dispatcher.LoginableAuthProvider(r.Context(), r, name)
		if err != nil {
			http.Error(w, fmt.Sprintf("failed to get configured auth provider: %v", err), http.StatusInternalServerError)
			return
		}
		if !loginable {
			http.Error(w, "auth provider not configured: "+provider, http.StatusBadRequest)
			return
		}
	}

	proxy, err := pm.createProxy(r.Context(), provider)
	if err != nil {
		if r.URL.Path != "/oauth2/sign_out" {
			http.Error(w, fmt.Sprintf("failed to create proxy: %v", err), http.StatusInternalServerError)
		} else {
			// If the user is signing out, and we failed to start the proxy,
			// it's probably because their auth provider got deconfigured.
			// Just redirect them to where they are supposed to go.
			http.Redirect(w, r, rdParam, http.StatusFound)
		}
		return
	}

	// If this is a sign in request, set the "current_auth_provider" cookie.
	if r.URL.Path == "/oauth2/start" {
		http.SetCookie(w, &http.Cookie{
			Name:   CurrentAuthProviderCookie,
			Value:  provider,
			Path:   "/oauth2/callback",
			MaxAge: 60 * 15, // 15 minutes should be plenty of time to do oauth
		})
	}

	slog.Info("forwarding request to provider", "path", r.URL.Path, "provider", provider)

	proxy.serveHTTP(w, r)
}

func (pm *Manager) createProxy(ctx context.Context, provider string) (*Proxy, error) {
	parts := strings.Split(provider, "/")
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid provider: %s", provider)
	}

	providerURL, err := pm.dispatcher.URLForAuthProvider(ctx, parts[0], parts[1])
	if err != nil {
		return nil, err
	}
	groupIDPrefix, err := pm.dispatcher.GroupIDPrefixForAuthProvider(ctx, parts[0], parts[1])
	if err != nil {
		return nil, err
	}

	return newProxy(parts[0], parts[1], providerURL.String(), groupIDPrefix)
}

func newProxy(providerNamespace, providerName, providerURL, groupIDPrefix string) (*Proxy, error) {
	u, err := url.Parse(providerURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse provider URL: %w", err)
	}

	return &Proxy{
		proxy:         httputil.NewSingleHostReverseProxy(u),
		url:           providerURL,
		name:          providerName,
		namespace:     providerNamespace,
		groupIDPrefix: groupIDPrefix,
	}, nil
}

func (p *Proxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// Make sure the path is something that we expect.
	switch r.URL.Path {
	case "/oauth2/start":
	case "/oauth2/redirect":
	case "/oauth2/sign_out":
	case "/oauth2/callback":
	default:
		if !isOAuth2StaticAsset(r.URL.Path) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
	}

	p.proxy.ServeHTTP(w, r)
}

func isOAuth2StaticAsset(urlPath string) bool {
	return strings.HasPrefix(urlPath, "/oauth2/static/") &&
		!strings.HasSuffix(urlPath, "/") &&
		path.Clean(urlPath) == urlPath
}

func (p *Proxy) authenticateRequest(req *http.Request) (*authenticator.Response, bool, error) {
	sr := serializableRequest{
		Method: req.Method,
		URL:    req.URL.String(),
		Header: req.Header,
	}

	srJSON, err := json.Marshal(sr)
	if err != nil {
		return nil, false, err
	}

	ctx, cancel := context.WithTimeout(req.Context(), 15*time.Second)
	defer cancel()

	stateRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url+"/obot-get-state", strings.NewReader(string(srJSON)))
	if err != nil {
		return nil, false, err
	}

	stateResponse, err := http.DefaultClient.Do(stateRequest)
	if err != nil {
		return nil, false, err
	}
	defer stateResponse.Body.Close()
	body, err := io.ReadAll(stateResponse.Body)
	if err != nil {
		return nil, false, err
	}

	if err = checkStateResponse(stateResponse.StatusCode, body); err != nil {
		return nil, false, err
	}

	var ss serializableState
	if err = json.Unmarshal(body, &ss); err != nil {
		return nil, false, err
	}

	userName := getUsername(p.name, ss)
	u := &user.DefaultInfo{
		UID:  ss.User,
		Name: userName,
		Extra: map[string][]string{
			"email":                   {ss.Email},
			"auth_provider_name":      {p.name},
			"auth_provider_namespace": {p.namespace},
			"auth_provider_user_id":   {ss.User},
		},
	}
	if ss.RequirePasswordChange {
		u.Extra["password_change_required"] = []string{"true"}
	}

	if len(ss.SetCookies) != 0 {
		// This is set if the auth provider needed to refresh the token.
		u.Extra["set-cookies"] = ss.SetCookies
	}

	// Put the access token and provider metadata on the context so that the profile icon and group
	// info can be fetched and validated.
	providerContext := accesstoken.ContextWithAccessToken(req.Context(), ss.AccessToken)
	providerContext = auth.ContextWithProviderURL(providerContext, p.url)
	providerContext = auth.ContextWithProviderGroupIDPrefix(providerContext, p.groupIDPrefix)
	*req = *req.WithContext(providerContext)

	return &authenticator.Response{
		User: u,
	}, true, nil
}

// checkStateResponse returns ErrInvalidSession if an auth provider's /obot-get-state response says that the session
// can no longer be used, so that the session cookie is cleared, and an error for any other unsuccessful response.
func checkStateResponse(statusCode int, body []byte) error {
	if statusCode == http.StatusOK {
		return nil
	}

	// Providers report a session they could not refresh with a 401.
	if statusCode == http.StatusUnauthorized {
		return ErrInvalidSession
	}

	// Older providers report every failure as a 500, so the invalid session cases are recognized by their message.
	if statusCode == http.StatusInternalServerError {
		for _, msg := range []string{
			"record not found",
			"session ticket cookie failed validation",
			"cookie signature not valid",
			"refreshing token returned 401",
			"refreshing token returned 403",
		} {
			if strings.Contains(string(body), msg) {
				return ErrInvalidSession
			}
		}
	}

	// The body can hold provider internals, and the error is shown to the client, so the body is only logged.
	slog.Error("Auth provider failed to get session state", "status", statusCode, "body", strings.TrimSpace(string(body)))
	return fmt.Errorf("auth provider failed to get session state (status %d)", statusCode)
}

// Important: do not change the order of these checks.
// We rely on the preferred username from GitHub being the user ID in the sessions table.
// See pkg/gateway/server/logout_all.go for more details, as well as the GitHub auth provider code.
func getUsername(providerName string, ss serializableState) string {
	if providerName == "github-auth-provider" {
		return ss.PreferredUsername
	}

	userName := ss.User
	if userName == "" {
		userName = ss.Email
	}

	return userName
}
