package mcpcatalog

import (
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestResolveSourceEntry(t *testing.T) {
	const source = "https://example.com/catalog?ref=main"
	catalog := &v1.MCPCatalog{
		ObjectMeta: metav1.ObjectMeta{Name: "catalog", Namespace: "default"},
		Spec: v1.MCPCatalogSpec{
			SourceURLs: []string{source},
		},
	}
	entry := &v1.MCPServerCatalogEntry{
		ObjectMeta: metav1.ObjectMeta{Name: "renamed-entry", Namespace: "default"},
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			SourceURL:      source,
			Manifest:       types.MCPServerCatalogEntryManifest{EntryKey: "inventory"},
		},
	}
	otherSource := entry.DeepCopy()
	otherSource.Name = "other-source-entry"
	otherSource.Spec.SourceURL = "https://example.com/catalog?ref=dev"
	detached := entry.DeepCopy()
	detached.Name = "detached-entry"
	detached.Spec.Detached = true

	scheme := runtime.NewScheme()
	scheme.AddKnownTypes(v1.SchemeGroupVersion, &v1.MCPServerCatalogEntry{}, &v1.MCPServerCatalogEntryList{})
	client := fake.NewClientBuilder().WithScheme(scheme).
		WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithObjects(entry, otherSource, detached).Build()

	got, err := ResolveSourceEntry(t.Context(), client, catalog, source, "inventory")
	require.NoError(t, err)
	require.Equal(t, entry.Name, got.Name)

	_, err = ResolveSourceEntry(t.Context(), client, catalog, otherSource.Spec.SourceURL, "inventory")
	require.ErrorContains(t, err, "synced catalog entry not found")

	_, err = ResolveSourceEntry(t.Context(), client, catalog, "https://token@example.com/catalog?ref=main", "inventory")
	require.ErrorContains(t, err, "without embedded credentials")

	duplicate := entry.DeepCopy()
	duplicate.Name = "duplicate-entry"
	duplicate.ResourceVersion = ""
	require.NoError(t, client.Create(t.Context(), duplicate))
	_, err = ResolveSourceEntry(t.Context(), client, catalog, source, "inventory")
	require.ErrorContains(t, err, "synced catalog entry key is ambiguous")
}

// TestResolveSourceEntryAfterRenameLeftTheOldObject checks that when a rename left the old object in place, the lookup
// takes the one created last, which Git now defines, and still reports objects it cannot tell apart as ambiguous.
func TestResolveSourceEntryAfterRenameLeftTheOldObject(t *testing.T) {
	const source = "https://example.com/catalog"
	catalog := &v1.MCPCatalog{
		ObjectMeta: metav1.ObjectMeta{Name: "catalog", Namespace: "default"},
		Spec: v1.MCPCatalogSpec{
			SourceURLs: []string{source},
		},
	}
	entry := func(name string, created time.Time) *v1.MCPServerCatalogEntry {
		return &v1.MCPServerCatalogEntry{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", CreationTimestamp: metav1.NewTime(created)},
			Spec: v1.MCPServerCatalogEntrySpec{
				MCPCatalogName: catalog.Name,
				SourceURL:      source,
				Manifest:       types.MCPServerCatalogEntryManifest{EntryKey: "inventory"},
			},
		}
	}
	earlier := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	later := earlier.Add(time.Hour)

	for _, tt := range []struct {
		name      string
		entries   []kclient.Object
		want      string
		ambiguous bool
	}{
		{
			name:    "the replacement is the newest",
			entries: []kclient.Object{entry("old-name", earlier), entry("new-name", later)},
			want:    "new-name",
		},
		{
			name:    "the order they are stored in does not matter",
			entries: []kclient.Object{entry("new-name", later), entry("old-name", earlier)},
			want:    "new-name",
		},
		{
			name:    "three objects take the newest",
			entries: []kclient.Object{entry("oldest", earlier), entry("newest", later.Add(time.Hour)), entry("middle", later)},
			want:    "newest",
		},
		{
			name:      "objects created at the same time cannot be told apart",
			entries:   []kclient.Object{entry("one", earlier), entry("two", earlier)},
			ambiguous: true,
		},
		{
			name:    "a tie among older objects does not matter",
			entries: []kclient.Object{entry("one", earlier), entry("two", earlier), entry("newest", later)},
			want:    "newest",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			scheme.AddKnownTypes(v1.SchemeGroupVersion, &v1.MCPServerCatalogEntry{}, &v1.MCPServerCatalogEntryList{})
			client := fake.NewClientBuilder().WithScheme(scheme).
				WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(obj kclient.Object) []string {
					return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
				}).
				WithObjects(tt.entries...).Build()

			got, err := ResolveSourceEntry(t.Context(), client, catalog, source, "inventory")
			if tt.ambiguous {
				require.ErrorContains(t, err, "synced catalog entry key is ambiguous")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got.Name)
		})
	}
}
