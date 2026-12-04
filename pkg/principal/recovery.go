package principal

import (
	"cmp"
	"time"

	"github.com/obot-platform/obot/pkg/system"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

const (
	RecoveryGrantExtra     = "obot_recovery_grant"
	RecoveryExpiresAtExtra = "obot_recovery_expires_at"
)

func IsRecovery(user kuser.Info) bool {
	if user == nil {
		return false
	}
	extra := user.GetExtra()
	return cmp.Or(extra["auth_provider_name"]...) == system.RecoveryAuthProviderName &&
		cmp.Or(extra["auth_provider_namespace"]...) == ""
}

func RecoveryGrantID(user kuser.Info) string {
	if !IsRecovery(user) {
		return ""
	}
	return cmp.Or(user.GetExtra()[RecoveryGrantExtra]...)
}

func RecoveryExpiresAt(user kuser.Info) (time.Time, bool) {
	if !IsRecovery(user) {
		return time.Time{}, false
	}
	expiresAt, err := time.Parse(time.RFC3339, cmp.Or(user.GetExtra()[RecoveryExpiresAtExtra]...))
	if err != nil {
		return time.Time{}, false
	}
	return expiresAt, true
}
