package mcpcatalog

import (
	"context"
	"errors"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestEffectiveManifest(t *testing.T) {
	const (
		source = "https://example.com/catalog"
		url    = "https://1.1.1.1/mcp"
	)
	assignment := func() *v1.CatalogEntryTunnelAssignment {
		return &v1.CatalogEntryTunnelAssignment{
			SourceURL:   source,
			EntryKey:    "inventory",
			TunnelName:  "mt1office",
			ExpectedURL: url,
		}
	}

	tests := []struct {
		name           string
		assignment     *v1.CatalogEntryTunnelAssignment
		staleRevision  bool
		noCatalog      bool
		failCatalogGet bool
		fixedURL       string
		wantTunnel     string
		wantInvalid    bool
		wantOtherErr   bool
	}{
		{
			name:     "no assignment",
			fixedURL: url,
		},
		{
			name: "assignment for another source",
			assignment: func() *v1.CatalogEntryTunnelAssignment {
				a := assignment()
				a.SourceURL = "https://example.com/other"
				return a
			}(),
			fixedURL: url,
		},
		{
			name: "assignment for another entry key",
			assignment: func() *v1.CatalogEntryTunnelAssignment {
				a := assignment()
				a.EntryKey = "other"
				return a
			}(),
			fixedURL: url,
		},
		{
			name:          "assignment not current",
			assignment:    assignment(),
			staleRevision: true,
			fixedURL:      url,
		},
		{
			name:       "catalog not found",
			assignment: assignment(),
			noCatalog:  true,
			fixedURL:   url,
		},
		{
			name:       "current assignment",
			assignment: assignment(),
			fixedURL:   url,
			wantTunnel: "mt1office",
		},
		{
			name:        "expected URL differs from fixed URL",
			assignment:  assignment(),
			fixedURL:    "https://1.1.1.1/changed",
			wantInvalid: true,
		},
		{
			name:           "catalog read fails",
			assignment:     assignment(),
			failCatalogGet: true,
			fixedURL:       url,
			wantOtherErr:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			catalog := &v1.MCPCatalog{Name: "catalog", Namespace: "default"}
			catalog.SetSources([]string{source})

			entry := &v1.MCPServerCatalogEntry{
				Name:      "entry",
				Namespace: "default",
				Spec: v1.MCPServerCatalogEntrySpec{
					MCPCatalogName:   catalog.Name,
					SourceURL:        source,
					TunnelAssignment: tt.assignment,
					Manifest: types.MCPServerCatalogEntryManifest{
						EntryKey:     "inventory",
						Runtime:      types.RuntimeRemote,
						RemoteConfig: &types.RemoteCatalogConfig{FixedURL: tt.fixedURL},
					},
				},
			}
			entry.Annotations = map[string]string{
				v1.CatalogEntryTunnelSourceRevisionAnnotation: catalog.TunnelSourceRevision(source),
			}
			if tt.staleRevision {
				entry.Annotations[v1.CatalogEntryTunnelSourceRevisionAnnotation] = "old"
			}

			scheme := runtime.NewScheme()
			scheme.AddKnownTypes(v1.SchemeGroupVersion, &v1.MCPCatalog{}, &v1.MCPTunnel{})
			builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&v1.MCPTunnel{
				Name:      "mt1office",
				Namespace: "default",
				Spec: v1.MCPTunnelSpec{
					Manifest: types.MCPTunnelManifest{DisplayName: "Office", AllowedURLs: []string{"https://1.1.1.1/*"}},
				},
			})
			if !tt.noCatalog {
				builder = builder.WithObjects(catalog)
			}
			if tt.failCatalogGet {
				builder = builder.WithInterceptorFuncs(interceptor.Funcs{
					Get: func(context.Context, kclient.WithWatch, kclient.ObjectKey, kclient.Object, ...kclient.GetOption) error {
						return errors.New("storage unavailable")
					},
				})
			}

			got, err := EffectiveManifest(t.Context(), builder.Build(), entry, entry)
			switch {
			case tt.wantInvalid:
				require.Error(t, err)
				require.True(t, tunnel.IsInvalidReference(err))
			case tt.wantOtherErr:
				require.Error(t, err)
				require.False(t, tunnel.IsInvalidReference(err))
			default:
				require.NoError(t, err)
				require.Equal(t, tt.wantTunnel, got.RemoteConfig.TunnelName)
			}
			require.Empty(t, entry.Spec.Manifest.RemoteConfig.TunnelName, "the Git manifest must not be mutated")
		})
	}
}

