package controller

import (
	"github.com/obot-platform/obot/pkg/controller/handlers/providersync"
	vmcphandler "github.com/obot-platform/obot/pkg/controller/handlers/vmcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
)

func (c *Controller) setupEveryReplicaRoutes() {
	if c.services.EveryReplicaRouter == nil {
		return
	}

	c.setupLLMGatewayConfigRoutes(c.services.BifrostEngine)

	providerSync := providersync.New(c.services.ProviderDispatcher, c.services.LicenseProvider)
	c.services.EveryReplicaRouter.Type(&v1.ProviderSync{}).
		Namespace(system.DefaultNamespace).
		Name(system.ProviderSyncName).
		HandlerFunc(providerSync.Reconcile)

	// Each vMCP connection's sessions live on one replica, so every replica notifies its own.
	c.services.EveryReplicaRouter.Type(&v1.VMCPUpdate{}).
		HandlerFunc(vmcphandler.NotifyToolsChanged(c.services.NotifyVMCPToolsChanged))
}
