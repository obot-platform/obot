package principal

import (
	"testing"
	"time"

	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

func TestRecoveryPrincipal(t *testing.T) {
	expiresAt := time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC)

	tests := []struct {
		name          string
		user          kuser.Info
		wantRecovery  bool
		wantGrantID   string
		wantExpiresAt bool
	}{
		{
			name: "recovery session",
			user: &kuser.DefaultInfo{Extra: map[string][]string{
				"auth_provider_name":   {system.RecoveryAuthProviderName},
				RecoveryGrantExtra:     {"grant-1"},
				RecoveryExpiresAtExtra: {expiresAt.Format(time.RFC3339)},
			}},
			wantRecovery:  true,
			wantGrantID:   "grant-1",
			wantExpiresAt: true,
		},
		{
			name: "provider with the recovery name and a namespace",
			user: &kuser.DefaultInfo{Extra: map[string][]string{
				"auth_provider_name":      {system.RecoveryAuthProviderName},
				"auth_provider_namespace": {system.DefaultNamespace},
				RecoveryGrantExtra:        {"grant-1"},
				RecoveryExpiresAtExtra:    {expiresAt.Format(time.RFC3339)},
			}},
		},
		{
			name: "bootstrap",
			user: &kuser.DefaultInfo{Extra: map[string][]string{
				"auth_provider_name": {system.BootstrapName},
				RecoveryGrantExtra:   {"grant-1"},
			}},
		},
		{
			name: "nil",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.wantRecovery, IsRecovery(tt.user))
			require.Equal(t, tt.wantGrantID, RecoveryGrantID(tt.user))
			got, ok := RecoveryExpiresAt(tt.user)
			require.Equal(t, tt.wantExpiresAt, ok)
			if ok {
				require.True(t, got.Equal(expiresAt))
			}
		})
	}
}
