package adminmcp

import (
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestEnsureCatalogEntry(t *testing.T) {
	client := fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
	ctx := t.Context()

	require.NoError(t, EnsureCatalogEntry(ctx, client))
	key := kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: EntryID}
	var entry v1.MCPServerCatalogEntry
	require.NoError(t, client.Get(ctx, key, &entry))
	require.Equal(t, system.DefaultCatalog, entry.Spec.MCPCatalogName)
	require.Equal(t, types.RuntimeBuiltin, entry.Spec.Manifest.Runtime)
	require.False(t, entry.Spec.Editable)
	require.Empty(t, entry.Spec.SourceURL)
	require.Len(t, entry.Spec.Manifest.ToolPreview, 1)
	require.Equal(t, "list_mcp_catalog_entries", entry.Spec.Manifest.ToolPreview[0].Name)

	entry.Spec.Manifest.ShortDescription = "Previously stored metadata"
	require.NoError(t, client.Update(ctx, &entry))
	require.NoError(t, EnsureCatalogEntry(ctx, client))
	var persisted v1.MCPServerCatalogEntry
	require.NoError(t, client.Get(ctx, key, &persisted))
	require.Equal(t, entry.Spec, persisted.Spec)
	require.Equal(t, entry.ResourceVersion, persisted.ResourceVersion)
}

func TestHasAdminRole(t *testing.T) {
	for _, test := range []struct {
		name string
		user user.Info
		want bool
	}{
		{
			name: "anonymous",
		},
		{
			name: "browser admin",
			user: &user.DefaultInfo{Groups: []string{types.GroupAdmin}},
			want: true,
		},
		{
			name: "browser owner",
			user: &user.DefaultInfo{Groups: []string{types.GroupOwner}},
			want: true,
		},
		{
			name: "effective role on loopback",
			user: &user.DefaultInfo{
				Groups: []string{types.GroupCompositeMCP},
				Extra:  map[string][]string{"obot_groups": {types.GroupAdmin}},
			},
			want: true,
		},
		{
			name: "effective role overrides a stale admin claim",
			user: &user.DefaultInfo{
				Groups: []string{types.GroupAdmin},
				Extra:  map[string][]string{"obot_groups": {types.GroupBasic}},
			},
		},
		{
			name: "read-only admin",
			user: &user.DefaultInfo{Groups: []string{types.GroupAdminReadonly}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, HasAdminRole(test.user))
		})
	}
}
