package mcpgateway

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/adminmcp"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
)

func TestAdminMCPGatewayDispatch(t *testing.T) {
	for _, test := range []struct {
		name       string
		role       string
		wrongEntry bool
		apiKey     bool
		direct     bool
		standalone bool
		wantStatus int
	}{
		{
			name:       "scoped admin component",
			role:       types.GroupAdmin,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "scoped owner component",
			role:       types.GroupOwner,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "caller outside vMCP",
			role:       types.GroupAdmin,
			direct:     true,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "standalone runtime",
			role:       types.GroupAdmin,
			standalone: true,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "different built-in entry",
			role:       types.GroupAdmin,
			wrongEntry: true,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "scoped member reaches tool authorization",
			role:       types.GroupBasic,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "owner API key",
			role:       types.GroupOwner,
			apiKey:     true,
			wantStatus: http.StatusForbidden,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			caller := &user.DefaultInfo{
				Extra: map[string][]string{"obot_groups": {test.role}},
			}
			if test.apiKey {
				caller.Extra[principal.APIKeyIDExtra] = []string{"1"}
			}
			config := mcp.ServerConfig{
				ComponentMCPServer:  !test.standalone,
				MCPCatalogEntryName: adminmcp.EntryID,
			}
			if test.wrongEntry {
				config.MCPCatalogEntryName = "another-built-in"
			}
			handler := Handler{adminMCP: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})}
			recorder := httptest.NewRecorder()
			handler.serveAdminMCP(api.Context{
				Request:        httptest.NewRequest(http.MethodPost, "/mcp-connect/component", nil),
				ResponseWriter: recorder,
				User:           caller,
			}, config, !test.direct)
			require.Equal(t, test.wantStatus, recorder.Code)
		})
	}
}
