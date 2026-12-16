package adminmcp

import (
	"context"
	"net/http"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type directoryUsers struct{}

func TestVMCPReads(t *testing.T) {
	now := metav1.Now()
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
		&v1.VMCP{Name: "live", Namespace: system.DefaultNamespace},
		&v1.VMCP{Name: "gone", Namespace: system.DefaultNamespace, DeletionTimestamp: &now, Finalizers: []string{"x"}},
	).Build()
	admin := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleAdmin.Groups()}}
	basic := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleBasic.Groups()}}

	list, err := listVMCPs(t.Context(), storage, admin)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "live", list[0].Name)

	_, err = readVMCP(t.Context(), storage, admin, "live")
	require.NoError(t, err)
	for _, id := range []string{"gone", "missing"} {
		_, err = readVMCP(t.Context(), storage, admin, id)
		var status *types.ErrHTTP
		require.ErrorAs(t, err, &status)
		require.Equal(t, http.StatusNotFound, status.Code)
	}

	_, err = listVMCPs(t.Context(), storage, basic)
	require.Error(t, err)
	_, err = readVMCP(t.Context(), storage, basic, "live")
	require.Error(t, err)
}

func TestReadCatalogEntry(t *testing.T) {
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).
		WithObjects(
			&v1.MCPServerCatalogEntry{
				Name: "default-entry", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{MCPCatalogName: system.DefaultCatalog},
			},
			&v1.MCPServerCatalogEntry{
				Name: "workspace-entry", Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerCatalogEntrySpec{PowerUserWorkspaceID: "workspace"},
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
			got, err := readCatalogEntry(t.Context(), storage, caller, test.id)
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

func (directoryUsers) Users(context.Context, gatewaytypes.UserQuery) ([]gatewaytypes.User, error) {
	return []gatewaytypes.User{
		{ID: 1, Email: "alice@example.com", DisplayName: "Alice", Role: types.RoleBasic},
		{ID: 2, Email: "bob@example.com", DisplayName: "Bob", Role: types.RoleBasic},
		{ID: 3, Username: "bootstrap", Role: types.RoleBasic},
	}, nil
}

func (directoryUsers) GetUserGroupMemberships(context.Context, []uint) (map[uint][]string, error) {
	return map[uint][]string{1: {"admins"}}, nil
}

func (directoryUsers) ResolveUserEffectiveRolesBulk(context.Context, []gatewaytypes.User, map[uint][]string) (map[uint]types.Role, error) {
	return map[uint]types.Role{1: types.RoleAdmin}, nil
}

func (directoryUsers) SCIMManagedUsers(context.Context, []uint) (map[uint]struct{}, error) {
	return map[uint]struct{}{2: {}}, nil
}

func (directoryUsers) RecoveryUsers(context.Context) (map[uint]struct{}, error) {
	return nil, nil
}

func TestFindUsers(t *testing.T) {
	admin := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleAdmin.Groups()}}

	for _, test := range []struct {
		name  string
		query string
		want  []string
	}{
		{
			name:  "empty query returns all non-bootstrap users",
			query: "",
			want:  []string{"1", "2"},
		},
		{
			name:  "case-insensitive display name",
			query: "ALICE",
			want:  []string{"1"},
		},
		{
			name:  "email substring",
			query: "example.com",
			want:  []string{"1", "2"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := findUsers(t.Context(), directoryUsers{}, admin, test.query)
			require.NoError(t, err)
			var ids []string
			for _, u := range got {
				ids = append(ids, u.ID)
				if u.ID == "1" {
					require.Equal(t, types.RoleAdmin, u.EffectiveRole)
				}
			}
			require.ElementsMatch(t, test.want, ids)
		})
	}

	basic := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleBasic.Groups()}}
	_, err := findUsers(t.Context(), directoryUsers{}, basic, "")
	require.ErrorContains(t, err, "search users")
}

func TestCatalogReference(t *testing.T) {
	now := metav1.Now()
	for _, tc := range []struct {
		name  string
		entry v1.MCPServerCatalogEntry
		want  string
	}{
		{
			name:  "synced from Git",
			entry: v1.MCPServerCatalogEntry{ObjectMeta: metav1.ObjectMeta{Name: "e1"}, Spec: v1.MCPServerCatalogEntrySpec{SourceURL: "https://git.example/catalog/", Manifest: types.MCPServerCatalogEntryManifest{EntryKey: "github"}}},
			want:  "git.example/catalog::github",
		},
		{
			name:  "synced from Git without entry key",
			entry: v1.MCPServerCatalogEntry{ObjectMeta: metav1.ObjectMeta{Name: "e1"}, Spec: v1.MCPServerCatalogEntrySpec{SourceURL: "https://git.example/catalog"}},
			want:  "obot::e1",
		},
		{
			name:  "created in the UI or API",
			entry: v1.MCPServerCatalogEntry{ObjectMeta: metav1.ObjectMeta{Name: "e1"}, Spec: v1.MCPServerCatalogEntrySpec{Editable: true, Manifest: types.MCPServerCatalogEntryManifest{EntryKey: "github"}}},
			want:  "obot::e1",
		},
		{
			name:  "editable with source URL",
			entry: v1.MCPServerCatalogEntry{ObjectMeta: metav1.ObjectMeta{Name: "e1"}, Spec: v1.MCPServerCatalogEntrySpec{SourceURL: "https://git.example/catalog", Editable: true, Manifest: types.MCPServerCatalogEntryManifest{EntryKey: "github"}}},
			want:  "obot::e1",
		},
		{
			name:  "detached after removal from Git",
			entry: v1.MCPServerCatalogEntry{ObjectMeta: metav1.ObjectMeta{Name: "e1"}, Spec: v1.MCPServerCatalogEntrySpec{SourceURL: "https://git.example/catalog", Detached: true, Manifest: types.MCPServerCatalogEntryManifest{EntryKey: "github"}}},
		},
		{
			name:  "Power User workspace",
			entry: v1.MCPServerCatalogEntry{ObjectMeta: metav1.ObjectMeta{Name: "e1"}, Spec: v1.MCPServerCatalogEntrySpec{PowerUserWorkspaceID: "w1"}},
		},
		{
			name:  "being deleted",
			entry: v1.MCPServerCatalogEntry{ObjectMeta: metav1.ObjectMeta{Name: "e1", DeletionTimestamp: &now}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, catalogReference(tc.entry))
		})
	}
}
