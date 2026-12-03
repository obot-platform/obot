package providerconfigurationchange

import (
	"testing"
	"time"

	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/stretchr/testify/require"
)

func (s *scimChangeTest) openRecoverySession(now time.Time) {
	s.t.Helper()
	_, err := s.gateway.ExchangeRecoveryGrant(s.t.Context(), gatewayclient.ExchangeRequest{
		ID:          "grant-1",
		Subject:     "contact@example.com",
		Actor:       "support@example.com",
		Reason:      "Restore access",
		IssuedAt:    now,
		Expiry:      now.Add(time.Hour),
		SessionHash: "session-hash",
		Now:         now,
	})
	require.NoError(s.t, err)
}

func TestSwitchEndsSupportRecoverySessions(t *testing.T) {
	s := newSCIMChangeTest(t)
	s.activateOtherProvider()
	require.Empty(t, s.apply(v1.ProviderDesiredStateStaged, oidcSettings()))
	s.openRecoverySession(time.Now())

	// A switch that fails leaves the session alone.
	require.NotEmpty(t, s.switchProvider(oktaProviderName, "unexpected-auth-provider"))
	live, err := s.gateway.HasLiveRecoverySession(t.Context(), time.Now())
	require.NoError(t, err)
	require.True(t, live)

	require.Empty(t, s.switchProvider(oktaProviderName, activeProviderName))
	live, err = s.gateway.HasLiveRecoverySession(t.Context(), time.Now())
	require.NoError(t, err)
	require.False(t, live)
}
