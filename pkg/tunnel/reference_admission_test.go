package tunnel

import (
	"context"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/utils"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func passThroughLock(_ context.Context, fn func() error) error { return fn() }

func remoteServer(tunnelName, url string) *v1.MCPServer {
	return &v1.MCPServer{
		Name:      "server",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerSpec{Manifest: types.MCPServerManifest{
			Runtime: types.RuntimeRemote,
			RemoteConfig: &types.RemoteRuntimeConfig{
				URL:        url,
				TunnelName: tunnelName,
			},
		}},
	}
}

func officeTunnel() *v1.MCPTunnel {
	return &v1.MCPTunnel{
		Name:      "mt1office",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPTunnelSpec{Manifest: types.MCPTunnelManifest{
			DisplayName: "Office",
			AllowedURLs: []string{"https://allowed.internal/mcp"},
		}},
	}
}

func TestAdmitRejectsNewRouteOutsideAllowlist(t *testing.T) {
	tunnel := officeTunnel()
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(tunnel).Build()
	admission := NewReferenceAdmitter(storage, passThroughLock, nil)

	err := admission.Admit(t.Context(), remoteServer(tunnel.Name, "https://elsewhere.internal/mcp"), func() error {
		t.Fatal("wrote a route the tunnel does not allow")
		return nil
	})
	require.True(t, apierrors.IsBadRequest(err), "got %v", err)

	written := false
	require.NoError(t, admission.Admit(t.Context(), remoteServer(tunnel.Name, "https://allowed.internal/mcp"), func() error {
		written = true
		return nil
	}))
	require.True(t, written)
}

func TestAdmitAllowsUnchangedInvalidRoute(t *testing.T) {
	ctx := t.Context()
	server := remoteServer("mt1missing", "https://example.com/old")
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(server).Build()
	locked := false
	admission := NewReferenceAdmitter(storage, func(_ context.Context, fn func() error) error {
		locked = true
		defer func() { locked = false }()
		return fn()
	}, nil)
	published := 0
	publish := func() error {
		require.True(t, locked)
		published++
		return nil
	}

	server.Spec.Manifest.Name = "renamed"
	require.NoError(t, admission.Admit(ctx, server, publish))
	require.Equal(t, 1, published)

	server.Spec.Manifest.RemoteConfig.URL = "https://example.com/new"
	require.ErrorContains(t, admission.Admit(ctx, server, publish), "failed to get MCP tunnel")
	require.Equal(t, 1, published)
}

func TestAdmitValidatesReactivatedConnectionSnapshot(t *testing.T) {
	ctx := t.Context()
	component := types.VMCPComponent{ID: "entry"}
	legacy := component
	legacy.SourceDigest = utils.Digest([]any{component, ""})
	legacy.CatalogEntry.Manifest = types.MCPServerCatalogEntryManifest{
		Runtime: types.RuntimeRemote,
		RemoteConfig: &types.RemoteCatalogConfig{
			FixedURL:   "https://example.com/retained",
			TunnelName: "mt1missing",
		},
	}
	vmcp := &v1.VMCP{
		Name:      "bundle",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
			Components: []types.VMCPComponent{component},
		}},
	}
	vmcp.Spec.Manifest.Components[0].ToolPrefix = "changed_"
	instance := &v1.VMCPInstance{
		Name:      "connection",
		Namespace: vmcp.Namespace,
		Spec: v1.VMCPInstanceSpec{
			Manifest:         types.VMCPInstanceManifest{VMCPID: vmcp.Name},
			LegacyComponents: []types.VMCPComponent{legacy},
		},
	}
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(vmcp, instance).
		WithIndex(instance, "spec.manifest.vmcpID", func(obj kclient.Object) []string {
			return []string{obj.(*v1.VMCPInstance).Spec.Manifest.VMCPID}
		}).Build()
	admission := NewReferenceAdmitter(storage, passThroughLock, nil)
	vmcp.Spec.Manifest.Components[0] = component
	require.ErrorContains(t, admission.Admit(ctx, vmcp, func() error {
		t.Fatal("published a vMCP that reactivated an invalid retained tunnel")
		return nil
	}), "failed to get MCP tunnel")
}

func TestAdmitSkipsLockWithoutTunnelReference(t *testing.T) {
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
	locks := 0
	admission := NewReferenceAdmitter(storage, func(_ context.Context, fn func() error) error {
		locks++
		return fn()
	}, nil)

	for _, obj := range []kclient.Object{
		remoteServer("", "https://example.com/mcp"),
		&v1.MCPServerCatalogEntry{Name: "entry", Namespace: system.DefaultNamespace},
		&v1.VMCPInstance{Name: "connection", Namespace: system.DefaultNamespace},
		&v1.MCPTunnel{Name: "mt1office"},
	} {
		published := 0
		require.NoError(t, admission.Admit(t.Context(), obj, func() error {
			published++
			return nil
		}))
		require.Equal(t, 1, published)
	}
	require.Zero(t, locks, "a write with no tunnel reference took the tunnel policy lock")
}

// retainedTunnelComponent returns a snapshot of component, as a migrated connection retains it, that routes through
// tunnelName.
func retainedTunnelComponent(component types.VMCPComponent, tunnelName string) types.VMCPComponent {
	legacy := component
	legacy.SourceDigest = utils.Digest([]any{component, ""})
	legacy.CatalogEntry.Manifest = types.MCPServerCatalogEntryManifest{
		Runtime:      types.RuntimeRemote,
		RemoteConfig: &types.RemoteCatalogConfig{FixedURL: "https://example.com/retained", TunnelName: tunnelName},
	}
	return legacy
}

