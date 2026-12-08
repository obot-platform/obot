package authz

var (
	// RecoveryRoutes are the only routes, besides the UI, that a support recovery session may use. Authorize grants it
	// these and refuses it every other route, including those open to any caller.
	//
	// Reveal, deconfigure and residual-group-data are left out. The session re-enters secrets instead of reading them,
	// and it can't leave no auth provider configured.
	RecoveryRoutes = []string{
		// The shell that the root layout loads.
		"GET /api/me",
		"GET /api/version",
		"GET /api/license",
		"GET /api/app-preferences",
		"GET /api/image/{id}",
		"GET /api/bootstrap",

		// The staged provider's sign-in during a switch.
		"/oauth2/",

		// Editing the configured auth provider in place.
		"GET /api/auth-providers",
		"GET /api/auth-providers/{id}",
		"GET /api/auth-providers/{id}/configuration",
		"POST /api/auth-providers/{id}/configure",

		// Switching to another auth provider.
		"POST /api/auth-providers/{id}/stage",
		"DELETE /api/auth-providers/{id}/stage",
		"POST /api/auth-providers/{id}/verify",
		"POST /api/auth-providers/{id}/activate",
		"GET /api/oauth/start/{id}/{namespace}/{name}",

		// A newer recovery link works during a session, and Finish recovery ends it.
		"POST /api/recovery/exchange",
		"POST /api/recovery/sign-out",

		// Resetting a Local account's password. The handler refuses both unless Local serves sign-ins.
		"GET /api/local-auth/users",
		"POST /api/local-auth/users/{id}/password",
	}
)
