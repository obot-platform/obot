package authz

import (
	"net/http"
	"slices"
	"strings"
)

var (
	// viteDevPathPrefixes are the paths the Vite dev server serves the UI's modules from.
	viteDevPathPrefixes = []string{"/@fs/", "/@vite/", "/@id/", "/node_modules/", "/src/", "/.svelte-kit/"}

	// recoveryRoutes is the recovery allowlist; anything else is refused.
	recoveryRoutes = newRecoveryRoutes(
		"GET /api/me",
		"GET /api/version",
		"GET /api/license",
		"GET /api/app-preferences",
		"GET /api/auth-providers",
		"GET /api/auth-providers/{id}",
		"GET /api/auth-providers/{id}/configuration",
		"POST /api/auth-providers/{id}/configure",
		"POST /api/auth-providers/{id}/stage",
		"DELETE /api/auth-providers/{id}/stage",
		"POST /api/auth-providers/{id}/verify",
		"POST /api/auth-providers/{id}/activate",
		"GET /api/oauth/start/{id}/{namespace}/{name}",
		"GET /api/local-auth/users",
		"POST /api/local-auth/users/{id}/password",
		"POST /api/recovery/exchange",
		"POST /api/recovery/finish",
		"/oauth2/",
		"GET /recover",
		"GET /identity-access",
		"GET /identity-access/{path...}",
	)
)

func newRecoveryRoutes(patterns ...string) *http.ServeMux {
	mux := http.NewServeMux()
	for _, pattern := range patterns {
		mux.Handle(pattern, http.NotFoundHandler())
	}
	return mux
}

func (a *Authorizer) RecoveryAllowed(req *http.Request) bool {
	return RecoveryAllowed(req, a.devMode)
}

func RecoveryAllowed(req *http.Request, devMode bool) bool {
	if req.Method == http.MethodGet || req.Method == http.MethodHead {
		if IsStaticAssetPath(req.URL.Path) || devMode && IsViteDevPath(req.URL.Path) {
			return true
		}
	}
	_, pattern := recoveryRoutes.Handler(req)
	return pattern != ""
}

// IsStaticAssetPath reports whether path is a UI asset: chunks, CSS or images.
func IsStaticAssetPath(path string) bool {
	return strings.HasPrefix(path, "/_app/") || strings.HasPrefix(path, "/user/images/") || slices.Contains([]string{
		"/favicon.ico",
		"/favicon-16x16.png",
		"/favicon-32x32.png",
		"/apple-touch-icon.png",
		"/android-chrome-192x192.png",
		"/android-chrome-512x512.png",
	}, path)
}

func IsViteDevPath(path string) bool {
	return slices.ContainsFunc(viteDevPathPrefixes, func(prefix string) bool { return strings.HasPrefix(path, prefix) })
}
