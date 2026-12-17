package mcpcatalog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	catalogvalidation "github.com/obot-platform/obot/pkg/mcpcatalog"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	tunnelVMCPYAML = `type: vmcp
entryKey: bundle
displayName: Bundle
components:
  - name: Inventory
    id: inventory
    mcpServerCatalogEntryKey: %s
`
)

// tunnelGetFailureClient fails reads of tunnels, as storage does when it is unavailable.
type tunnelGetFailureClient struct {
	kclient.WithWatch
	fail bool
}

type tunnelVMCPFixture struct {
	dir     string
	catalog *v1.MCPCatalog
	client  *tunnelGetFailureClient
	handler *Handler
}

// deleteDuringMoveClient clears the old object's assignment the first time the replacement is written, the way a writer
// that does not take the tunnel policy lock, such as detaching the entry, could. It also records whether the
// assignment API's delete could have taken that lock at that moment, which it must not while the move is in progress.
type deleteDuringMoveClient struct {
	kclient.WithWatch
	t        *testing.T
	lock     func(context.Context, func() error) error
	from, to kclient.ObjectKey
	done     bool
	lockErr  error
}

func writeRemoteEntry(t *testing.T, dir, key, displayName string) {
	t.Helper()
	writeRemoteEntryFile(t, dir, "entry.yaml", key, displayName)
}

