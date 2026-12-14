package mcpgateway

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/adminmcp"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
)

func TestAdminMCPGatewayDispatch(t *testing.T) {
	for _, test := range []struct {
		name       string
		role       string
		wrongEntry bool
		wantStatus int
	}{
		{
			name:       "admin component",
			role:       types.GroupAdmin,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "owner component",
			role:       types.GroupOwner,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "different built-in entry",
			role:       types.GroupAdmin,
			wrongEntry: true,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "member reaches tool authorization",
			role:       types.GroupBasic,
			wantStatus: http.StatusNoContent,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			caller := &user.DefaultInfo{
				Extra: map[string][]string{"obot_groups": {test.role}},
			}
			config := mcp.ServerConfig{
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
			}, config)
			require.Equal(t, test.wantStatus, recorder.Code)
		})
	}
}
