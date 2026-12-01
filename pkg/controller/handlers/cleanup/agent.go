package cleanup

import (
	"log/slog"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"k8s.io/apimachinery/pkg/fields"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// DeletedAgent handles an AgentIdentityDelete: it removes what a deleted agent owns, as UserCleanup does for a user,
// wherever a step has an agent equivalent. An agent's API keys are revoked by DeleteAgent itself, and an agent cannot
// create the personal resources a user can, nor be named by an AccessControlRule; so its vMCP instances are all that
// is left. As for a deleted user, its subjects stay in profiles, policies, rules and filters, where they match nobody
// because agent IDs are never reused; the vMCPs' preconfigured OAuth grants it used, and audit and usage rows, are
// kept.
//
// Every step is idempotent, and the event object is deleted only after every step succeeded, so a retry finishes
// what an earlier attempt left.
func DeletedAgent(req router.Request, _ router.Response) error {
	agentDelete := req.Object.(*v1.AgentIdentityDelete)
	agentID := agentDelete.Spec.AgentID
	// Owned resources record their owner as the encoded principal, so this never selects those of the user with the
	// agent's numeric ID.
	byOwner := &kclient.ListOptions{
		Namespace:     req.Namespace,
		FieldSelector: fields.OneTermEqualSelector("spec.userID", principal.Agent(agentID).String()),
	}
	slog.Info("Starting agent cleanup", "agentID", agentID)

	// Delete vMCPInstances. vmcpinstance.DeleteUnauthorized also deletes a deleted agent's instances; deleting them
	// here as well means the cleanup is complete when this object is deleted. Deleting an instance cascades through
	// DeleteRefs to its dedicated MCPServers and its MCPServerInstances, whose finalizers delete their credentials and
	// MCP OAuth tokens. Those are all the servers and connections an agent can own.
	var vmcpInstances v1.VMCPInstanceList
	if err := req.List(&vmcpInstances, byOwner); err != nil {
		return err
	}
	for _, instance := range vmcpInstances.Items {
		if err := kclient.IgnoreNotFound(req.Delete(&instance)); err != nil {
			return err
		}
	}
	slog.Info("Deleted vMCP instances during agent cleanup", "agentID", agentID, "vMCPInstances", len(vmcpInstances.Items))

	// If everything is cleaned up successfully, then delete this object because we don't need it.
	slog.Info("Completed agent cleanup", "agentID", agentID)
	return req.Delete(agentDelete)
}

// DeleteAgentIdentityEvent deletes a delivered AgentIdentityChange without acting on it, so that changes do not pile
// up. A disabled agent holds no tokens or sessions to remove: authentication refuses it on its next request.
// Controllers that depend on an agent's lifecycle, such as vmcpinstance.DeleteUnauthorized, watch these objects.
func DeleteAgentIdentityEvent(req router.Request, _ router.Response) error {
	return req.Delete(req.Object)
}
