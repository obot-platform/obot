package tunnel

import (
	"context"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/utils"
	"github.com/stretchr/testify/require"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestTunnelReferenceAdmissionAllowsUnchangedReferences(t *testing.T) {
	ctx := t.Context()
	server := &v1.MCPServer{
		Name:      "server",
		Namespace: "default",
		Spec: v1.MCPServerSpec{Manifest: types.MCPServerManifest{
			Runtime: types.RuntimeRemote,
			RemoteConfig: &types.RemoteRuntimeConfig{
				URL:        "https://example.com/old",
				TunnelName: "mt1missing",
			},
		}},
	}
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

func TestTunnelReferenceAdmissionValidatesReactivatedConnectionSnapshot(t *testing.T) {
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
		Namespace: "default",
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
	admission := NewReferenceAdmitter(storage, func(_ context.Context, fn func() error) error { return fn() }, nil)
	vmcp.Spec.Manifest.Components[0] = component
	require.ErrorContains(t, admission.Admit(ctx, vmcp, func() error {
		t.Fatal("published a vMCP that reactivated an invalid retained tunnel")
		return nil
	}), "failed to get MCP tunnel")
}

func TestTunnelReferenceAdmissionSkipsTheLockWithoutTunnelReferences(t *testing.T) {
	vmcp := &v1.VMCP{
		Name:      "bundle",
		Namespace: "default",
		Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
			Components: []types.VMCPComponent{{ID: "entry"}},
		}},
	}
	instance := &v1.VMCPInstance{Name: "connection", Namespace: "default"}
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(vmcp).
		WithIndex(instance, "spec.manifest.vmcpID", func(obj kclient.Object) []string {
			return []string{obj.(*v1.VMCPInstance).Spec.Manifest.VMCPID}
		}).Build()
	locks := 0
	admission := NewReferenceAdmitter(storage, func(_ context.Context, fn func() error) error {
		locks++
		return fn()
	}, nil)

	published := 0
	require.NoError(t, admission.Admit(t.Context(), vmcp, func() error {
		published++
		return nil
	}))
	require.Equal(t, 1, published)
	require.Zero(t, locks, "a write with no tunnel reference took the tunnel policy lock")
}
