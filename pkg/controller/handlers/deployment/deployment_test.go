package deployment

import (
	"testing"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type liveSessionManager struct{}

func (*liveSessionManager) MCPRuntimeBackend() string {
	return mcp.RuntimeBackendKubernetes
}

func TestUpdateMCPServerStatusUsesCurrentResourceMaximums(t *testing.T) {
	oldMaximum := resource.MustParse("5m")
	newMaximum := resource.MustParse("10m")
	oldSettingsSpec := v1.K8sSettingsSpec{MaxCPURequest: &oldMaximum}
	newSettingsSpec := v1.K8sSettingsSpec{MaxCPURequest: &newMaximum}
	oldHash := mcp.ComputeK8sSettingsHash(
		oldSettingsSpec,
		nil,
		types.RuntimeNPX,
		nil,
	)
	newHash := mcp.ComputeK8sSettingsHash(
		newSettingsSpec,
		nil,
		types.RuntimeNPX,
		nil,
	)
	require.NotEqual(t, oldHash, newHash)

	server := &v1.MCPServer{
		Name:      "mcp-server",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerSpec{
			Manifest: types.MCPServerManifest{Runtime: types.RuntimeNPX},
		},
		Status: v1.MCPServerStatus{
			K8sSettingsHash: oldHash,
			NeedsK8sUpdate:  true,
		},
	}
	settings := &v1.K8sSettings{
		Name:      system.K8sSettingsName,
		Namespace: system.DefaultNamespace,
		Spec:      newSettingsSpec,
	}
	storageClient := fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithStatusSubresource(&v1.MCPServer{}).
		WithObjects(server, settings).
		Build()
	manager := &liveSessionManager{}
	handler := &Handler{
		mcpDeploymentNamespace: "obot-mcp",
		mcpNamespace:           system.DefaultNamespace,
		storageClient:          storageClient,
		mcpRuntimeBackend:      mcp.RuntimeBackendKubernetes,
		mcpSessionManager:      manager,
	}
	deployment := &appsv1.Deployment{
		Name:        server.Name,
		Annotations: map[string]string{"obot.ai/k8s-settings-hash": newHash},
		Labels:      map[string]string{"app": server.Name},
	}

	err := handler.UpdateMCPServerStatus(router.Request{
		Client: storageClient,
		Ctx:    t.Context(),
		Object: deployment,
	}, &router.ResponseWrapper{})
	require.NoError(t, err)

	var updated v1.MCPServer
	require.NoError(t, storageClient.Get(t.Context(), router.Key(server.Namespace, server.Name), &updated))
	require.Equal(t, newHash, updated.Status.K8sSettingsHash)
	require.False(t, updated.Status.NeedsK8sUpdate)
}

func TestUpdateMCPServerStatusTracksSystemDeployment(t *testing.T) {
	ctx := t.Context()
	server := &v1.SystemMCPServer{
		Name:      system.SystemMCPServerPrefix + system.MCPWebhookValidationPrefix + "-filter",
		Namespace: system.DefaultNamespace,
	}
	storageClient := fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithStatusSubresource(server).
		WithObjects(server).
		Build()
	handler := &Handler{
		mcpDeploymentNamespace: "obot-mcp",
		mcpNamespace:           system.DefaultNamespace,
		storageClient:          storageClient,
	}
	deployment := &appsv1.Deployment{
		Name:        server.Name,
		Namespace:   handler.mcpDeploymentNamespace,
		Labels:      map[string]string{"app": server.Name},
		Annotations: map[string]string{"obot.ai/k8s-settings-hash": "deployed-settings"},
		Spec:        appsv1.DeploymentSpec{Replicas: new(int32(1))},
		Status: appsv1.DeploymentStatus{
			AvailableReplicas: 1,
			ReadyReplicas:     1,
			Conditions: []appsv1.DeploymentCondition{{
				Type:   appsv1.DeploymentAvailable,
				Status: corev1.ConditionTrue,
				Reason: "MinimumReplicasAvailable",
			}},
		},
	}

	req := router.Request{Ctx: ctx, Object: deployment, Name: deployment.Name, Namespace: deployment.Namespace}
	require.NoError(t, handler.UpdateMCPServerStatus(req, nil))
	var updated v1.SystemMCPServer
	key := router.Key(server.Namespace, server.Name)
	require.NoError(t, storageClient.Get(ctx, key, &updated))
	require.Equal(t, v1.SystemMCPServerStatus{
		DeploymentStatus:            "Available",
		DeploymentAvailableReplicas: new(int32(1)),
		DeploymentReadyReplicas:     new(int32(1)),
		DeploymentReplicas:          new(int32(1)),
		DeploymentConditions: []v1.DeploymentCondition{{
			Type:   appsv1.DeploymentAvailable,
			Status: corev1.ConditionTrue,
			Reason: "MinimumReplicasAvailable",
		}},
		K8sSettingsHash: "deployed-settings",
	}, updated.Status)

	version := updated.ResourceVersion
	require.NoError(t, handler.UpdateMCPServerStatus(req, nil))
	require.NoError(t, storageClient.Get(ctx, key, &updated))
	require.Equal(t, version, updated.ResourceVersion)

	req.Object = nil
	require.NoError(t, handler.UpdateMCPServerStatus(req, nil))
	require.NoError(t, storageClient.Get(ctx, key, &updated))
	require.Equal(t, v1.SystemMCPServerStatus{DeploymentStatus: "Shutdown"}, updated.Status)
}
