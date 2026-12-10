package tunnel

import (
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/utils"
	"github.com/stretchr/testify/require"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestListDependencies(t *testing.T) {
	const (
		tunnelName = "mt1office"
		source     = "https://example.com/catalog"
		target     = "https://inventory.internal/mcp"
	)
	ns := system.DefaultNamespace
	tunneled := types.MCPServerCatalogEntryManifest{
		Runtime:      types.RuntimeRemote,
		RemoteConfig: &types.RemoteCatalogConfig{FixedURL: target, TunnelName: tunnelName},
	}

	catalog := &v1.MCPCatalog{Name: "default", Namespace: ns}
	catalog.SetSources([]string{source})
	assigned := &v1.MCPServerCatalogEntry{
		Name:        "inventory",
		Namespace:   ns,
		Annotations: map[string]string{v1.CatalogEntryTunnelSourceRevisionAnnotation: catalog.TunnelSourceRevision(source)},
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			SourceURL:      source,
			Manifest:       types.MCPServerCatalogEntryManifest{EntryKey: "inventory"},
			TunnelAssignment: &v1.CatalogEntryTunnelAssignment{
				SourceURL:   source,
				EntryKey:    "inventory",
				TunnelName:  tunnelName,
				ExpectedURL: target,
			},
		},
	}

	// The definition's component no longer uses the tunnel; only the connection's retained snapshot does.
	component := types.VMCPComponent{
		ID:                      "inventory",
		MCPServerCatalogEntryID: "removed-entry",
	}
	legacy := component
	legacy.CatalogEntry = types.MCPServerCatalogEntrySnapshot{Manifest: tunneled}
	legacy.SourceDigest = utils.Digest([]any{component, ""})

	tests := []struct {
		name    string
		objects []kclient.Object
		want    []Dependency
	}{
		{
			name: "catalog entry manifest",
			objects: []kclient.Object{&v1.MCPServerCatalogEntry{
				Name:      "accounting",
				Namespace: ns,
				Spec: v1.MCPServerCatalogEntrySpec{Manifest: types.MCPServerCatalogEntryManifest{
					Name:         "Accounting MCP",
					Runtime:      types.RuntimeRemote,
					RemoteConfig: &types.RemoteCatalogConfig{Hostname: "accounting.internal", TunnelName: tunnelName},
				}},
			}},
			want: []Dependency{{
				Description: `catalog entry "Accounting MCP" (accounting)`,
				Target:      "accounting.internal",
			}},
		},
		{
			name:    "current saved assignment",
			objects: []kclient.Object{catalog.DeepCopy(), assigned.DeepCopy()},
			want: []Dependency{{
				Description: "catalog entry inventory saved assignment",
				Target:      target,
			}},
		},
		{
			name: "vMCP component snapshot",
			objects: []kclient.Object{&v1.VMCP{
				Name:      "bundle",
				Namespace: ns,
				Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{Components: []types.VMCPComponent{{
					ID:           "inventory",
					CatalogEntry: types.MCPServerCatalogEntrySnapshot{Manifest: tunneled},
				}}}},
			}},
			want: []Dependency{{
				Description: "vMCP bundle component inventory",
				Target:      target,
			}},
		},
		{
			name: "retained legacy component only",
			objects: []kclient.Object{
				&v1.VMCP{
					Name:      "bundle",
					Namespace: ns,
					Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
						Components: []types.VMCPComponent{component},
					}},
				},
				&v1.VMCPInstance{
					Name:      "connection",
					Namespace: ns,
					Spec: v1.VMCPInstanceSpec{
						Manifest:         types.VMCPInstanceManifest{VMCPID: "bundle"},
						LegacyComponents: []types.VMCPComponent{legacy},
					},
				},
			},
			want: []Dependency{{
				Description: "vMCP connection connection component inventory",
				Target:      target,
			}},
		},
		{
			name: "remote MCP server",
			objects: []kclient.Object{&v1.MCPServer{
				Name:      "backing",
				Namespace: ns,
				Spec: v1.MCPServerSpec{Manifest: types.MCPServerManifest{
					Runtime:      types.RuntimeRemote,
					RemoteConfig: &types.RemoteRuntimeConfig{URL: target, TunnelName: tunnelName},
				}},
			}},
			want: []Dependency{{
				Description: "MCP server backing",
				Target:      target,
			}},
		},
		{
			name: "another tunnel",
			objects: []kclient.Object{&v1.MCPServer{
				Name:      "backing",
				Namespace: ns,
				Spec: v1.MCPServerSpec{Manifest: types.MCPServerManifest{
					Runtime:      types.RuntimeRemote,
					RemoteConfig: &types.RemoteRuntimeConfig{URL: target, TunnelName: "mt1other"},
				}},
			}},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewClientBuilder().WithScheme(storagescheme.Scheme).WithObjects(tt.objects...).Build()
			got, err := ListDependencies(t.Context(), client, ns, tunnelName)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
