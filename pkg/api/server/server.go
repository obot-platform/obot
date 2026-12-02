package server

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/server/audit"
	"github.com/obot-platform/obot/pkg/api/server/ratelimiter"
	"github.com/obot-platform/obot/pkg/api/server/requestinfo"
	"github.com/obot-platform/obot/pkg/auth"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/i18n"
	"github.com/obot-platform/obot/pkg/license"
	"github.com/obot-platform/obot/pkg/llm"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/proxy"
	"github.com/obot-platform/obot/pkg/scim"
	"github.com/obot-platform/obot/pkg/storage"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
)

const (
	// accountInactiveLoginPath is the login page that a refused page load is sent to, with accountInactiveCookie. Its
	// parameter tells a refused load of the login page itself apart, which is not sent there again.
	accountInactiveLoginPath = "/?inactive=true"
	// accountInactiveCookie tells the login page that its visitor's account is not active. The UI's root layout reads
	// and clears it (ACCOUNT_INACTIVE_COOKIE in ui/user/src/routes/+layout.ts).
	accountInactiveCookie = "obot_account_inactive"
	// restrictedLoginPath is the login page that a page load refused while the environment is restricted is sent to,
	// with restrictedCookie. Its parameter tells a refused load of the login page itself apart, which isn't sent there
	// again.
	restrictedLoginPath = "/?restricted=true"
	// restrictedCookie tells the login page that its visitor was signed out because the environment is restricted. The
	// UI reads and clears it (ENVIRONMENT_RESTRICTED_COOKIE in ui/user/src/lib/constants.ts).
	restrictedCookie = "obot_environment_restricted"
)

type Server struct {
	storageClient           storage.Client
	gatewayClient           *gclient.Client
	localK8sClient          kclient.Client
	obotNamespace           string
	authenticator           *authn.Authenticator
	authorizer              *authz.Authorizer
	proxyManager            *proxy.Manager
	auditLogger             audit.Logger
	rateLimiter             *ratelimiter.RateLimiter
	baseURL                 string
	mcpOAuthScope           string
	providerEntitlementGate *license.ProviderEntitlementGate
	// crossOrigin rejects cross-origin requests that a browser authenticated on its own. See rejectCrossOrigin.
	crossOrigin *crossOriginGuard
	// devUI is set when the UI is served by the Vite dev server (dev mode).
	devUI bool

	mux         *http.ServeMux
	otelHandler http.Handler
	middleware  []func(api.HandlerFunc) api.HandlerFunc
	// scimHandler serves the SCIM endpoint, which HandleSCIM sets.
	scimHandler http.Handler
}

type headersResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

type responseWriter struct {
	http.ResponseWriter
	auditEntry  audit.LogEntry
	auditLogger audit.Logger
	logged      bool
}

// tracingResponseWriter retains the writer below OTel's error-discarding Flush hook.
type tracingResponseWriter struct {
	http.ResponseWriter
	original    http.ResponseWriter
	wroteHeader bool
}

func NewServer(storageClient storage.Client, gatewayClient *gclient.Client, localK8sClient kclient.Client, obotNamespace string, authn *authn.Authenticator, authz *authz.Authorizer, proxyManager *proxy.Manager, auditLogger audit.Logger, rateLimiter *ratelimiter.RateLimiter, baseURL, uiURL string, oauthScopesSupported []string, entitlementProvider gclient.EntitlementProvider) *Server {
	var scope string
	if len(oauthScopesSupported) > 0 {
		scope = fmt.Sprintf(", scope=\"%s\"", strings.Join(oauthScopesSupported, " "))
	}
	s := &Server{
		storageClient:           storageClient,
		gatewayClient:           gatewayClient,
		localK8sClient:          localK8sClient,
		obotNamespace:           obotNamespace,
		authenticator:           authn,
		authorizer:              authz,
		proxyManager:            proxyManager,
		baseURL:                 baseURL + "/api",
		mcpOAuthScope:           scope,
		auditLogger:             auditLogger,
		rateLimiter:             rateLimiter,
		mux:                     http.NewServeMux(),
		providerEntitlementGate: license.NewProviderEntitlementGate(entitlementProvider, storageClient),
		crossOrigin:             newCrossOriginGuard(baseURL, uiURL),
	}
	s.otelHandler = traced(s.mux)
	return s
}

