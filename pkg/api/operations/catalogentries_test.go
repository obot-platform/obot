package operations_test

import (
	"net/http"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/adminmcp"
	"github.com/obot-platform/obot/pkg/api/operations"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestListDefaultCatalogEntries(t *testing.T) {
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).
		WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithObjects(
			&v1.MCPCatalog{Name: system.DefaultCatalog, Namespace: system.DefaultNamespace},
			&v1.MCPServerCatalogEntry{
				Name:      "default-entry",
				Namespace: system.DefaultNamespace,
				Spec:      v1.MCPServerCatalogEntrySpec{MCPCatalogName: system.DefaultCatalog},
			},
			&v1.MCPServerCatalogEntry{
				Name:      "other-entry",
				Namespace: system.DefaultNamespace,
				Spec:      v1.MCPServerCatalogEntrySpec{MCPCatalogName: "other"},
			},
			&v1.MCPServerCatalogEntry{
				Name:      "workspace-entry",
				Namespace: system.DefaultNamespace,
				Spec:      v1.MCPServerCatalogEntrySpec{PowerUserWorkspaceID: "workspace"},
			},
		).Build()
	require.NoError(t, adminmcp.EnsureCatalogEntry(t.Context(), storage))

	for _, test := range []struct {
		name string
		role types.Role
		want []string
	}{
		{
			name: "admin",
			role: types.RoleAdmin,
			want: []string{"default-entry", adminmcp.EntryID},
		},
		{
			name: "owner",
			role: types.RoleOwner,
			want: []string{"default-entry", adminmcp.EntryID},
		},
		{
			name: "read-only admin",
			role: types.RoleBasic | types.RoleAdminReadonly,
			want: []string{"default-entry", adminmcp.EntryID},
		},
		{
			name: "auditor",
			role: types.RoleBasic | types.RoleAuditor,
			want: []string{"default-entry", adminmcp.EntryID},
		},
		{
			name: "member with stale admin groups",
			role: types.RoleBasic,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			caller := &kuser.DefaultInfo{
				Groups: types.RoleAdmin.Groups(),
				Extra:  map[string][]string{"obot_groups": test.role.RoleGroups()},
			}
			list, err := operations.ListDefaultCatalogEntriesForAdmin(t.Context(), storage, caller)
			if test.want == nil {
				var forbidden *types.ErrHTTP
				require.ErrorAs(t, err, &forbidden)
				require.Equal(t, http.StatusForbidden, forbidden.Code)
				require.Empty(t, list)
				return
			}
			require.NoError(t, err)
			names := make([]string, 0, len(list))
			for _, entry := range list {
				names = append(names, entry.Name)
			}
			require.ElementsMatch(t, test.want, names)
		})
	}
}

func TestGetDefaultCatalogEntryForAdmin(t *testing.T) {
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).
		WithObjects(
			&v1.MCPServerCatalogEntry{
				ObjectMeta: metav1.ObjectMeta{Name: "default-entry", Namespace: system.DefaultNamespace},
				Spec:       v1.MCPServerCatalogEntrySpec{MCPCatalogName: system.DefaultCatalog},
			},
			&v1.MCPServerCatalogEntry{
				ObjectMeta: metav1.ObjectMeta{Name: "workspace-entry", Namespace: system.DefaultNamespace},
				Spec:       v1.MCPServerCatalogEntrySpec{PowerUserWorkspaceID: "workspace"},
			},
		).Build()

	for _, test := range []struct {
		name     string
		role     types.Role
		id       string
		wantCode int
	}{
		{
			name: "default entry",
			role: types.RoleAdmin,
			id:   "default-entry",
		},
		{
			name:     "workspace entry",
			role:     types.RoleAdmin,
			id:       "workspace-entry",
			wantCode: http.StatusNotFound,
		},
		{
			name:     "missing entry",
			role:     types.RoleAdmin,
			id:       "missing",
			wantCode: http.StatusNotFound,
		},
		{
			name:     "basic caller",
			role:     types.RoleBasic,
			id:       "default-entry",
			wantCode: http.StatusForbidden,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			caller := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": test.role.RoleGroups()}}
			got, err := operations.GetDefaultCatalogEntryForAdmin(t.Context(), storage, caller, test.id)
			if test.wantCode != 0 {
				var httpErr *types.ErrHTTP
				require.ErrorAs(t, err, &httpErr)
				require.Equal(t, test.wantCode, httpErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.id, got.Name)
		})
	}
}