// TestAdmitLocksVMCPWriteOnlyWithTunnelRoutes checks that a vMCP write takes the tunnel policy lock only when it could
// publish a tunnel route: when it names a tunnel itself, or a connection retains a snapshot that does, matching or not.
func TestAdmitLocksVMCPWriteOnlyWithTunnelRoutes(t *testing.T) {
	component := types.VMCPComponent{ID: "entry"}
	tunneled := component
	tunneled.CatalogEntry.Manifest = types.MCPServerCatalogEntryManifest{
		Runtime:      types.RuntimeRemote,
		RemoteConfig: &types.RemoteCatalogConfig{FixedURL: "https://allowed.internal/mcp", TunnelName: "mt1office"},
	}
	// The stored component has changed since the connection retained its snapshot, so the snapshot is inactive.
	changed := component
	changed.ToolPrefix = "changed_"

	for _, tt := range []struct {
		name      string
		component types.VMCPComponent
		retained  []types.VMCPComponent
		wantLocks int
	}{
		{
			name:      "no tunnel anywhere",
			component: changed,
		},
		{
			name:      "retained snapshot without a tunnel",
			component: changed,
			retained:  []types.VMCPComponent{retainedTunnelComponent(component, "")},
		},
		{
			name:      "inactive retained snapshot with a tunnel",
			component: changed,
			retained:  []types.VMCPComponent{retainedTunnelComponent(component, "mt1office")},
			wantLocks: 1,
		},
		{
			name:      "component names a tunnel",
			component: tunneled,
			wantLocks: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			vmcp := &v1.VMCP{
				Name:      "bundle",
				Namespace: system.DefaultNamespace,
				Spec:      v1.VMCPSpec{Manifest: types.VMCPManifest{Components: []types.VMCPComponent{tt.component}}},
			}
			instance := &v1.VMCPInstance{
				Name:      "connection",
				Namespace: vmcp.Namespace,
				Spec: v1.VMCPInstanceSpec{
					Manifest:         types.VMCPInstanceManifest{VMCPID: vmcp.Name},
					LegacyComponents: tt.retained,
				},
			}
			storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(vmcp, instance, officeTunnel()).
				WithIndex(instance, "spec.manifest.vmcpID", func(obj kclient.Object) []string {
					return []string{obj.(*v1.VMCPInstance).Spec.Manifest.VMCPID}
				}).Build()
			locks := 0
			admission := NewReferenceAdmitter(storage, func(_ context.Context, fn func() error) error {
				locks++
				return fn()
			}, nil)

			require.NoError(t, admission.Admit(t.Context(), vmcp, func() error { return nil }))
			require.Equal(t, tt.wantLocks, locks)
		})
	}
}

// TestAdmitValidatesRetainedRouteWhenConnectionAddsIt checks that a connection's write validates every retained tunnel
// route it adds, even one whose snapshot does not match the vMCP's current component. A later vMCP update that makes it
// match again takes no lock if it sees no retained route yet, so the route must be valid from the moment it is retained.
// A retained route the connection already had is left alone, as any unchanged route is.
func TestAdmitValidatesRetainedRouteWhenConnectionAddsIt(t *testing.T) {
	component := types.VMCPComponent{ID: "entry"}
	vmcp := &v1.VMCP{
		Name:      "bundle",
		Namespace: system.DefaultNamespace,
		Spec:      v1.VMCPSpec{Manifest: types.VMCPManifest{Components: []types.VMCPComponent{component}}},
	}
	vmcp.Spec.Manifest.Components[0].ToolPrefix = "changed_"
	instance := &v1.VMCPInstance{
		Name:      "connection",
		Namespace: vmcp.Namespace,
		Spec:      v1.VMCPInstanceSpec{Manifest: types.VMCPInstanceManifest{VMCPID: vmcp.Name}},
	}
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(vmcp, instance).Build()
	admission := NewReferenceAdmitter(storage, passThroughLock, nil)

	retaining := instance.DeepCopy()
	retaining.Spec.LegacyComponents = []types.VMCPComponent{retainedTunnelComponent(component, "mt1missing")}
	require.ErrorContains(t, admission.Admit(t.Context(), retaining, func() error {
		t.Fatal("a connection retained a tunnel route nobody checked")
		return nil
	}), "failed to get MCP tunnel")

	// Stored as it was before this check existed, the same retained route is unchanged by a later write.
	require.NoError(t, storage.Update(t.Context(), retaining))
	published := 0
	require.NoError(t, admission.Admit(t.Context(), retaining, func() error {
		published++
		return nil
	}))
	require.Equal(t, 1, published)
}

func TestAdmitCallsNext(t *testing.T) {
	tunnel := officeTunnel()
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(tunnel).Build()
	var admitted []kclient.Object
	admission := NewReferenceAdmitter(storage, passThroughLock, func(_ context.Context, obj kclient.Object, write func() error) error {
		admitted = append(admitted, obj)
		return write()
	})

	for _, obj := range []kclient.Object{
		remoteServer("", "https://example.com/mcp"),
		remoteServer(tunnel.Name, "https://allowed.internal/mcp"),
	} {
		written := false
		require.NoError(t, admission.Admit(t.Context(), obj, func() error {
			written = true
			return nil
		}))
		require.True(t, written)
	}
	require.Len(t, admitted, 2)
}