func writeRemoteEntryFile(t *testing.T, dir, file, key, displayName string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(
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

// officeTunnel is the tunnel assignTunnel names, allowing the URL writeRemoteEntry gives every entry.
func officeTunnel() *v1.MCPTunnel {
	return &v1.MCPTunnel{
		Name:      "mt1office",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPTunnelSpec{Manifest: types.MCPTunnelManifest{
			DisplayName: "Office",
			AllowedURLs: []string{"https://1.1.1.1/mcp"},
		}},
	}
}

// assignTunnel saves an assignment on the entry for its current source and key, as the admin API does.
func assignTunnel(t *testing.T, client kclient.Client, entry v1.MCPServerCatalogEntry) v1.MCPServerCatalogEntry {
	t.Helper()
	return assignTunnelWithRevision(t, client, entry, "a-revision")
}

// assignTunnelWithRevision is assignTunnel under the given revision of the entry's source, which makes the assignment
// current when it is the revision the catalog records.
func assignTunnelWithRevision(t *testing.T, client kclient.Client, entry v1.MCPServerCatalogEntry, revision string) v1.MCPServerCatalogEntry {
	t.Helper()
	entry.Spec.TunnelAssignment = &v1.CatalogEntryTunnelAssignment{
		SourceURL:   entry.Spec.SourceURL,
		EntryKey:    entry.Spec.Manifest.EntryKey,
		TunnelName:  "mt1office",
		ExpectedURL: "https://1.1.1.1/mcp",
	}
	entry.Annotations[v1.CatalogEntryTunnelSourceRevisionAnnotation] = revision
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

// TestCatalogSyncRenameMovesAssignmentToReplacement checks that renaming an entry in Git replaces its object, as it
// always has, and that a current assignment moves to the replacement: it was approved for the source and key, which
// did not change. The sync keeps the old object until the move has taken its assignment and requests another, which
// removes it when unused, or detaches it without the assignment when servers keep it. An assignment that is no longer
// current, or whose tunnel no longer allows its URL, does not move.
func TestCatalogSyncRenameMovesAssignmentToReplacement(t *testing.T) {
	for _, tt := range []struct {
		name          string
		withServer    bool
		staleRevision bool
		noTunnel      bool
		wantDetached  bool
	}{
		{
			name: "unused entry",
		},
		{
			name:         "entry used by a server",
			withServer:   true,
			wantDetached: true,
		},
		{
			name:          "assignment that is not current",
			staleRevision: true,
		},
		{
			name:     "tunnel that was deleted",
			noTunnel: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRemoteEntry(t, dir, "inventory", "Inventory")
			catalog := testCatalog()
			catalog.Spec.SourceURLs = []string{dir}
			client := newCatalogFakeClient(catalog)
			if !tt.noTunnel {
				require.NoError(t, client.Create(t.Context(), officeTunnel()))
			}
			handler := newParseTestHandler(t)

			syncCatalog(t, handler, client, catalog)
			revision := catalog.TunnelSourceRevision(dir)
			if tt.staleRevision {
				revision = "a-removed-revision"
			}
			entry := assignTunnelWithRevision(t, client, listEntries(t, client)[0], revision)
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
			if !tt.staleRevision {
				require.Len(t, listEntries(t, client), 2, "the old object was removed before the move took its assignment")
				require.Contains(t, catalog.Annotations, v1.MCPCatalogSyncAnnotation, "no sync was requested to remove the old object")
			}
			syncCatalog(t, handler, client, catalog)
			require.NotContains(t, catalog.Annotations, v1.MCPCatalogSyncAnnotation, "the follow-up sync requested another")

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
			if tt.staleRevision || tt.noTunnel {
				require.Nil(t, replacement.Spec.TunnelAssignment, "an assignment that cannot count followed the rename")
			} else {
				require.Equal(t, entry.Spec.TunnelAssignment, replacement.Spec.TunnelAssignment, "the assignment did not follow the rename")
				require.NotNil(t, catalog.CurrentTunnelAssignment(replacement))
			}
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

// TestCatalogSyncKeepsAssignmentWhenEntriesShareAnObjectName checks that an assignment saved on the entry that owns a
// shared object survives the syncs an administrator's own request triggers. Entries are named from their display name
// alone, so two of them, from two sources or with two keys, can share one object; the assignment is stale only when
// none of them is the source and key it was approved for.
func TestCatalogSyncKeepsAssignmentWhenEntriesShareAnObjectName(t *testing.T) {
	for _, tt := range []struct {
		name       string
		twoSources bool
	}{
		{
			name:       "two sources",
			twoSources: true,
		},
		{
			name: "two keys in one source",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			first, second := t.TempDir(), t.TempDir()
			sources := []string{first}
			if tt.twoSources {
				writeRemoteEntry(t, first, "inventory", "Shared Name")
				writeRemoteEntry(t, second, "inventory", "Shared Name")
				sources = []string{first, second}
			} else {
				writeRemoteEntryFile(t, first, "one.yaml", "one", "Shared Name")
				writeRemoteEntryFile(t, first, "two.yaml", "two", "Shared Name")
			}
			catalog := testCatalog()
			catalog.Spec.SourceURLs = sources
			client := newCatalogFakeClient(catalog)
			handler := newParseTestHandler(t)

			syncCatalog(t, handler, client, catalog)
			entries := listEntries(t, client)
			require.Len(t, entries, 1, "entries with one display name must share one object")
			assigned := assignTunnel(t, client, entries[0])

			// The administrator's PUT requests a sync, and the next syncs follow.
			for range 2 {
				syncCatalog(t, handler, client, catalog)
			}

			entries = listEntries(t, client)
			require.Len(t, entries, 1)
			require.Equal(t, assigned.Name, entries[0].Name)
			require.NotNil(t, entries[0].Spec.TunnelAssignment, "a sync cleared the assignment of an entry that still exists")
			require.Contains(t, entries[0].Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
		})
	}
}

// TestCatalogSyncMovesAssignmentDuringPartialSync checks that when Git renames an entry while another file in its source
// fails to parse, the assignment moves to the replacement at once. That sync cannot remove the old object, so without
// the move its assignment would keep counting as current, and keep blocking changes to the tunnel, for as long as the
// parse error lasts. Renaming it back in the same state moves the assignment back to the original object.
func TestCatalogSyncMovesAssignmentDuringPartialSync(t *testing.T) {
	dir := t.TempDir()
	writeRemoteEntry(t, dir, "inventory", "Inventory")
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog, officeTunnel())
	handler := newParseTestHandler(t)

	syncCatalog(t, handler, client, catalog)
	old := listEntries(t, client)[0]
	old = assignTunnelWithRevision(t, client, old, catalog.TunnelSourceRevision(dir))
	require.NotNil(t, catalog.CurrentTunnelAssignment(&old), "the assignment must be current for this test")
	assignedNames := func() []string {
		t.Helper()
		var names []string
		for _, entry := range listEntries(t, client) {
			if catalog.CurrentTunnelAssignment(&entry) != nil {
				names = append(names, entry.Spec.Manifest.Name)
			}
		}
		return names
	}

	writeRemoteEntry(t, dir, "inventory", "Warehouse Inventory")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.yaml"), []byte("name: [unclosed"), 0o600))
	syncCatalog(t, handler, client, catalog)
	require.NotEmpty(t, catalog.Status.SyncErrors, "the sync must be partial for this test")
	require.Len(t, listEntries(t, client), 2, "a partial sync removes nothing")
	require.Equal(t, []string{"Warehouse Inventory"}, assignedNames())

	writeRemoteEntry(t, dir, "inventory", "Inventory")
	syncCatalog(t, handler, client, catalog)
	require.Equal(t, []string{"Inventory"}, assignedNames())

	// The assignment is back on the older object, which Git defines again, while the newer one is a leftover. The API
	// must resolve the older object: a change written to the leftover would be dropped by the next sync, which keeps
	// the assignment the object Git defines already holds.
	resolved, err := catalogvalidation.ResolveSourceEntry(t.Context(), client, catalog, dir, "inventory")
	require.NoError(t, err)
	require.Equal(t, "Inventory", resolved.Spec.Manifest.Name)
	other := officeTunnel()
	other.Name = "mt1other"
	require.NoError(t, client.Create(t.Context(), other))
	resolved.Spec.TunnelAssignment.TunnelName = other.Name
	require.NoError(t, client.Update(t.Context(), resolved))

	syncCatalog(t, handler, client, catalog)
	for _, entry := range listEntries(t, client) {
		if catalog.CurrentTunnelAssignment(&entry) != nil {
			require.Equal(t, "Inventory", entry.Spec.Manifest.Name)
			require.Equal(t, other.Name, entry.Spec.TunnelAssignment.TunnelName)
		}
	}
	require.Equal(t, []string{"Inventory"}, assignedNames())
}

// TestCatalogSyncKeepsAssignmentOfEntryMissingFromPartialSync checks that a parse error alone never clears an
// assignment: an entry whose file cannot be read this time is absent from the sync, which is no evidence that Git
// stopped defining it.
func TestCatalogSyncKeepsAssignmentOfEntryMissingFromPartialSync(t *testing.T) {
	dir := t.TempDir()
	writeRemoteEntry(t, dir, "inventory", "Inventory")
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)

	syncCatalog(t, handler, client, catalog)
	assigned := assignTunnelWithRevision(t, client, listEntries(t, client)[0], catalog.TunnelSourceRevision(dir))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "entry.yaml"), []byte("name: [unclosed"), 0o600))
	syncCatalog(t, handler, client, catalog)
	require.NotEmpty(t, catalog.Status.SyncErrors)

	entries := listEntries(t, client)
	require.Len(t, entries, 1)
	require.Equal(t, assigned.Name, entries[0].Name)
	require.NotNil(t, entries[0].Spec.TunnelAssignment, "a parse error cleared an assignment")
	require.NotNil(t, catalog.CurrentTunnelAssignment(&entries[0]))
}

// TestCatalogSyncKeepsAssignmentWhenAKeyIsDefinedTwice checks that an entry key committed to Git twice by mistake does
// not clear the assignment of the entry that already had it. The reader keeps the first of the two by file order,
// which is not Git saying the key was renamed, so the original must not be treated as superseded, and fixing Git must
// not leave the assignment gone.
func TestCatalogSyncKeepsAssignmentWhenAKeyIsDefinedTwice(t *testing.T) {
	dir := t.TempDir()
	writeRemoteEntryFile(t, dir, "inventory.yaml", "inventory", "Inventory")
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)

	syncCatalog(t, handler, client, catalog)
	assigned := assignTunnelWithRevision(t, client, listEntries(t, client)[0], catalog.TunnelSourceRevision(dir))
	assignmentOf := func() *v1.CatalogEntryTunnelAssignment {
		t.Helper()
		for _, entry := range listEntries(t, client) {
			if entry.Name == assigned.Name {
				return entry.Spec.TunnelAssignment
			}
		}
		t.Fatalf("entry %s is gone", assigned.Name)
		return nil
	}

	// A copy of the file, with a new name and the key left as it was, that sorts before the original.
	writeRemoteEntryFile(t, dir, "a-new.yaml", "inventory", "Brand New")
	syncCatalog(t, handler, client, catalog)
	require.NotEmpty(t, catalog.Status.SyncErrors, "the duplicated key must be reported")
	require.NotNil(t, assignmentOf(), "a duplicated key cleared the assignment of the original entry")

	require.NoError(t, os.Remove(filepath.Join(dir, "a-new.yaml")))
	syncCatalog(t, handler, client, catalog)
	require.Empty(t, catalog.Status.SyncErrors)
	require.NotNil(t, assignmentOf(), "the assignment did not survive Git being fixed")
}

// TestCatalogSyncClearsAssignmentNotOnTheEntryAppliedLast checks that when a second entry takes over a shared object,
// an assignment approved for the entry that no longer is the object is cleared, and does not count again if the
// second entry goes away. Apply writes entries in order, so the object ends up as the last of them.
func TestCatalogSyncClearsAssignmentNotOnTheEntryAppliedLast(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	writeRemoteEntry(t, first, "inventory", "Shared Name")
	writeRemoteEntry(t, second, "inventory", "Shared Name")
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{first}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)

	syncCatalog(t, handler, client, catalog)
	shared := assignTunnelWithRevision(t, client, listEntries(t, client)[0], catalog.TunnelSourceRevision(first))
	require.NotNil(t, catalog.CurrentTunnelAssignment(&shared), "the assignment must be current for this test")
	entryOf := func() v1.MCPServerCatalogEntry {
		t.Helper()
		entries := listEntries(t, client)
		require.Len(t, entries, 1)
		return entries[0]
	}

	catalog.Spec.SourceURLs = []string{first, second}
	require.NoError(t, client.Update(t.Context(), catalog))
	syncCatalog(t, handler, client, catalog)
	got := entryOf()
	require.Equal(t, second, got.Spec.SourceURL, "the last entry must be the one the object reflects")
	require.Nil(t, got.Spec.TunnelAssignment, "an assignment approved for an entry the object no longer is was kept")

	catalog.Spec.SourceURLs = []string{first}
	require.NoError(t, client.Update(t.Context(), catalog))
	syncCatalog(t, handler, client, catalog)
	got = entryOf()
	require.Equal(t, first, got.Spec.SourceURL)
	require.Nil(t, catalog.CurrentTunnelAssignment(&got), "the old approval counts again")
}

