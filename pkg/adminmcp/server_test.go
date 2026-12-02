package adminmcp

import (
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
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
