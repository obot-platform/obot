package authztest

import (
	"net/http"
)

type RecoveryRoute struct {
	Method  string
	Path    string
	Allowed bool
}

func RecoveryRoutes() []RecoveryRoute {
	return []RecoveryRoute{
		{
			Method:  http.MethodGet,
			Path:    "/api/me",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/api/version",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/api/license",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/api/app-preferences",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/api/auth-providers",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/api/auth-providers/google-auth-provider",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/api/auth-providers/google-auth-provider/configuration",
			Allowed: true,
		},
		{
			Method:  http.MethodPost,
			Path:    "/api/auth-providers/google-auth-provider/configure",
			Allowed: true,
		},
		{
			Method:  http.MethodPost,
			Path:    "/api/auth-providers/okta-auth-provider/stage",
			Allowed: true,
		},
		{
			Method:  http.MethodDelete,
			Path:    "/api/auth-providers/okta-auth-provider/stage",
			Allowed: true,
		},
		{
			Method:  http.MethodPost,
			Path:    "/api/auth-providers/okta-auth-provider/verify",
			Allowed: true,
		},
		{
			Method:  http.MethodPost,
			Path:    "/api/auth-providers/okta-auth-provider/activate",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/api/oauth/start/okta-auth-provider/default/okta-auth-provider",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/api/local-auth/users",
			Allowed: true,
		},
		{
			Method:  http.MethodPost,
			Path:    "/api/local-auth/users/3/password",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/oauth2/start",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/oauth2/callback",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/oauth2/redirect",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/oauth2/static/css/app.css",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/oauth2/sign_out",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/identity-access",
			Allowed: true,
		},
		{
			Method:  http.MethodHead,
			Path:    "/identity-access",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/identity-access/__data.json",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/_app/immutable/entry/app.js",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/favicon.ico",
			Allowed: true,
		},
		{
			Method:  http.MethodPost,
			Path:    "/api/recovery/exchange",
			Allowed: true,
		},
		{
			Method:  http.MethodGet,
			Path:    "/recover",
			Allowed: true,
		},

		{
			Method: http.MethodPost,
			Path:   "/api/auth-providers/google-auth-provider/deconfigure",
		},
		{
			Method: http.MethodPost,
			Path:   "/api/auth-providers/google-auth-provider/reveal",
		},
		{
			Method: http.MethodGet,
			Path:   "/api/auth-providers/google-auth-provider/residual-group-data",
		},
		{
			Method: http.MethodPost,
			Path:   "/api/auth-providers/google-auth-provider/configuration",
		},
		{
			Method: http.MethodPost,
			Path:   "/api/local-auth/users",
		},
		{
			Method: http.MethodDelete,
			Path:   "/api/local-auth/users/3",
		},
		{
			Method: http.MethodGet,
			Path:   "/api/scim-connections",
		},
		{
			Method: http.MethodGet,
			Path:   "/api/users",
		},
		{
			Method: http.MethodPatch,
			Path:   "/api/me",
		},
		{
			Method: http.MethodPut,
			Path:   "/api/app-preferences",
		},
		{
			Method: http.MethodGet,
			Path:   "/api/mcp-servers",
		},
		{
			Method: http.MethodGet,
			Path:   "/api/recovery/settings",
		},
		{
			Method: http.MethodGet,
			Path:   "/api/recovery/grants",
		},
		{
			Method: http.MethodPost,
			Path:   "/api/token-request",
		},
		{
			Method: http.MethodGet,
			Path:   "/api/token-request/abc",
		},
		{
			Method: http.MethodGet,
			Path:   "/api/bootstrap",
		},
		{
			Method: http.MethodPost,
			Path:   "/api/bootstrap/login",
		},
		{
			Method: http.MethodGet,
			Path:   "/api/oauth/redirect/default/okta-auth-provider",
		},
		{
			Method: http.MethodGet,
			Path:   "/",
		},
		{
			Method: http.MethodGet,
			Path:   "/admin",
		},
		{
			Method: http.MethodGet,
			Path:   "/vmcps",
		},
		{
			Method: http.MethodPost,
			Path:   "/_app/immutable/entry/app.js",
		},
		{
			Method: http.MethodGet,
			Path:   "/@vite/client",
		},
		{
			Method:  http.MethodPost,
			Path:    "/api/recovery/finish",
			Allowed: true,
		},
		{
			Method: http.MethodPut,
			Path:   "/api/recovery/settings",
		},
	}
}
