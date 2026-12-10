package mcpcatalog

import (
	"context"
	"errors"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/stretchr/testify/require"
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
