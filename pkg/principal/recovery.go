package principal

import (
	"cmp"

	"github.com/obot-platform/obot/pkg/system"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

// IsRecoverySession reports whether u is a support recovery session's principal, which may only repair sign-in.
// Only the recovery authenticator sets the auth provider name obot-recovery, and it sets no namespace. Every real auth
// provider sets both, as bootstrap's check relies on too.
func IsRecoverySession(u kuser.Info) bool {
	if u == nil {
		return false
	}
	extra := u.GetExtra()
	return cmp.Or(extra["auth_provider_name"]...) == system.RecoveryAuthProvider &&
		cmp.Or(extra["auth_provider_namespace"]...) == ""
}
