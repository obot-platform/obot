package authz

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"k8s.io/apiserver/pkg/authentication/user"
)

func TestRecoveryNoticeAuthorization(t *testing.T) {
	authorizer := NewAuthorizer(nil, nil, nil, false, nil, nil, nil)
	tests := []struct {
		name    string
		groups  []string
		allowed bool
	}{
		{
			name:    "owner",
			groups:  types.RoleOwner.Groups(),
			allowed: true,
		},
		{
			name:    "administrator",
			groups:  types.RoleAdmin.Groups(),
			allowed: true,
		},
		{
			name:   "read-only administrator",
			groups: types.RoleAdminReadonly.Groups(),
		},
		{
			name:    "auditor",
			groups:  types.RoleAuditor.Groups(),
			allowed: true,
		},
		{
			name:   "basic user",
			groups: types.RoleBasic.Groups(),
		},
		{
			name:   "unauthenticated user",
			groups: []string{UnauthenticatedGroup},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/recovery/notice", nil)
			if got := authorizer.Authorize(request, &user.DefaultInfo{Name: tt.name, Groups: tt.groups}); got != tt.allowed {
				t.Fatalf("Authorize(GET /api/recovery/notice, %s) = %t, want %t", tt.name, got, tt.allowed)
			}
		})
	}
}
