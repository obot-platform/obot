package mcpcatalog

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// The vMCP migration needs current entries even when the catalog synced within the hour.
func TestSyncNowIgnoresRecentSync(t *testing.T) {
	dir := t.TempDir()
	writeParseTestManifest(t, dir, "Fresh", "from source")

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	catalog.Annotations = map[string]string{forceSyncStartupAnnotation: startupSyncGeneration}
	catalog.Status.LastSyncTime = metav1.Now()
	client := newCatalogFakeClient(catalog)

	require.NoError(t, newParseTestHandler(t).SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))

	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)
	require.Equal(t, "Fresh", entries.Items[0].Spec.Manifest.Name)

	var current v1.MCPCatalog
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), &current))
	require.NotContains(t, current.Annotations, v1.MCPCatalogSyncAnnotation)
	require.False(t, current.Status.IsSyncing)
}

func TestCatalogSyncRequestIgnoresRecentSync(t *testing.T) {
	dir := t.TempDir()
	writeParseTestManifest(t, dir, "Fresh", "from source")

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	catalog.Annotations = map[string]string{
		forceSyncStartupAnnotation:  startupSyncGeneration,
		v1.MCPCatalogSyncAnnotation: "distinct-request",
	}
	catalog.Status.LastSyncTime = metav1.Now()
	client := newCatalogFakeClient(catalog)

	require.NoError(t, newParseTestHandler(t).Sync(router.Request{
		Ctx: t.Context(), Client: client, Object: catalog,
	}, discardResponse{}))
	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)

	var current v1.MCPCatalog
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), &current))
	require.NotContains(t, current.Annotations, v1.MCPCatalogSyncAnnotation)
}

func TestCatalogSyncToolPreviewLifecycle(t *testing.T) {
	dir := t.TempDir()
	manifestPath := writeParseTestManifest(t, dir, "Fresh", "original description")

	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)

	// Initial sync creates the Git-synced entry.
	require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))

	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	require.Len(t, entries.Items, 1)

	entry := entries.Items[0]
	generatedAt := metav1.Now()
	liveTools := []types.MCPServerTool{{Name: "live_tool", Description: "Discovered live"}}
	entry.Status.ToolPreview = liveTools
	entry.Status.ToolPreviewsLastGenerated = &generatedAt
	require.NoError(t, client.Status().Update(t.Context(), &entry))

	// 1. Unchanged resync preserves generated status tool previews.
	require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))
	var afterUnchanged v1.MCPServerCatalogEntry
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(&entry), &afterUnchanged))
	require.Equal(t, liveTools, afterUnchanged.Status.ToolPreview)
	require.NotNil(t, afterUnchanged.Status.ToolPreviewsLastGenerated)

	// 2. Metadata-only edit (description change) preserves generated status tool previews.
	writeParseTestManifest(t, dir, "Fresh", "updated description")
	require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))
	var afterMetadataEdit v1.MCPServerCatalogEntry
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(&entry), &afterMetadataEdit))
	require.Equal(t, "updated description", afterMetadataEdit.Spec.Manifest.Description)
	require.Equal(t, liveTools, afterMetadataEdit.Status.ToolPreview)
	require.NotNil(t, afterMetadataEdit.Status.ToolPreviewsLastGenerated)

	// 3. Connection/runtime edit (package change) clears stale status tool previews.
	updatedContent := "name: Fresh\nshortDescription: Test\ndescription: updated description\nicon: icon\nruntime: npx\nnpxConfig:\n  package: different-package\n"
	require.NoError(t, os.WriteFile(filepath.Clean(manifestPath), []byte(updatedContent), 0o600))
	require.NoError(t, handler.SyncNow(t.Context(), client, kclient.ObjectKeyFromObject(catalog)))
	var afterConnectionEdit v1.MCPServerCatalogEntry
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(&entry), &afterConnectionEdit))
	require.Equal(t, "different-package", afterConnectionEdit.Spec.Manifest.NPXConfig.Package)
	require.Nil(t, afterConnectionEdit.Status.ToolPreview)
	require.Nil(t, afterConnectionEdit.Status.ToolPreviewsLastGenerated)
}