// TestCatalogSyncKeepsAssignmentWhenItsReplacementIsNotApplied checks that Git renaming an entry into a name an
// Obot-managed entry already has does not clear the original's assignment. The replacement is dropped as a conflict, so
// the original stays the only object for its key, and clearing it would make every sync wipe what is applied again.
func TestCatalogSyncKeepsAssignmentWhenItsReplacementIsNotApplied(t *testing.T) {
	dir := t.TempDir()
	writeRemoteEntry(t, dir, "inventory", "Inventory")
	writeRemoteEntryFile(t, dir, "other.yaml", "other", "Warehouse Inventory")
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	client := newCatalogFakeClient(catalog)
	handler := newParseTestHandler(t)

	syncCatalog(t, handler, client, catalog)
	var assigned, taken v1.MCPServerCatalogEntry
	for _, listed := range listEntries(t, client) {
		if listed.Spec.Manifest.EntryKey == "inventory" {
			assigned = listed
		} else {
			taken = listed
		}
	}
	assigned = assignTunnelWithRevision(t, client, assigned, catalog.TunnelSourceRevision(dir))
	// An administrator takes over the other entry, so Git no longer manages it.
	taken.Spec.Editable = true
	require.NoError(t, client.Update(t.Context(), &taken))
	require.NoError(t, os.Remove(filepath.Join(dir, "other.yaml")))

	writeRemoteEntry(t, dir, "inventory", "Warehouse Inventory")
	syncCatalog(t, handler, client, catalog)
	require.NotEmpty(t, catalog.Status.SyncErrors, "the replacement must be reported as a conflict")

	for _, listed := range listEntries(t, client) {
		if listed.Name == assigned.Name {
			require.NotNil(t, listed.Spec.TunnelAssignment, "an assignment was cleared for a replacement that was never applied")
			return
		}
	}
	t.Fatal("the original entry is gone")
}

