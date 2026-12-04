package deployment

import (
	"fmt"
	"slices"
	"strings"

	"github.com/obot-platform/nah/pkg/apply"
	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

type sessionManager interface {
	MCPRuntimeBackend() string
}

type Handler struct {
	mcpDeploymentNamespace string
	mcpNamespace           string
	storageClient          kclient.Client
	mcpRuntimeBackend      string
	mcpSessionManager      sessionManager
	mcpImagePullSecrets    []string
}

func New(
	mcpNamespace string,
	storageClient kclient.Client,
	mcpSessionManager *mcp.SessionManager,
	mcpImagePullSecrets []string,
) *Handler {
	return &Handler{
		mcpDeploymentNamespace: mcpNamespace,
		mcpNamespace:           system.DefaultNamespace,
		storageClient:          storageClient,
		mcpRuntimeBackend:      mcpSessionManager.MCPRuntimeBackend(),
		mcpSessionManager:      mcpSessionManager,
		mcpImagePullSecrets:    mcpImagePullSecrets,
	}
}

// UpdateMCPServerStatus copies Deployment status to the server identified by the "app" label.
func (h *Handler) UpdateMCPServerStatus(req router.Request, _ router.Response) error {
	mcpServerName, namespace := req.Name, req.Namespace
	var deployment *appsv1.Deployment
	if req.Object != nil {
		var exists bool
		deployment = req.Object.(*appsv1.Deployment)
		mcpServerName, exists = deployment.Labels["app"]
		if !exists {
			return nil
		}
		namespace = deployment.Namespace
	}
	if system.IsSystemMCPServerID(mcpServerName) {
		if namespace != h.mcpDeploymentNamespace {
			return nil
		}
		return h.updateSystemMCPServerStatus(req, mcpServerName, deployment)
	}

	if deployment == nil {
		// The deployment has been deleted, reset the status of the corresponding MCPServer
		var mcpServer v1.MCPServer
		if err := h.storageClient.Get(req.Ctx, kclient.ObjectKey{
			Name:      req.Name,
			Namespace: h.mcpNamespace,
		}, &mcpServer); apierrors.IsNotFound(err) {
			return nil
		} else if err != nil {
			return fmt.Errorf("failed to get MCPServer %s: %w", req.Name, err)
		}

		// Reset deployment-related status fields
		mcpServer.Status.DeploymentStatus = "Shutdown"
		mcpServer.Status.DeploymentAvailableReplicas = nil
		mcpServer.Status.DeploymentReadyReplicas = nil
		mcpServer.Status.DeploymentReplicas = nil
		mcpServer.Status.DeploymentConditions = nil
		mcpServer.Status.K8sSettingsHash = ""
		mcpServer.Status.NeedsK8sUpdate = false

		return h.storageClient.Status().Update(req.Ctx, &mcpServer)
	}

	// Find the corresponding MCPServer object by name using the storage client
	var mcpServer v1.MCPServer
	if err := h.storageClient.Get(req.Ctx, kclient.ObjectKey{
		Name:      mcpServerName,
		Namespace: h.mcpNamespace,
	}, &mcpServer); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("failed to get MCPServer %s: %w", mcpServerName, err)
	}

	var needsUpdate bool

	if deploymentK8sSettingsHash := deployment.Annotations["obot.ai/k8s-settings-hash"]; deploymentK8sSettingsHash != "" && mcpServer.Status.K8sSettingsHash != deploymentK8sSettingsHash {
		mcpServer.Status.K8sSettingsHash = deploymentK8sSettingsHash
		needsUpdate = true
	}

	// Extract deployment status information
	deploymentStatus := getDeploymentStatus(deployment)
	availableReplicas := deployment.Status.AvailableReplicas
	readyReplicas := deployment.Status.ReadyReplicas
	replicas := deployment.Spec.Replicas
	conditions := getDeploymentConditions(deployment)

	if mcpServer.Status.DeploymentStatus != deploymentStatus {
		mcpServer.Status.DeploymentStatus = deploymentStatus
		needsUpdate = true
	}
	if !int32PtrEqual(mcpServer.Status.DeploymentAvailableReplicas, &availableReplicas) {
		mcpServer.Status.DeploymentAvailableReplicas = &availableReplicas
		needsUpdate = true
	}
	if !int32PtrEqual(mcpServer.Status.DeploymentReadyReplicas, &readyReplicas) {
		mcpServer.Status.DeploymentReadyReplicas = &readyReplicas
		needsUpdate = true
	}
	if !int32PtrEqual(mcpServer.Status.DeploymentReplicas, replicas) {
		mcpServer.Status.DeploymentReplicas = replicas
		needsUpdate = true
	}
	if !slices.Equal(mcpServer.Status.DeploymentConditions, conditions) {
		mcpServer.Status.DeploymentConditions = conditions
		needsUpdate = true
	}

	// Get current K8s settings to compare
	var k8sSettings v1.K8sSettings
	if err := h.storageClient.Get(req.Ctx, kclient.ObjectKey{
		Namespace: h.mcpNamespace,
		Name:      system.K8sSettingsName,
	}, &k8sSettings); err == nil {
		imagePullSecretNames, err := mcp.CurrentImagePullSecretNames(req.Ctx, h.storageClient, h.mcpRuntimeBackend, h.mcpImagePullSecrets)
		if err != nil {
			return err
		}

		resources, err := mcp.CoreResourceRequirements(mcpServer.Spec.Manifest.Resources)
		if err != nil {
			return fmt.Errorf("failed to compute core resource requirements: %w", err)
		}

		currentHash := mcp.ComputeK8sSettingsHash(
			k8sSettings.Spec,
			resources,
			mcpServer.Spec.Manifest.Runtime,
			imagePullSecretNames,
		)

		if k8sUpdateNeeded := mcpServer.Status.K8sSettingsHash != currentHash; k8sUpdateNeeded != mcpServer.Status.NeedsK8sUpdate {
			mcpServer.Status.NeedsK8sUpdate = k8sUpdateNeeded
			needsUpdate = true
		}
	}

	if needsUpdate {
		return h.storageClient.Status().Update(req.Ctx, &mcpServer)
	}

	return nil
}

