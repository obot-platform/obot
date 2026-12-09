package mcpcatalog

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/obot-platform/nah/pkg/router"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/stretchr/testify/require"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

func writeRemoteEntry(t *testing.T, dir, key, displayName string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "entry.yaml"), []byte(
		"entryKey: "+key+"\nname: "+displayName+"\nshortDescription: x\nruntime: remote\nremoteConfig:\n  fixedURL: https://1.1.1.1/mcp\n",
	), 0o600))
}

func syncCatalog(t *testing.T, handler *Handler, client kclient.WithWatch, catalog *v1.MCPCatalog) {
	t.Helper()
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
	require.NoError(t, handler.SyncNow(t.Context(), client, router.Key(catalog.Namespace, catalog.Name)))
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(catalog), catalog))
}

func listEntries(t *testing.T, client kclient.Client) []v1.MCPServerCatalogEntry {
	t.Helper()
	var entries v1.MCPServerCatalogEntryList
	require.NoError(t, client.List(t.Context(), &entries))
	return entries.Items
}

// assignTunnel saves an assignment on the entry for its current source and key, as the admin API does.
func assignTunnel(t *testing.T, client kclient.Client, entry v1.MCPServerCatalogEntry) v1.MCPServerCatalogEntry {
	t.Helper()
	entry.Spec.TunnelAssignment = &v1.CatalogEntryTunnelAssignment{
		SourceURL:   entry.Spec.SourceURL,
		EntryKey:    entry.Spec.Manifest.EntryKey,
		TunnelName:  "mt1office",
		ExpectedURL: "https://1.1.1.1/mcp",
	}
	entry.Annotations[v1.CatalogEntryTunnelSourceRevisionAnnotation] = "a-revision"
	require.NoError(t, client.Update(t.Context(), &entry))
	return entry
}

// TestCatalogSyncSourceChangeKeepsEntryAndClearsAssignment checks that moving a catalog's source updates an entry that
// holds an assignment in place, as it does any other entry, and clears the assignment approved for the old source. The
// entry must not be replaced: servers, access rules and vMCP components refer to it by name.
func TestCatalogSyncSourceChangeKeepsEntryAndClearsAssignment(t *testing.T) {
	before, after := t.TempDir(), t.TempDir()
	writeRemoteEntry(t, before, "inventory", "Inventory")
	writeRemoteEntry(t, after, "inventory", "Inventory")
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{before}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)

	syncCatalog(t, handler, client, catalog)
	entry := assignTunnel(t, client, listEntries(t, client)[0])
	require.NoError(t, client.Create(t.Context(), &v1.MCPServer{
		Name:      "ms1inventory",
		Namespace: entry.Namespace,
		Spec:      v1.MCPServerSpec{MCPServerCatalogEntryName: entry.Name},
	}))

	catalog.Spec.SourceURLs = []string{after}
	require.NoError(t, client.Update(t.Context(), catalog))
	syncCatalog(t, handler, client, catalog)

	require.Empty(t, catalog.Status.SyncErrors)
	entries := listEntries(t, client)
	require.Len(t, entries, 1)
	require.Equal(t, entry.Name, entries[0].Name, "moving the source replaced the entry")
	require.Equal(t, after, entries[0].Spec.SourceURL)
	require.Nil(t, entries[0].Spec.TunnelAssignment)
	require.NotContains(t, entries[0].Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
}

// TestCatalogSyncClearsAssignmentWhenAnotherKeyTakesTheEntry checks that when Git gives an existing entry's display name
// to an entry with another key, the object is updated in place and the assignment approved for the old key is cleared,
// so it cannot count again if that key returns.
func TestCatalogSyncClearsAssignmentWhenAnotherKeyTakesTheEntry(t *testing.T) {
	dir := t.TempDir()
	writeRemoteEntry(t, dir, "inventory", "Inventory")
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)

	syncCatalog(t, handler, client, catalog)
	entry := assignTunnel(t, client, listEntries(t, client)[0])

	writeRemoteEntry(t, dir, "warehouse", "Inventory")
	syncCatalog(t, handler, client, catalog)

	require.Empty(t, catalog.Status.SyncErrors)
	entries := listEntries(t, client)
	require.Len(t, entries, 1)
	require.Equal(t, entry.Name, entries[0].Name)
	require.Equal(t, "warehouse", entries[0].Spec.Manifest.EntryKey)
	require.Nil(t, entries[0].Spec.TunnelAssignment)
}

// TestCatalogSyncRenameReplacesEntryAndItsAssignment checks that renaming an entry in Git replaces it, as it always has,
// and that its assignment does not follow: it is removed with an unused entry, and cleared when servers keep the old
// entry as a detached one. An administrator applies the assignment again to the entry that replaces it.
func TestCatalogSyncRenameReplacesEntryAndItsAssignment(t *testing.T) {
	for _, tt := range []struct {
		name         string
		withServer   bool
		wantDetached bool
	}{
		{
			name: "unused entry",
		},
		{
			name:         "entry used by a server",
			withServer:   true,
			wantDetached: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRemoteEntry(t, dir, "inventory", "Inventory")
			catalog := testCatalog()
			catalog.Spec.SourceURLs = []string{dir}
			client := newCatalogFakeClient(catalog)
			handler := newParseTestHandler(t)

			syncCatalog(t, handler, client, catalog)
			entry := assignTunnel(t, client, listEntries(t, client)[0])
			if tt.withServer {
				require.NoError(t, client.Create(t.Context(), &v1.MCPServer{
					Name:      "ms1inventory",
					Namespace: entry.Namespace,
					Spec:      v1.MCPServerSpec{MCPServerCatalogEntryName: entry.Name},
				}))
			}

			writeRemoteEntry(t, dir, "inventory", "Warehouse Inventory")
			syncCatalog(t, handler, client, catalog)
			require.Empty(t, catalog.Status.SyncErrors)

			var replacement *v1.MCPServerCatalogEntry
			var old *v1.MCPServerCatalogEntry
			for _, listed := range listEntries(t, client) {
				if listed.Name == entry.Name {
					old = &listed
				} else {
					replacement = &listed
				}
			}
			require.NotNil(t, replacement, "the renamed entry was not created")
			require.Equal(t, "Warehouse Inventory", replacement.Spec.Manifest.Name)
			require.Nil(t, replacement.Spec.TunnelAssignment, "the assignment followed the rename")
			if tt.wantDetached {
				require.NotNil(t, old, "the used entry was removed")
				require.True(t, old.Spec.Detached)
				require.Nil(t, old.Spec.TunnelAssignment)
			} else {
				require.Nil(t, old, "the unused entry was kept")
			}
		})
	}
}