func TestClearSupersededTunnelAssignmentsIgnoresEntriesThatAreNotApplied(t *testing.T) {
	const source = "https://example.com/catalog"
	entry := func(name, key string) *v1.MCPServerCatalogEntry {
		return &v1.MCPServerCatalogEntry{
			Name:      name,
			Namespace: "default",
			Spec: v1.MCPServerCatalogEntrySpec{
				SourceURL: source,
				Manifest:  types.MCPServerCatalogEntryManifest{EntryKey: key},
			},
		}
	}
	stored := entry("shared", "first")
	stored.Spec.TunnelAssignment = &v1.CatalogEntryTunnelAssignment{SourceURL: source, EntryKey: "first"}
	client := newCatalogFakeClient(testCatalog(), stored)
	clearSuperseded := func(objs []kclient.Object) error {
		_, err := clearSupersededTunnelAssignments(t.Context(), client, testCatalog(), objs, nil)
		return err
	}
	assignmentKept := func() bool {
		t.Helper()
		var got v1.MCPServerCatalogEntry
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(stored), &got))
		return got.Spec.TunnelAssignment != nil
	}

	// The entry that would take the shared object was dropped before this runs, so only the first is applied.
	require.NoError(t, clearSuperseded([]kclient.Object{entry("shared", "first")}))
	require.True(t, assignmentKept(), "an assignment was cleared for an entry that was not applied")

	require.NoError(t, clearSuperseded([]kclient.Object{entry("shared", "first"), entry("shared", "second")}))
	require.False(t, assignmentKept(), "an assignment was kept for an entry the object no longer is")
}