// authenticationError finds an error of type T in an error from the authenticator chain. The chain's unions
// aggregate their members' errors without unwrapping them, so errors.As alone cannot see through them.
func authenticationError[T error](err error) (T, bool) {
	if target, ok := errors.AsType[T](err); ok {
		return target, true
	}
	if aggregate, ok := errors.AsType[utilerrors.Aggregate](err); ok {
		for _, err := range aggregate.Errors() {
			if target, ok := authenticationError[T](err); ok {
				return target, true
			}
		}
	}
	var zero T
	return zero, false
}

func (s *Server) HandleFunc(pattern string, f api.HandlerFunc) {
	for _, middleware := range slices.Backward(s.middleware) {
		f = middleware(f)
	}
	s.mux.Handle(pattern, s.Wrap(f))
}

// WithMiddleware shares the server's mux and services, applying middleware only to
// routes registered through the returned server. Parent middleware runs first.
func (s *Server) WithMiddleware(middleware ...func(api.HandlerFunc) api.HandlerFunc) *Server {
	scoped := *s
	scoped.middleware = append(slices.Clone(s.middleware), middleware...)
	return &scoped
}

// HandleSCIM serves the SCIM endpoint with f. SCIM requests bypass the mux, which would answer the base URL without a
// trailing slash, and any path it would clean, such as one with a doubled slash, with a redirect that no SCIM client
// expects, rather than with a SCIM response.
func (s *Server) HandleSCIM(f api.HandlerFunc) {
	wrapped := s.Wrap(f)
	s.scimHandler = traced(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// The password change check and tracing read the pattern that the mux would have matched.
		req.Pattern = scim.PathPrefix
		wrapped(rw, req)
	}))
}

func (s *Server) HTTPHandle(pattern string, f http.Handler) {
	s.HandleFunc(pattern, func(req api.Context) error {
		f.ServeHTTP(req.ResponseWriter, req.Request)
		return nil
	})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.scimHandler != nil {
		if scim.IsSCIMPath(r.URL.Path) {
			s.scimHandler.ServeHTTP(w, r)
			return
		}
		// A path that is a SCIM path only once cleaned, such as one that a server URL with a trailing slash leaves
		// beginning with a doubled slash, would get the mux's redirect to the cleaned path. It is served as that path.
		if cleaned := path.Clean(r.URL.Path); scim.IsSCIMPath(cleaned) {
			r = r.Clone(r.Context())
			r.URL.Path = cleaned
			r.URL.RawPath = ""
			s.scimHandler.ServeHTTP(w, r)
			return
		}
	}
	s.otelHandler.ServeHTTP(w, r)
}

// traced traces the requests that h serves, other than health checks and static assets.
func traced(h http.Handler) http.Handler {
	handler := otelhttp.NewHandler(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// OTel's httpsnoop wrapper exposes the original writer through Unwrap.
			original := w.(interface{ Unwrap() http.ResponseWriter }).Unwrap()
			h.ServeHTTP(&tracingResponseWriter{ResponseWriter: w, original: original}, r)
		}),
		"obot/http",
		otelhttp.WithSpanNameFormatter(func(operation string, r *http.Request) string {
			if r.Pattern == "" {
				return operation
			}
			return r.Pattern
		}),
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Filter before adding the tracing writer so its Unwrap always refers to OTel.
		if r.URL.Path == "/api/healthz" || authz.IsStaticAssetPath(r.URL.Path) {
			h.ServeHTTP(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	})
}

func (w *tracingResponseWriter) Flush() { _ = w.FlushError() }

func (w *tracingResponseWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *tracingResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *tracingResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	// OTel does not instrument ReaderFrom; copy through Write and hide this method
	// from io.Copy to avoid recursively calling ReadFrom.
	return io.Copy(struct{ io.Writer }{w}, r)
}

func (w *tracingResponseWriter) FlushError() error {
	// Commit through OTel for status accounting, then flush without its void hook.
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.original).Flush()
}