func (h *Handler) updateSystemMCPServerStatus(req router.Request, name string, deployment *appsv1.Deployment) error {
	var server v1.SystemMCPServer
	if err := h.storageClient.Get(req.Ctx, kclient.ObjectKey{
		Name:      name,
		Namespace: h.mcpNamespace,
	}, &server); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("failed to get SystemMCPServer %s: %w", name, err)
	}

	status := v1.SystemMCPServerStatus{DeploymentStatus: "Shutdown"}
	if deployment != nil {
		status = v1.SystemMCPServerStatus{
			DeploymentStatus:            getDeploymentStatus(deployment),
			DeploymentAvailableReplicas: &deployment.Status.AvailableReplicas,
			DeploymentReadyReplicas:     &deployment.Status.ReadyReplicas,
			DeploymentReplicas:          deployment.Spec.Replicas,
			DeploymentConditions:        getDeploymentConditions(deployment),
			K8sSettingsHash:             deployment.Annotations["obot.ai/k8s-settings-hash"],
		}
	}
	if equality.Semantic.DeepEqual(server.Status, status) {
		return nil
	}

	server.Status = status
	return h.storageClient.Status().Update(req.Ctx, &server)
}

// CleanupOldIDs will remove deployments with the old ID
func (h *Handler) CleanupOldIDs(req router.Request, _ router.Response) error {
	name := req.Object.GetName()
	if !strings.HasPrefix(name, "mcp") || len(name) < 16 {
		return nil
	}

	return apply.New(req.Client).WithNamespace(h.mcpDeploymentNamespace).WithOwnerSubContext(name).WithPruneTypes(
		new(appsv1.Deployment), new(corev1.Secret), new(corev1.Service),
	).Apply(req.Ctx, nil)
}

// getDeploymentStatus determines the overall deployment status based on conditions
func getDeploymentStatus(deployment *appsv1.Deployment) string {
	var availableCondition, progressingCondition *appsv1.DeploymentCondition

	// Collect both conditions
	for i := range deployment.Status.Conditions {
		condition := &deployment.Status.Conditions[i]
		switch condition.Type {
		case appsv1.DeploymentAvailable:
			availableCondition = condition
		case appsv1.DeploymentProgressing:
			progressingCondition = condition
		}
	}

	if progressingCondition != nil && progressingCondition.Status == corev1.ConditionFalse {
		if progressingCondition.Reason == "ProgressDeadlineExceeded" {
			// Rollout is stuck (after deadline)
			return "Needs Attention"
		}
		// Other failures (FailedCreate, FailedPlacement, etc.)
		return "Progressing"
	}

	if deployment.Status.UnavailableReplicas > 0 &&
		deployment.Status.UpdatedReplicas > 0 &&
		deployment.Generation == deployment.Status.ObservedGeneration {
		return "Progressing"
	}

	if availableCondition != nil {
		switch availableCondition.Status {
		case corev1.ConditionTrue:
			return "Available"
		case corev1.ConditionFalse:
			return "Unavailable"
		}
	}

	if deployment.Status.ReadyReplicas > 0 {
		return "Progressing"
	}

	return "Unknown"
}

// getDeploymentConditions extracts key deployment conditions
func getDeploymentConditions(deployment *appsv1.Deployment) []v1.DeploymentCondition {
	conditions := make([]v1.DeploymentCondition, 0, len(deployment.Status.Conditions))
	for _, condition := range deployment.Status.Conditions {
		conditions = append(conditions, v1.DeploymentCondition{
			Type:               condition.Type,
			Status:             condition.Status,
			Reason:             condition.Reason,
			Message:            condition.Message,
			LastTransitionTime: condition.LastTransitionTime,
			LastUpdateTime:     condition.LastUpdateTime,
		})
	}
	return conditions
}

// Helper functions for comparing values
func int32PtrEqual(a, b *int32) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	return a == nil || *a == *b
}
