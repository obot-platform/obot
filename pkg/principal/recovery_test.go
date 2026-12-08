package principal

import (
	"testing"

	"github.com/obot-platform/obot/pkg/system"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

// TestIsRecoverySession checks that only the recovery authenticator's marker makes a recovery session.
func TestIsRecoverySession(t *testing.T) {
	tests := []struct {
		name string
		user kuser.Info
		want bool
	}{
		{
			name: "recovery session",
			user: &kuser.DefaultInfo{Extra: map[string][]string{"auth_provider_name": {system.RecoveryAuthProvider}}},
			want: true,
		},
		{
			name: "auth provider with a namespace",
			user: &kuser.DefaultInfo{Extra: map[string][]string{
				"auth_provider_name":      {system.RecoveryAuthProvider},
				"auth_provider_namespace": {system.DefaultNamespace},
			}},
		},
		{
			name: "another auth provider",
			user: &kuser.DefaultInfo{Extra: map[string][]string{"auth_provider_name": {system.BootstrapName}}},
		},
		{
			name: "recovery group only",
			user: &kuser.DefaultInfo{Groups: []string{system.RecoveryAuthProvider}},
		},
		{
			name: "no user",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsRecoverySession(tt.user); got != tt.want {
				t.Fatalf("IsRecoverySession() = %t, want %t", got, tt.want)
			}
		})
	}
}