func (w *tracingResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *tracingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func (w *tracingResponseWriter) Push(target string, opts *http.PushOptions) error {
	if p, ok := w.ResponseWriter.(http.Pusher); ok {
		return p.Push(target, opts)
	}
	return http.ErrNotSupported
}

func (s *Server) Wrap(f api.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, req *http.Request) {
		req = req.WithContext(i18n.WithLocale(req.Context(), i18n.Locale(req.Header.Get("Accept-Language"))))
		if strings.HasPrefix(req.URL.Path, "/api/") {
			rw.Header().Add("Vary", "Accept-Language")
		}
		// Ensure security headers and a sane default Content-Type.
		// This wrapper is intentionally applied early so it covers authn/authz
		// errors, registry endpoints, UI, static, and proxy responses.
		rw = &headersResponseWriter{ResponseWriter: rw}

		// SCIM clients understand only SCIM responses, so every failure on a SCIM route is written as one.
		isSCIM := scim.IsSCIMPath(req.URL.Path)
		// LLM API clients and SDKs understand errors in their API's format, so every failure on the
		// LLM proxy is written in the format of the request.
		httpError := http.Error
		if llm.IsProxyPath(req.URL.Path) {
			httpError = func(w http.ResponseWriter, message string, code int) {
				llm.WriteError(w, req, message, code)
			}
		}

		// Checked before authentication, so that a forged request has no effect, such as provisioning the bootstrap
		// user, before it is refused.
		if s.rejectCrossOrigin(req) {
			if isSCIM {
				scim.WriteError(rw, http.StatusForbidden, "cross-origin request rejected")
			} else {
				httpError(rw, "cross-origin request rejected", http.StatusForbidden)
			}
			return
		}

		user, err := s.authenticator.Authenticate(req)
		if err != nil {
			if isSCIM {
				writeSCIMAuthenticationError(rw, err)
				return
			}

			// Clear a failed verification.
			if _, ok := authenticationError[*authn.VerificationError](err); ok {
				auth.ClearAuthProviderVerifyCookie(rw)
			}

			if errors.Is(err, proxy.ErrInvalidSession) {
				// The session is invalid, so tell the browser to delete the cookie so that it won't try it again.
				http.SetCookie(rw, &http.Cookie{
					Name:   proxy.ObotAccessTokenCookie,
					Value:  "",
					Path:   "/",
					MaxAge: -1,
				})
				auth.ClearAuthProviderVerifyCookie(rw)
				// Refresh the page so that the cookie deletes.
				http.Redirect(rw, req, req.URL.String(), http.StatusFound)
				return
			}

			// Check if this is a FetchUserGroupsError which indicates an auth provider configuration issue
			if fetchGroupsErr, ok := authenticationError[*gclient.FetchUserGroupsError](err); ok {
				httpError(rw, fmt.Sprintf("Authentication provider configuration error: %s. Please contact an administrator to fix the auth provider configuration.", fetchGroupsErr.Message), http.StatusInternalServerError)
			} else if denied, ok := authenticationError[*gclient.UserAccessDeniedError](err); ok {
				// End the browser session, so that the login page is reachable and can say why.
				http.SetCookie(rw, &http.Cookie{
					Name:   proxy.ObotAccessTokenCookie,
					Value:  "",
					Path:   "/",
					MaxAge: -1,
				})
				// A browser would show the refusal of a page as a bare text page, and the UI that explains it would
				// never load, so the browser is sent to the login page instead, which says why.
				if isPageLoad(req) && req.URL.String() != accountInactiveLoginPath {
					http.SetCookie(rw, &http.Cookie{
						Name:     accountInactiveCookie,
						Value:    "true",
						Path:     "/",
						MaxAge:   60,
						SameSite: http.SameSiteLaxMode,
					})
					http.Redirect(rw, req, accountInactiveLoginPath, http.StatusFound)
					return
				}
				httpErr := denied.HTTPError()
				httpError(rw, httpErr.Message, httpErr.Code)
			} else if errors.Is(err, authn.ErrRestricted) {
				// Like an inactive account, but the login page says the environment is restricted.
				http.SetCookie(rw, &http.Cookie{
					Name:   proxy.ObotAccessTokenCookie,
					Value:  "",
					Path:   "/",
					MaxAge: -1,
				})
				// An open page follows the cookie to the login page when one of its API calls is refused.
				http.SetCookie(rw, &http.Cookie{
					Name:     restrictedCookie,
					Value:    "true",
					Path:     "/",
					MaxAge:   60,
					SameSite: http.SameSiteLaxMode,
				})
				if isPageLoad(req) && req.URL.String() != restrictedLoginPath {
					http.Redirect(rw, req, restrictedLoginPath, http.StatusFound)
					return
				}
				httpError(rw, authn.ErrRestricted.Message, authn.ErrRestricted.Code)
			} else if lookupErr, ok := authenticationError[*gclient.UserAccessLookupError](err); ok {
				slog.Error("Denied request because the user's status could not be checked", "userID", lookupErr.UserID, "error", lookupErr.Err)
				httpError(rw, "Unable to verify account status. Please try again.", http.StatusServiceUnavailable)
			} else {
				httpError(rw, err.Error(), http.StatusUnauthorized)
			}

			return
		}
		// The admission check let the principal through, so work done for the request can trust its recorded status.
		req = req.WithContext(principal.WithAdmittedPrincipal(req.Context(), user))

		// Skip rate limiting for static assets (JS chunks, CSS, images) to avoid
		// hitting limits during page load when many assets are fetched in parallel.
		if !authz.IsStaticAssetPath(req.URL.Path) {
			if err := s.rateLimiter.ApplyLimit(user, rw, req); err != nil {
				if errors.Is(err, ratelimiter.ErrRateLimitExceeded) {
					// The user has exceeded their rate limit.
					if isSCIM {
						scim.WriteError(rw, http.StatusTooManyRequests, err.Error())
					} else {
						httpError(rw, err.Error(), http.StatusTooManyRequests)
					}
					return
				}

				// There was an error applying the rate limit.
				// Log it and move on so that a failure to apply rate limits doesn't take down the entire API.
				slog.Warn("Failed to apply rate limits", "error", err)
			}
		}

		authenticated := !slices.Contains(user.GetGroups(), authz.UnauthenticatedGroup)
		isAPI := strings.HasPrefix(req.URL.Path, "/api/") && req.URL.Path != "/api/healthz"
		if isAPI || isSCIM {
			// Setup a new response writer for audit logging. Its entries never include the query string or the
			// body, which on SCIM routes can hold identity provider data.
			auditRW := &responseWriter{
				ResponseWriter: rw,
				auditEntry: audit.LogEntry{
					Time:            time.Now(),
					UserID:          user.GetUID(),
					Method:          req.Method,
					Path:            req.URL.Path,
					UserAgent:       req.UserAgent(),
					SourceIP:        requestinfo.GetSourceIP(req),
					Host:            req.Host,
					RecoveryGrantID: principal.RecoveryGrantID(user),
				},
				auditLogger: s.auditLogger,
			}
			rw = auditRW
			req = req.WithContext(audit.WithEntry(req.Context(), &auditRW.auditEntry))
			// Audit net/http's implicit 200 for handlers that write nothing.
			defer auditRW.finish()
		}
		if isAPI {
			// SCIM routes are outside /api/, so a SCIM connection's requests are never recorded as user activity.
			// Recovery isn't customer activity.
			if authenticated && !principal.IsRecovery(user) {
				// Best effort
				if err := s.gatewayClient.AddActivityForToday(req.Context(), user.GetUID()); err != nil {
					slog.Warn("Failed to add activity tracking for user", "user", user.GetName(), "error", err)
				}
			}
		}

		if user.GetExtra()["set-cookies"] != nil {
			for _, setCookie := range user.GetExtra()["set-cookies"] {
				rw.Header().Add("Set-Cookie", setCookie)
			}
		}

		// Enforced after audit logging is installed and refreshed provider cookies are replayed, so
		// rejected probes stay auditable and a cookie refresh is not lost to a blocked operation.
		if cmp.Or(user.GetExtra()["password_change_required"]...) == "true" && !passwordChangeRequestAllowed(req, s.devUI) {
			if req.Pattern != "/" {
				httpError(rw, "password change required", http.StatusForbidden)
			} else {
				rd := req.URL.RequestURI()
				http.Redirect(rw, req, "/change-password?rd="+url.QueryEscape(rd), http.StatusSeeOther)
			}
			return
		}

		// Confine recovery sessions; send page loads to auth providers.
		if principal.IsRecovery(user) && !s.authorizer.RecoveryAllowed(req) {
			if req.Pattern != "/" {
				httpError(rw, "forbidden", http.StatusForbidden)
			} else {
				http.Redirect(rw, req, "/identity-access?view=auth-providers", http.StatusSeeOther)
			}
			return
		}

		var shouldLogError bool
		err = s.providerEntitlementGate.Check(req)
		if err == nil {
			if !s.authorizer.Authorize(req, user) {
				if _, err := req.Cookie(auth.ObotAccessTokenCookie); err == nil && req.URL.Path == "/api/me" {
					// Tell the browser to delete the obot_access_token cookie.
					// If the user tried to access this path and was unauthorized, then something is wrong with their token.
					http.SetCookie(rw, &http.Cookie{
						Name:   auth.ObotAccessTokenCookie,
						Value:  "",
						Path:   "/",
						MaxAge: -1,
					})
				}

				// Challenge denied anonymous registry requests without reading settings again.
				if !authenticated && authz.IsMCPRegistryRequest(req) {
					rw.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="MCP Registry", resource_metadata="%s/.well-known/oauth-protected-resource/v0.1/servers"`, strings.TrimSuffix(s.baseURL, "/api")))
				}

				switch {
				case isSCIM && authenticated:
					scim.WriteError(rw, http.StatusForbidden, "this credential cannot access this SCIM endpoint")
				case isSCIM:
					scim.WriteUnauthorized(rw)
				case authenticated:
					httpError(rw, "forbidden", http.StatusForbidden)
				default:
					httpError(rw, "unauthorized", http.StatusUnauthorized)
				}

				return
			}

			if strings.HasPrefix(req.URL.Path, "/api/") || authz.IsMCPRegistryRequest(req) {
				rw.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, proxy-revalidate, max-age=0")
				rw.Header().Set("Pragma", "no-cache")
				rw.Header().Set("Expires", "0")
			}

			err = f(api.Context{
				ResponseWriter: rw,
				Request:        req,
				Storage:        s.storageClient,
				GatewayClient:  s.gatewayClient,
				User:           user,
				APIBaseURL:     s.baseURL,
				LocalK8sClient: s.localK8sClient,
				ObotNamespace:  s.obotNamespace,
			})
		}
		writeError := httpError
		if isSCIM {
			writeError = func(w http.ResponseWriter, message string, code int) {
				scim.WriteError(w, code, message)
			}
		}
		if errHTTP := (*types.ErrHTTP)(nil); errors.As(err, &errHTTP) {
			writeError(rw, errHTTP.Message, errHTTP.Code)
			shouldLogError = errHTTP.Code == http.StatusInternalServerError
		} else if errStatus := (*apierrors.StatusError)(nil); errors.As(err, &errStatus) {
			writeError(rw, errStatus.Error(), int(errStatus.ErrStatus.Code))
			shouldLogError = errStatus.ErrStatus.Code == http.StatusInternalServerError
		} else if err != nil {
			writeError(rw, err.Error(), http.StatusInternalServerError)
			shouldLogError = true
		}

		if shouldLogError {
			slog.Error("Error handling request", "path", req.URL.Path, "error", err)
		}
	}
}

// writeSCIMAuthenticationError answers a SCIM request whose authentication failed. Without any SCIM connection, the
// endpoint is unavailable. Any other failure is Obot's, and is never reported as a bad credential.
func writeSCIMAuthenticationError(rw http.ResponseWriter, err error) {
	if _, ok := authenticationError[*scim.UnavailableError](err); ok {
		scim.WriteUnavailable(rw, "SCIM is not enabled")
		return
	}

	slog.Error("Failed to authenticate SCIM request", "error", err)
	scim.WriteError(rw, http.StatusInternalServerError, "internal error")
}

// ServeDevUI tells the server that the UI is served by the Vite dev server, as in dev mode. The
// dev server loads the UI's modules from its own paths, which must stay reachable while a user
// has to change their password, or the change-password page can't load.
func (s *Server) ServeDevUI() {
	s.devUI = true
}

func passwordChangeRequestAllowed(req *http.Request, devUI bool) bool {
	if devUI && req.Method == http.MethodGet && authz.IsViteDevPath(req.URL.Path) {
		return true
	}
	if authz.IsStaticAssetPath(req.URL.Path) || req.URL.Path == "/change-password" || strings.HasPrefix(req.URL.Path, "/change-password/") || req.URL.Path == "/activate" || strings.HasPrefix(req.URL.Path, "/activate/") || req.URL.Path == "/oauth2/sign_out" {
		return true
	}
	return (req.Method == http.MethodGet && slices.Contains([]string{
		"/api/me",
		"/api/version",
		"/api/license",
		"/api/app-preferences",
	}, req.URL.Path)) ||
		(req.Method == http.MethodPost && slices.Contains([]string{
			"/api/local-auth/activate",
			"/api/local-auth/change-password",
		}, req.URL.Path))
}

func (w *headersResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *headersResponseWriter) ensureHeaders(status int) {
	// Always set nosniff; harmless for non-browser clients.
	w.Header().Set("X-Content-Type-Options", "nosniff")

	// If a handler is going to send a body, ensure Content-Type is present.
	// Avoid setting it for statuses that must not include a body.
	if (status >= 100 && status < 200) || status == http.StatusNoContent || status == http.StatusResetContent || status == http.StatusNotModified {
		return
	}
	if w.Header().Get("Content-Type") == "" {
		// Use the same default net/http uses for plain text errors.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
}

func (w *headersResponseWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.ensureHeaders(status)
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *headersResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *headersResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if rf, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return rf.ReadFrom(r)
	}
	return io.Copy(w, r)
}

func (w *headersResponseWriter) Flush() {
	_ = w.FlushError()
}

// FlushError preserves failures for ResponseController callers; http.Flusher cannot return them.
func (w *headersResponseWriter) FlushError() error {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *headersResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("underlying ResponseWriter does not support hijacking")
	}
	return h.Hijack()
}

func (w *headersResponseWriter) Push(target string, opts *http.PushOptions) error {
	if p, ok := w.ResponseWriter.(http.Pusher); ok {
		return p.Push(target, opts)
	}
	return http.ErrNotSupported
}

// isPageLoad reports whether a browser is loading a page, rather than calling the API or fetching an asset.
func isPageLoad(req *http.Request) bool {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return false
	}
	if strings.HasPrefix(req.URL.Path, "/api/") || authz.IsStaticAssetPath(req.URL.Path) {
		return false
	}
	return strings.Contains(req.Header.Get("Accept"), "text/html")
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.log(code)
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Write(p []byte) (int, error) {
	if !rw.logged {
		rw.WriteHeader(http.StatusOK)
	}
	return rw.ResponseWriter.Write(p)
}

// log writes the request's single audit entry.
func (rw *responseWriter) log(code int) {
	if rw.logged {
		return
	}
	rw.logged = true
	rw.auditEntry.ResponseCode = code
	if err := rw.auditLogger.LogEntry(rw.auditEntry); err != nil {
		slog.Error("Failed to log audit entry", "error", err)
	}
}

// finish audits a request that wrote nothing; a panic counts as 500.
func (rw *responseWriter) finish() {
	if r := recover(); r != nil {
		rw.log(http.StatusInternalServerError)
		panic(r)
	}
	rw.log(http.StatusOK)
}

// Hijack audits as 101; /api/ hijacks only upgrade the protocol.
func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, buf, err := http.NewResponseController(rw.ResponseWriter).Hijack()
	if err == nil {
		rw.log(http.StatusSwitchingProtocols)
	}
	return conn, buf, err
}

func (rw *responseWriter) Flush() {
	_ = rw.FlushError()
}

// FlushError keeps delivery failures visible through the API audit wrapper.
func (rw *responseWriter) FlushError() error {
	if !rw.logged {
		rw.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(rw.ResponseWriter).Flush()
}

// Unwrap exposes the writer underneath to http.ResponseController. Without it a
// websocket handler under /api/ cannot hijack the connection, because this
// wrapper hides the Hijacker the server provides.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}
