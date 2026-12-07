package vmcp

import (
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/nah/pkg/untriggered"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/utils"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"k8s.io/apimachinery/pkg/fields"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// vmcpUpdateRetention is how long a VMCPUpdate is kept so that every replica can process it.
	vmcpUpdateRetention = 30 * time.Second
)

// RecordUpdate runs on the leader and records a VMCPUpdate whenever a vMCP's manifest changes, whoever
// changed it: the API, catalog sync, or a component upgrade. The first manifest it sees is recorded
// without an update, so existing vMCPs do not notify on rollout and new ones have no connections yet.
func RecordUpdate(req router.Request, _ router.Response) error {
	vmcp := req.Object.(*v1.VMCP)
	hash := utils.Digest(vmcp.Spec.Manifest)
	if hash == vmcp.Status.ToolsNotifiedHash {
		return nil
	}
	if vmcp.Status.ToolsNotifiedHash != "" {
		// If the status update below fails, the retry records a second, harmless update.
		if err := req.Client.Create(req.Ctx, &v1.VMCPUpdate{
			GenerateName: system.VMCPUpdatePrefix,
			Namespace:    vmcp.Namespace,
			Spec:         v1.VMCPUpdateSpec{VMCPID: vmcp.Name},
		}); err != nil {
			return err
		}
	}
	vmcp.Status.ToolsNotifiedHash = hash
	return req.Client.Status().Update(req.Ctx, vmcp)
}

// NotifyToolsChanged runs on every replica. It tells the open sessions of every connection to an
// updated vMCP that their tool list changed, so MCP clients list tools again. A connection's
// sessions live on one replica, and the others have none to notify. CleanupUpdate deletes the
// VMCPUpdate once every replica has had time to process it.
func NotifyToolsChanged(notify func(connectionID, userID string)) router.HandlerFunc {
	return func(req router.Request, _ router.Response) error {
		if notify == nil {
			return nil
		}

		update := req.Object.(*v1.VMCPUpdate)
		// Read from storage without triggering on instances, so replicas do not watch or cache them.
		var instances v1.VMCPInstanceList
		if err := req.List(untriggered.UncachedList(&instances), &kclient.ListOptions{
			Namespace:     update.Namespace,
			FieldSelector: fields.OneTermEqualSelector("spec.manifest.vmcpID", update.Spec.VMCPID),
		}); err != nil {
			return err
		}
		agentInstances := make(map[string]string, len(instances.Items))
		for _, instance := range instances.Items {
			notify(instance.Name, instance.Spec.UserID)
			agentInstances[instance.Spec.UserID] = instance.Name
		}
		// An agent acting on behalf of a user connects through the agent's own instance, with sessions of their pair,
		// which owns the pair's instance (vmcpconfig.PairInstanceName). Those sessions are notified through the agent's
		// instance.
		for _, instance := range instances.Items {
			if owner, ok := vmcpconfig.PairOwner(instance); ok {
				if name, ok := agentInstances[principal.Agent(owner.AgentID).String()]; ok {
					notify(name, instance.Spec.UserID)
				}
			}
		}
		return nil
	}
}

// CleanupUpdate runs on the leader and deletes a VMCPUpdate once every replica has had time to process it.
func CleanupUpdate(req router.Request, resp router.Response) error {
	update := req.Object.(*v1.VMCPUpdate)
	if wait := vmcpUpdateRetention - time.Since(update.CreationTimestamp.Time); wait > 0 {
		resp.RetryAfter(wait)
		return nil
	}
	return kclient.IgnoreNotFound(req.Delete(update))
}