// TestMoveTunnelAssignmentsRespectsCurrentState checks that a move planned by sync is written against current storage:
// it does not bring back an assignment an administrator cleared after the move was planned, does not replace one the
// administrator already saved on the replacement, and waits while the replacement does not exist yet. A delete that
// lands while the move is copying the assignment takes the copy back off the replacement.
func TestMoveTunnelAssignmentsRespectsCurrentState(t *testing.T) {
	const source = "https://example.com/catalog"
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{source}
	catalog.SetSources([]string{source})
	revision := catalog.TunnelSourceRevision(source)
	assignment := v1.CatalogEntryTunnelAssignment{SourceURL: source, EntryKey: "inventory", TunnelName: "mt1office", ExpectedURL: "https://1.1.1.1/mcp"}
	entry := func(name string, assigned *v1.CatalogEntryTunnelAssignment) *v1.MCPServerCatalogEntry {
		e := &v1.MCPServerCatalogEntry{
			Name:        name,
			Namespace:   catalog.Namespace,
			Annotations: map[string]string{},
			Spec: v1.MCPServerCatalogEntrySpec{
				MCPCatalogName: catalog.Name,
				SourceURL:      source,
				Manifest:       types.MCPServerCatalogEntryManifest{EntryKey: "inventory"},
			},
		}
		if assigned != nil {
			e.Spec.TunnelAssignment = assigned
			e.Annotations[v1.CatalogEntryTunnelSourceRevisionAnnotation] = revision
		}
		return e
	}
	move := tunnelAssignmentMove{
		from:       kclient.ObjectKey{Namespace: catalog.Namespace, Name: "old"},
		to:         kclient.ObjectKey{Namespace: catalog.Namespace, Name: "new"},
		assignment: assignment,
		revision:   revision,
	}
	own := assignment
	own.TunnelName = "mt1other"

	for _, tt := range []struct {
		name        string
		old         *v1.CatalogEntryTunnelAssignment
		replacement *v1.MCPServerCatalogEntry
		wantOld     *v1.CatalogEntryTunnelAssignment
		wantNew     *v1.CatalogEntryTunnelAssignment
		wantCleared bool
		// deleteDuring clears the old object's assignment just before the move writes the replacement, and checks
		// that the assignment API's delete is locked out meanwhile.
		deleteDuring bool
	}{
		{
			name:        "cleared after planning",
			replacement: entry("new", nil),
		},
		{
			name:        "replacement already assigned",
			old:         &assignment,
			replacement: entry("new", &own),
			wantNew:     &own,
			wantCleared: true,
		},
		{
			name:    "replacement not created",
			old:     &assignment,
			wantOld: &assignment,
		},
		{
			name:         "deleted while moving",
			old:          &assignment,
			replacement:  entry("new", nil),
			deleteDuring: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			objects := []kclient.Object{catalog.DeepCopy(), officeTunnel(), entry("old", tt.old)}
			if tt.replacement != nil {
				objects = append(objects, tt.replacement)
			}
			client := newCatalogFakeClient(objects...)
			handler := newParseTestHandler(t)
			var during *deleteDuringMoveClient
			if tt.deleteDuring {
				during = &deleteDuringMoveClient{WithWatch: client, t: t, lock: handler.gatewayClient.WithTunnelPolicyLock, from: move.from, to: move.to}
				client = during
			}

			cleared, err := handler.moveTunnelAssignments(t.Context(), client, catalog, []tunnelAssignmentMove{move})
			require.NoError(t, err)
			require.Equal(t, tt.wantCleared, cleared)
			if during != nil {
				require.ErrorIs(t, during.lockErr, context.DeadlineExceeded)
			}

			var old, replacement v1.MCPServerCatalogEntry
			require.NoError(t, client.Get(t.Context(), move.from, &old))
			require.Equal(t, tt.wantOld, old.Spec.TunnelAssignment)
			if tt.replacement != nil {
				require.NoError(t, client.Get(t.Context(), move.to, &replacement))
				require.Equal(t, tt.wantNew, replacement.Spec.TunnelAssignment)
			}
		})
	}
}

// TestRenamedToSkipsAnObjectAnotherEntryTakesOver checks that a rename is not followed onto an object that a later
// entry with the same display name ends up as, which would put the assignment on another source's entry.
func TestRenamedToSkipsAnObjectAnotherEntryTakesOver(t *testing.T) {
	from := kclient.ObjectKey{Namespace: "default", Name: "old"}
	to := kclient.ObjectKey{Namespace: "default", Name: "warehouse"}
	renamed := sourceEntryKey{"https://a.example.com", "inventory"}
	desired := map[sourceEntryKey]map[string]struct{}{renamed: {"warehouse": {}}}

	got, ok := renamedTo(from, renamed, desired, map[kclient.ObjectKey]sourceEntryKey{to: renamed})
	require.True(t, ok)
	require.Equal(t, to, got)

	_, ok = renamedTo(from, renamed, desired, map[kclient.ObjectKey]sourceEntryKey{to: {"https://b.example.com", "warehouse"}})
	require.False(t, ok)
}

func (c *tunnelGetFailureClient) Get(ctx context.Context, key kclient.ObjectKey, obj kclient.Object, opts ...kclient.GetOption) error {
	if _, ok := obj.(*v1.MCPTunnel); ok && c.fail {
		return errors.New("storage unavailable")
	}
	return c.WithWatch.Get(ctx, key, obj, opts...)
}

// newTunnelVMCPFixture syncs a remote entry and a Git-managed vMCP that uses it, then assigns the entry a tunnel that
// allows allowedURLs. The assignment is not adopted by the vMCP until the next sync.
func newTunnelVMCPFixture(t *testing.T, allowedURLs ...string) *tunnelVMCPFixture {
	t.Helper()
	dir := t.TempDir()
	writeRemoteEntry(t, dir, "inventory", "Inventory")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "vmcp.yaml"), []byte(fmt.Sprintf(tunnelVMCPYAML, "inventory")), 0o600))
	catalog := testCatalog()
	catalog.Spec.SourceURLs = []string{dir}
	f := &tunnelVMCPFixture{dir: dir, catalog: catalog, client: &tunnelGetFailureClient{WithWatch: newCatalogFakeClient(catalog)}, handler: newParseTestHandler(t)}

	syncCatalog(t, f.handler, f.client, catalog)
	require.Empty(t, catalog.Status.SyncErrors)
	f.setAllowedURLs(t, allowedURLs...)
	assignTunnelWithRevision(t, f.client, listEntries(t, f.client)[0], catalog.TunnelSourceRevision(dir))
	return f
}

