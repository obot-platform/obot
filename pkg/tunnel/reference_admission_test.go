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
	vmcp := &v1.VMCP{
		Name:      "bundle",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
			Components: []types.VMCPComponent{{ID: "entry"}},
		}},
	}
	instance := &v1.VMCPInstance{Name: "connection", Namespace: system.DefaultNamespace}
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(vmcp).
		WithIndex(instance, "spec.manifest.vmcpID", func(obj kclient.Object) []string {
			return []string{obj.(*v1.VMCPInstance).Spec.Manifest.VMCPID}
		}).Build()
	locks := 0
	admission := NewReferenceAdmitter(storage, func(_ context.Context, fn func() error) error {
		locks++
		return fn()
	}, nil)

	for _, obj := range []kclient.Object{vmcp, remoteServer("", "https://example.com/mcp"), &v1.MCPTunnel{Name: "mt1office"}} {
		published := 0
		require.NoError(t, admission.Admit(t.Context(), obj, func() error {
			published++
			return nil
		}))
		require.Equal(t, 1, published)
	}
	require.Zero(t, locks, "a write with no tunnel reference took the tunnel policy lock")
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
