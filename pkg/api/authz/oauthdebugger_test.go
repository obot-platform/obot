package authz

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/stretchr/testify/assert"
	"k8s.io/apiserver/pkg/authentication/user"
)

func TestOAuthDebuggerEntryRouteAuthorization(t *testing.T) {
	authorizer := NewAuthorizer(nil, nil, nil, false, nil, nil, nil)

	paths := []string{
		"/api/mcp-catalogs/default/entries/entry1/oauth-debugger/client",
		"/api/workspaces/workspace1/entries/entry1/oauth-debugger/client",
	}
	tests := []struct {
		name    string
		role    types.Role
		allowed bool
	}{
		{
			name:    "admin",
			role:    types.RoleAdmin,
			allowed: true,
		},
		{
			name:    "owner",
			role:    types.RoleOwner,
			allowed: true,
		},
		{
			name:    "read-only admin",
			role:    types.RoleAdminReadonly,
			allowed: false,
		},
		{
			name:    "auditor",
			role:    types.RoleAuditor,
			allowed: false,
		},
		{
			name:    "power user plus",
			role:    types.RolePowerUserPlus,
			allowed: false,
		},
		{
			name:    "power user",
			role:    types.RolePowerUser,
			allowed: false,
		},
	}

	for _, path := range paths {
		for _, tt := range tests {
			t.Run(tt.name+" "+path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, path, nil)
				u := &user.DefaultInfo{
					Name:   "workspace1-owner",
					UID:    "workspace1-owner",
					Groups: tt.role.Groups(),
				}
				assert.Equal(t, tt.allowed, authorizer.Authorize(req, u))
			})
		}
	}
}