func (f *tunnelVMCPFixture) setAllowedURLs(t *testing.T, urls ...string) {
	t.Helper()
	tunnel := &v1.MCPTunnel{Name: "mt1office", Namespace: system.DefaultNamespace}
	err := f.client.Get(t.Context(), kclient.ObjectKeyFromObject(tunnel), tunnel)
	tunnel.Spec.Manifest = types.MCPTunnelManifest{DisplayName: "Office", AllowedURLs: urls}
	if err != nil {
		require.NoError(t, f.client.Create(t.Context(), tunnel))
	} else {
		require.NoError(t, f.client.Update(t.Context(), tunnel))
	}
}

func (f *tunnelVMCPFixture) vmcpTunnel(t *testing.T) string {
	t.Helper()
	var vmcps v1.VMCPList
	require.NoError(t, f.client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	return vmcps.Items[0].Spec.Manifest.Components[0].CatalogEntry.Manifest.RemoteConfig.TunnelName
}

// TestCatalogSyncAdoptsAssignmentIntoVMCPSnapshot checks that the assignment reaches the vMCP snapshot only. The stored
// entry keeps the Git manifest, so the assignment never becomes part of what Git defines.
func TestCatalogSyncAdoptsAssignmentIntoVMCPSnapshot(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")

	syncCatalog(t, f.handler, f.client, f.catalog)

	require.Empty(t, f.catalog.Status.SyncErrors)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
	require.Empty(t, listEntries(t, f.client)[0].Spec.Manifest.RemoteConfig.TunnelName)
}

// TestCatalogSyncKeepsRenamedVMCPWhenAssignmentIsInvalid checks that a vMCP renamed in the same sync that invalidates
// its tunnel assignment keeps its old object. The renamed vMCP cannot be published, so removing the old one would leave
// none.
func TestCatalogSyncKeepsRenamedVMCPWhenAssignmentIsInvalid(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	syncCatalog(t, f.handler, f.client, f.catalog)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))

	f.setAllowedURLs(t, "https://2.2.2.2/*")
	renamed := strings.Replace(fmt.Sprintf(tunnelVMCPYAML, "inventory"), "entryKey: bundle", "entryKey: renamed-bundle", 1)
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "vmcp.yaml"), []byte(renamed), 0o600))
	syncCatalog(t, f.handler, f.client, f.catalog)

	require.Contains(t, f.catalog.Status.SyncErrors[f.dir], `vMCP "Bundle"`)
	// Finalizers keep a deleted vMCP listed, so check that the old one was not deleted.
	var vmcps v1.VMCPList
	require.NoError(t, f.client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Nil(t, vmcps.Items[0].DeletionTimestamp, "the old vMCP was deleted")
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
}

// TestCatalogSyncRemovesEntriesWhenANewVMCPHasAnInvalidAssignment checks that a new vMCP that cannot be published
// because of its tunnel assignment keeps only its own source's vMCPs, and does not stop removals elsewhere.
func TestCatalogSyncRemovesEntriesWhenANewVMCPHasAnInvalidAssignment(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	writeRemoteEntryFile(t, f.dir, "removed.yaml", "removed", "Removed")
	syncCatalog(t, f.handler, f.client, f.catalog)
	require.Len(t, listEntries(t, f.client), 2)

	f.setAllowedURLs(t, "https://2.2.2.2/*")
	require.NoError(t, os.Remove(filepath.Join(f.dir, "removed.yaml")))
	added := strings.Replace(fmt.Sprintf(tunnelVMCPYAML, "inventory"), "entryKey: bundle\ndisplayName: Bundle", "entryKey: added\ndisplayName: Added", 1)
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "added.yaml"), []byte(added), 0o600))
	syncCatalog(t, f.handler, f.client, f.catalog)

	require.Contains(t, f.catalog.Status.SyncErrors[f.dir], `vMCP "Added"`)
	entries := listEntries(t, f.client)
	require.Len(t, entries, 1)
	require.Equal(t, "inventory", entries[0].Spec.Manifest.EntryKey)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
}

// TestCatalogSyncKeepsHeldComponentOAuthCredential checks that a component held on its serving snapshot keeps the
// static OAuth credential reference of that snapshot, not one derived from the new Git manifest.
func TestCatalogSyncKeepsHeldComponentOAuthCredential(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	syncCatalog(t, f.handler, f.client, f.catalog)
	var vmcps v1.VMCPList
	require.NoError(t, f.client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	vmcps.Items[0].Spec.Manifest.Components[0].OAuthCredentialID = "serving-credential"
	require.NoError(t, f.client.Update(t.Context(), &vmcps.Items[0]))

	f.setAllowedURLs(t, "https://2.2.2.2/*")
	syncCatalog(t, f.handler, f.client, f.catalog)

	require.NoError(t, f.client.List(t.Context(), &vmcps))
	require.Len(t, vmcps.Items, 1)
	require.Equal(t, "serving-credential", vmcps.Items[0].Spec.Manifest.Components[0].OAuthCredentialID)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
}

// TestCatalogSyncKeepsSnapshotWhenAssignmentIsInvalid checks that a tunnel that no longer allows the URL leaves the vMCP
// as it was and reports it, without making the rest of the source look incomplete.
func TestCatalogSyncKeepsSnapshotWhenAssignmentIsInvalid(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	syncCatalog(t, f.handler, f.client, f.catalog)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))

	f.setAllowedURLs(t, "https://2.2.2.2/*")
	syncCatalog(t, f.handler, f.client, f.catalog)

	require.Contains(t, f.catalog.Status.SyncErrors[f.dir], `vMCP "Bundle"`)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
}

