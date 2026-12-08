package vmcp

import (
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/stretchr/testify/require"
)

// TestGrantStateReportsRouteChange checks that a grant authorized for another route of the component than the one its
// snapshot uses now is invalid, so that an administrator is asked to authorize it again.
func TestGrantStateReportsRouteChange(t *testing.T) {
	for _, tt := range []struct {
		name      string
		grant     string
		component string
		valid     bool
	}{
		{
			name:      "same route",
			grant:     "route-a",
			component: "route-a",
			valid:     true,
		},
		{
			name:      "never moved",
			grant:     "",
			component: "",
			valid:     true,
		},
		{
			name:      "direct to tunnel",
			grant:     "",
			component: "route-a",
		},
		{
			name:      "tunnel to another tunnel",
			grant:     "route-a",
			component: "route-b",
		},
		{
			name:      "tunnel back to direct",
			grant:     "route-a",
			component: "",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			component := types.VMCPComponent{CatalogEntry: types.MCPServerCatalogEntrySnapshot{OAuthRouteRevision: tt.component}}
			state, reason := grantState(gatewaytypes.MCPOAuthGrantMetadata{RouteRevision: tt.grant}, component)
			if tt.valid {
				require.Equal(t, types.VMCPPreconfiguredOAuthAuthorized, state)
				require.Empty(t, reason)
				return
			}
			require.Equal(t, types.VMCPPreconfiguredOAuthInvalid, state)
			require.Equal(t, GrantRouteChanged, reason)
		})
	}
}