// TestComponentManifest checks how a vMCP component finds its entry's tunnel assignment by source URL and entry key: on
// the entry itself, on the object that replaced it after a rename, or, for an entry Git removed, from the tunnel the
// component deploys.
func TestComponentManifest(t *testing.T) {
	const (
		source = "https://example.com/catalog"
		url    = "https://1.1.1.1/mcp"
	)
	catalog := &v1.MCPCatalog{Name: "catalog", Namespace: "default"}
	catalog.SetSources([]string{source, "https://example.com/other"})
	newEntry := func(name, sourceURL, tunnelName string, created int64) *v1.MCPServerCatalogEntry {
		entry := &v1.MCPServerCatalogEntry{
			Name:              name,
			Namespace:         "default",
			CreationTimestamp: metav1.Unix(created, 0),
			Annotations:       map[string]string{v1.CatalogEntryTunnelSourceRevisionAnnotation: catalog.TunnelSourceRevision(sourceURL)},
			Spec: v1.MCPServerCatalogEntrySpec{
				MCPCatalogName: catalog.Name,
				SourceURL:      sourceURL,
				Manifest: types.MCPServerCatalogEntryManifest{
					EntryKey:     "inventory",
					Runtime:      types.RuntimeRemote,
					RemoteConfig: &types.RemoteCatalogConfig{FixedURL: url},
				},
			},
		}
		if tunnelName != "" {
			entry.Spec.TunnelAssignment = &v1.CatalogEntryTunnelAssignment{
				SourceURL:   sourceURL,
				EntryKey:    "inventory",
				TunnelName:  tunnelName,
				ExpectedURL: url,
			}
		}
		return entry
	}
	detach := func(entry *v1.MCPServerCatalogEntry) *v1.MCPServerCatalogEntry {
		entry.Spec.Detached = true
		entry.Spec.TunnelAssignment = nil
		delete(entry.Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
		return entry
	}
	deployedThrough := func(tunnelName string) *types.MCPServerCatalogEntryManifest {
		return &types.MCPServerCatalogEntryManifest{
			Runtime:      types.RuntimeRemote,
			RemoteConfig: &types.RemoteCatalogConfig{FixedURL: url, TunnelName: tunnelName},
		}
	}

	tests := []struct {
		name        string
		entry       *v1.MCPServerCatalogEntry
		others      []kclient.Object
		noCatalog   bool
		deployed    *types.MCPServerCatalogEntryManifest
		wantTunnel  string
		wantInvalid bool
	}{
		{
			name:       "the entry's own assignment",
			entry:      newEntry("entry", source, "mt1office", 1),
			wantTunnel: "mt1office",
		},
		{
			name:       "renamed: the replacement holds the assignment",
			entry:      detach(newEntry("entry", source, "", 1)),
			others:     []kclient.Object{newEntry("renamed", source, "mt1office", 2)},
			deployed:   deployedThrough("mt1office"),
			wantTunnel: "mt1office",
		},
		{
			name:  "rename pending: the newest of two holders wins",
			entry: newEntry("entry", source, "", 1),
			others: []kclient.Object{
				newEntry("a-older", source, "mt1office", 2),
				newEntry("b-newer", source, "mt1other", 3),
			},
			wantTunnel: "mt1other",
		},
		{
			name:     "renamed, then the assignment was cleared",
			entry:    detach(newEntry("entry", source, "", 1)),
			others:   []kclient.Object{newEntry("renamed", source, "", 2)},
			deployed: deployedThrough("mt1office"),
		},
		{
			name:     "an assignment for the same key from another source is ignored",
			entry:    newEntry("entry", source, "", 1),
			others:   []kclient.Object{newEntry("other", "https://example.com/other", "mt1office", 2)},
			deployed: deployedThrough("mt1office"),
		},
		{
			name:  "renamed, then the URL changed and the replacement was approved for it: keeps the deployed route",
			entry: detach(newEntry("entry", source, "", 1)),
			others: []kclient.Object{func() kclient.Object {
				replacement := newEntry("renamed", source, "mt1office", 2)
				replacement.Spec.Manifest.RemoteConfig.FixedURL = "https://1.1.1.1/changed"
				replacement.Spec.TunnelAssignment.ExpectedURL = "https://1.1.1.1/changed"
				return replacement
			}()},
			deployed:   deployedThrough("mt1office"),
			wantTunnel: "mt1office",
		},
		{
			name:       "removed: keeps the deployed tunnel",
			entry:      detach(newEntry("entry", source, "", 1)),
			deployed:   deployedThrough("mt1office"),
			wantTunnel: "mt1office",
		},
		{
			name:       "removed, and the catalog is gone: keeps the deployed tunnel",
			entry:      detach(newEntry("entry", source, "", 1)),
			noCatalog:  true,
			deployed:   deployedThrough("mt1office"),
			wantTunnel: "mt1office",
		},
		{
			name:        "removed, and the tunnel no longer allows the URL",
			entry:       detach(newEntry("entry", source, "", 1)),
			deployed:    deployedThrough("mt1narrowed"),
			wantInvalid: true,
		},
		{
			name:  "removed, and never tunneled",
			entry: detach(newEntry("entry", source, "", 1)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			scheme.AddKnownTypes(v1.SchemeGroupVersion, &v1.MCPCatalog{}, &v1.MCPTunnel{}, &v1.MCPServerCatalogEntry{}, &v1.MCPServerCatalogEntryList{})
			newTunnel := func(name, allowed string) *v1.MCPTunnel {
				return &v1.MCPTunnel{
					Name:      name,
					Namespace: "default",
					Spec:      v1.MCPTunnelSpec{Manifest: types.MCPTunnelManifest{DisplayName: name, AllowedURLs: []string{allowed}}},
				}
			}
			objects := append([]kclient.Object{
				tt.entry,
				newTunnel("mt1office", "https://1.1.1.1/*"),
				newTunnel("mt1other", "https://1.1.1.1/*"),
				newTunnel("mt1narrowed", "https://3.3.3.3/*"),
			}, tt.others...)
			if !tt.noCatalog {
				objects = append(objects, catalog.DeepCopy())
			}
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).
				WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(obj kclient.Object) []string {
					return []string{obj.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
				}).Build()

			got, err := ComponentManifest(t.Context(), client, tt.entry, tt.deployed)
			if tt.wantInvalid {
				require.True(t, tunnel.IsInvalidReference(err), "got %v", err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantTunnel, got.RemoteConfig.TunnelName)
			require.Empty(t, tt.entry.Spec.Manifest.RemoteConfig.TunnelName, "the Git manifest must not be mutated")
		})
	}
}