// TestCatalogSyncAppliesOtherVMCPChangesWhenAssignmentIsInvalid checks that an invalid assignment holds back only its
// component's snapshot. The rest of the vMCP's Git definition, such as a profile or access change, is still applied.
func TestCatalogSyncAppliesOtherVMCPChangesWhenAssignmentIsInvalid(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	syncCatalog(t, f.handler, f.client, f.catalog)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))

	f.setAllowedURLs(t, "https://2.2.2.2/*")
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "vmcp.yaml"), []byte(fmt.Sprintf(tunnelVMCPYAML, "inventory")+"description: changed in Git\n"), 0o600))
	syncCatalog(t, f.handler, f.client, f.catalog)

	require.Contains(t, f.catalog.Status.SyncErrors[f.dir], `vMCP "Bundle"`)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
	var vmcps v1.VMCPList
	require.NoError(t, f.client.List(t.Context(), &vmcps))
	require.Equal(t, "changed in Git", vmcps.Items[0].Spec.Manifest.Description)
}

// TestCatalogSyncFailsWhenAssignmentCannotBeChecked checks that an unreadable tunnel is not taken for an invalid one:
// the sync fails to be retried, and the vMCP is not changed in the meantime.
func TestCatalogSyncFailsWhenAssignmentCannotBeChecked(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")

	f.client.fail = true
	require.NoError(t, f.client.Get(t.Context(), kclient.ObjectKeyFromObject(f.catalog), f.catalog))
	err := f.handler.SyncNow(t.Context(), f.client, router.Key(f.catalog.Namespace, f.catalog.Name))

	require.ErrorContains(t, err, "storage unavailable")
	require.Empty(t, f.vmcpTunnel(t))
}

// TestCatalogSyncDoesNotProjectAssignmentOntoAnotherEntryKey checks that an assignment approved for one key does not
// reach a vMCP when Git gives the stored object another key: the incoming definition and the stored one differ.
func TestCatalogSyncDoesNotProjectAssignmentOntoAnotherEntryKey(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	syncCatalog(t, f.handler, f.client, f.catalog)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))

	writeRemoteEntry(t, f.dir, "warehouse", "Inventory")
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "vmcp.yaml"), []byte(fmt.Sprintf(tunnelVMCPYAML, "warehouse")), 0o600))
	syncCatalog(t, f.handler, f.client, f.catalog)

	require.Empty(t, f.catalog.Status.SyncErrors)
	require.Empty(t, f.vmcpTunnel(t))
}

// TestCatalogSyncKeepsAssignmentInVMCPSnapshotAcrossRename checks the pass in which a Git rename replaces the entry.
// The assignment is still on the old object while vMCPs are prepared, so it is found by its source URL and entry key,
// not by the replacement's name. Otherwise the snapshot would fall back to a direct route, and with a URL changed in the
// same commit it would adopt that URL without the approval the assignment requires.
func TestCatalogSyncKeepsAssignmentInVMCPSnapshotAcrossRename(t *testing.T) {
	for _, tt := range []struct {
		name      string
		url       string
		wantError bool
	}{
		{
			name: "same URL",
			url:  "https://1.1.1.1/mcp",
		},
		{
			name:      "changed URL",
			url:       "https://1.1.1.2/mcp",
			wantError: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newTunnelVMCPFixture(t, "https://1.1.1.1/*", "https://1.1.1.2/*")
			syncCatalog(t, f.handler, f.client, f.catalog)
			require.Equal(t, "mt1office", f.vmcpTunnel(t))

			require.NoError(t, os.WriteFile(filepath.Join(f.dir, "entry.yaml"), []byte(
				"entryKey: inventory\nname: Warehouse\nshortDescription: x\nruntime: remote\nremoteConfig:\n  fixedURL: "+tt.url+"\n",
			), 0o600))

			// The second sync is the follow-up the move requests, which removes the old object.
			for range 2 {
				syncCatalog(t, f.handler, f.client, f.catalog)

				if tt.wantError {
					require.Contains(t, f.catalog.Status.SyncErrors[f.dir], `vMCP "Bundle"`)
				} else {
					require.Empty(t, f.catalog.Status.SyncErrors)
				}
				require.Equal(t, "mt1office", f.vmcpTunnel(t))
				var vmcps v1.VMCPList
				require.NoError(t, f.client.List(t.Context(), &vmcps))
				require.Equal(t, "https://1.1.1.1/mcp", vmcps.Items[0].Spec.Manifest.Components[0].CatalogEntry.Manifest.RemoteConfig.FixedURL)
			}
			var gitManaged int
			for _, entry := range listEntries(t, f.client) {
				if entry.IsGitManaged() {
					gitManaged++
				} else {
					// The held vMCP still serves a snapshot of the old object, so it is detached rather than deleted.
					require.True(t, tt.wantError, "only a held vMCP keeps the old object")
					require.True(t, entry.Spec.Detached)
				}
			}
			require.Equal(t, 1, gitManaged)
		})
	}
}

// TestCatalogSyncUsesAssignmentOfComponentKeyWhenNamesSwap checks that when Git swaps two entries' display names, the
// vMCP component keeps its own entry's assignment in that pass rather than taking the other key's, which the object
// now named for it still holds. EffectiveManifest would ignore the other key's assignment and route directly.
func TestCatalogSyncUsesAssignmentOfComponentKeyWhenNamesSwap(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	writeRemoteEntryFile(t, f.dir, "warehouse.yaml", "warehouse", "Warehouse")
	syncCatalog(t, f.handler, f.client, f.catalog)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
	for _, entry := range listEntries(t, f.client) {
		if entry.Spec.Manifest.EntryKey == "warehouse" {
			assignTunnelWithRevision(t, f.client, entry, f.catalog.TunnelSourceRevision(f.dir))
		}
	}

	writeRemoteEntry(t, f.dir, "inventory", "Warehouse")
	writeRemoteEntryFile(t, f.dir, "warehouse.yaml", "warehouse", "Inventory")
	syncCatalog(t, f.handler, f.client, f.catalog)

	require.Equal(t, "mt1office", f.vmcpTunnel(t))
}

// TestCatalogSyncRemovesEntriesWhenOnlyRoutesFail checks that an invalid route does not make the source look incomplete:
// an entry removed from Git in the same sync is deleted, while the vMCP keeps its previous snapshot.
func TestCatalogSyncRemovesEntriesWhenOnlyRoutesFail(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	writeRemoteEntryFile(t, f.dir, "removed.yaml", "removed", "Removed")
	syncCatalog(t, f.handler, f.client, f.catalog)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
	require.Len(t, listEntries(t, f.client), 2)

	f.setAllowedURLs(t, "https://2.2.2.2/*")
	require.NoError(t, os.Remove(filepath.Join(f.dir, "removed.yaml")))
	syncCatalog(t, f.handler, f.client, f.catalog)

	require.Contains(t, f.catalog.Status.SyncErrors[f.dir], `vMCP "Bundle"`)
	entries := listEntries(t, f.client)
	require.Len(t, entries, 1)
	require.Equal(t, "inventory", entries[0].Spec.Manifest.EntryKey)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
}

func (c *deleteDuringMoveClient) Update(ctx context.Context, obj kclient.Object, opts ...kclient.UpdateOption) error {
	if !c.done && kclient.ObjectKeyFromObject(obj) == c.to {
		c.done = true
		probe, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		c.lockErr = c.lock(probe, func() error { return nil })
		cancel()

		var from v1.MCPServerCatalogEntry
		require.NoError(c.t, c.Get(ctx, c.from, &from))
		from.Spec.TunnelAssignment = nil
		require.NoError(c.t, c.WithWatch.Update(ctx, &from))
	}
	return c.WithWatch.Update(ctx, obj, opts...)
}

// TestCatalogSyncAdoptsAssignmentForObotReference checks a vMCP component that names a Git-synced entry by its stored ID
// (obot::<name>) rather than its source and key. It adopts the entry's tunnel assignment the same way, instead of
// routing directly.
func TestCatalogSyncAdoptsAssignmentForObotReference(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	entryName := listEntries(t, f.client)[0].Name
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "vmcp.yaml"), []byte(fmt.Sprintf(tunnelVMCPYAML, "obot::"+entryName)), 0o600))

	syncCatalog(t, f.handler, f.client, f.catalog)

	require.Empty(t, f.catalog.Status.SyncErrors)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))
}

// TestCatalogSyncMovesAssignmentWhenAnotherEntryTakesTheOldName checks a rename in which the same commit gives the old
// display name, and so the old object, to an entry with no assignment. The assignment still moves to the renamed entry,
// so the vMCP keeps its tunnel after the follow-up sync instead of silently going direct.
func TestCatalogSyncMovesAssignmentWhenAnotherEntryTakesTheOldName(t *testing.T) {
	f := newTunnelVMCPFixture(t, "https://1.1.1.1/*")
	syncCatalog(t, f.handler, f.client, f.catalog)
	require.Equal(t, "mt1office", f.vmcpTunnel(t))

	writeRemoteEntry(t, f.dir, "inventory", "Stock")
	writeRemoteEntryFile(t, f.dir, "other.yaml", "other", "Inventory")
	for range 2 {
		syncCatalog(t, f.handler, f.client, f.catalog)
		require.Empty(t, f.catalog.Status.SyncErrors)
		require.Equal(t, "mt1office", f.vmcpTunnel(t))
	}

	for _, entry := range listEntries(t, f.client) {
		switch entry.Spec.Manifest.EntryKey {
		case "inventory":
			require.NotNil(t, f.catalog.CurrentTunnelAssignment(&entry), "the renamed entry holds the assignment")
		case "other":
			require.Nil(t, entry.Spec.TunnelAssignment, "the entry that took the old name holds none")
		}
	}
}
