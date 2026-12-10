package controller

import (
	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/pkg/controller/generationed"
	"github.com/obot-platform/obot/pkg/controller/handlers/accesscontrolrule"
	"github.com/obot-platform/obot/pkg/controller/handlers/adminworkspace"
	"github.com/obot-platform/obot/pkg/controller/handlers/agentinstance"
	"github.com/obot-platform/obot/pkg/controller/handlers/alias"
	"github.com/obot-platform/obot/pkg/controller/handlers/auditlogexport"
	"github.com/obot-platform/obot/pkg/controller/handlers/cleanup"
	gitcredentialhandler "github.com/obot-platform/obot/pkg/controller/handlers/gitcredential"
	"github.com/obot-platform/obot/pkg/controller/handlers/imagepullsecret"
	"github.com/obot-platform/obot/pkg/controller/handlers/mcpcatalog"
	"github.com/obot-platform/obot/pkg/controller/handlers/mcpclientsession"
	"github.com/obot-platform/obot/pkg/controller/handlers/mcphookcorrelation"
	"github.com/obot-platform/obot/pkg/controller/handlers/mcpserver"
	"github.com/obot-platform/obot/pkg/controller/handlers/mcpservercatalogentry"
	"github.com/obot-platform/obot/pkg/controller/handlers/mcpserverinstance"
	"github.com/obot-platform/obot/pkg/controller/handlers/mcpwebhookvalidation"
	"github.com/obot-platform/obot/pkg/controller/handlers/mdmassetsource"
	"github.com/obot-platform/obot/pkg/controller/handlers/model"
	"github.com/obot-platform/obot/pkg/controller/handlers/modelaccesspolicy"
	"github.com/obot-platform/obot/pkg/controller/handlers/poweruserworkspace"
	"github.com/obot-platform/obot/pkg/controller/handlers/provider"
	"github.com/obot-platform/obot/pkg/controller/handlers/providerconfigurationchange"
	"github.com/obot-platform/obot/pkg/controller/handlers/scheduledauditlogexport"
	"github.com/obot-platform/obot/pkg/controller/handlers/skillrepository"
	"github.com/obot-platform/obot/pkg/controller/handlers/subscription"
	"github.com/obot-platform/obot/pkg/controller/handlers/systemmcpserver"
	vmcphandler "github.com/obot-platform/obot/pkg/controller/handlers/vmcp"
	"github.com/obot-platform/obot/pkg/controller/handlers/vmcpdrift"
	"github.com/obot-platform/obot/pkg/controller/handlers/vmcpinstance"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/substrate"
	"github.com/obot-platform/obot/pkg/system"
)

func (c *Controller) setupRoutes() {
	root := c.services.Router
	agents := &agentinstance.Handler{Substrate: c.services.Substrate, Gateway: c.services.GatewayClient}
	root.Type(&v1.AgentInstance{}).FinalizeFunc(substrate.Finalizer, agents.Cleanup)
	if c.services.Substrate != nil {
		root.Type(&v1.AgentInstance{}).HandlerFunc(agents.Reconcile)
	}

	providers := provider.New(c.services.GatewayClient, c.services.ProviderDispatcher, c.services.EntitlementProvider, c.services.ProviderRegistryPaths)
	providerConfigurationChanges := providerconfigurationchange.New(c.services.GatewayClient, c.services.ProviderDispatcher, c.services.EntitlementProvider, c.services.PostgresDSN, c.services.StorageClient)
	credentialCleanup := cleanup.NewCredentials(c.services.MCPSessionManager, c.services.GatewayClient, c.services.ServerURL)
	userCleanup := cleanup.NewUserCleanup(c.services.GatewayClient, c.services.AccessControlRuleHelper, c.services.AgentDelegationCleanup)
	agentCleanup := cleanup.NewAgentCleanup(c.services.GatewayClient, c.services.AgentDelegationCleanup)
	authProviderCleanup := cleanup.NewAuthProviderCleanup(c.services.GatewayClient)
	mcpCatalog := mcpcatalog.New(c.services.DefaultMCPCatalogPath, c.services.DefaultSystemMCPCatalogPath, c.services.ImageRegistry, c.services.GatewayClient, c.services.AccessControlRuleHelper, c.services.MCPSessionManager, c.services.GitMaxRepoSizeMB)
	mdmAssetSource := mdmassetsource.New(c.services.MDMAssetSource, c.services.ServerURL, c.services.GatewayClient)
	skillRepository := skillrepository.New(c.services.GatewayClient, c.services.GitMaxRepoSizeMB)
	mcpserver := mcpserver.New(c.services.GatewayClient, c.services.MCPSessionManager, c.services.MCPOAuthTokenStorage, c.services.MCPNetworkPolicyEnabled, c.services.MCPDefaultDenyAllEgress, c.services.SingleUserIdleServerShutdownInterval, c.services.MultiUserIdleServerShutdownInterval, c.services.ServerURL, c.services.MCPRuntimeBackend, c.services.MCPImagePullSecrets)
	mcpserverinstance := mcpserverinstance.New(c.services.GatewayClient)
	vmcpinstance := vmcpinstance.New(c.services.GatewayClient)
	vmcpHandler := vmcphandler.New(c.services.GatewayClient, c.services.AccessControlRuleHelper, c.services.VMCPPreconfiguredOAuth, c.services.MCPSessionManager)
	accesscontrolrule := accesscontrolrule.New(c.services.AccessControlRuleHelper)
	mcpWebhookValidations := mcpwebhookvalidation.New(c.services.GatewayClient, c.services.MCPHTTPWebhookBaseImage)
	powerUserWorkspaceHandler := poweruserworkspace.NewHandler(c.services.GatewayClient)
	adminWorkspaceHandler := adminworkspace.New(c.services.GatewayClient)
	mcpServerCatalogEntryHandler := mcpservercatalogentry.NewHandler(c.services.GatewayClient)
	auditLogExportHandler := auditlogexport.NewHandler(c.services.GatewayClient)
	scheduledAuditLogExportHandler := scheduledauditlogexport.NewHandler()
	systemMCPServerHandler := systemmcpserver.New(c.services.GatewayClient, c.services.MCPSessionManager, c.services.ServerURL)
	imagePullSecretHandler := imagepullsecret.New(c.services.GatewayClient, c.services.LocalK8sClient, c.services.MCPRuntimeBackend, c.services.MCPServerNamespace, c.services.ServiceNamespace, c.services.ServiceAccountName, c.services.MCPImagePullSecrets, c.services.ServiceAccountIssuerURL)
	gitCredentialHandler := gitcredentialhandler.New(c.services.GatewayClient)
	modelHandler := model.NewHandler(c.services.GatewayClient)
	mcpClientSessionHandler := mcpclientsession.New()
	mcpHookCorrelationHandler := mcphookcorrelation.New()

	// AuthProviders
	root.Type(&v1.AuthProvider{}).HandlerFunc(providers.SetAuthProviderConfiguredStatus)

	// ModelProviders
	root.Type(&v1.ModelProvider{}).HandlerFunc(providers.SetModelProviderConfiguredStatus)
	root.Type(&v1.ModelProvider{}).HandlerFunc(providers.RefreshAzureDeployments)
	root.Type(&v1.ModelProvider{}).HandlerFunc(providers.BackPopulateModels)
	root.Type(&v1.ModelProvider{}).FinalizeFunc(v1.ModelProviderFinalizer, providers.CleanupModelProvider)

	// Models
	root.Type(&v1.Model{}).HandlerFunc(modelHandler.RemoveApplyUpdateAnnotation)
	root.Type(&v1.Model{}).HandlerFunc(modelHandler.Cleanup)
	root.Type(&v1.Model{}).HandlerFunc(modelHandler.EnsureModelInfo)
	root.Type(&v1.Model{}).HandlerFunc(alias.AssignAlias)
	root.Type(&v1.Model{}).HandlerFunc(generationed.UpdateObservedGeneration)

	// DefaultModelAliases
	root.Type(&v1.DefaultModelAlias{}).HandlerFunc(alias.AssignAlias)
	root.Type(&v1.DefaultModelAlias{}).HandlerFunc(generationed.UpdateObservedGeneration)

	// Alias
	root.Type(&v1.Alias{}).HandlerFunc(alias.UnassignAlias)

	// User Cleanup
	root.Type(&v1.UserDelete{}).HandlerFunc(userCleanup.Cleanup)

	// Agent identity lifecycle: a change needs nothing beyond authentication, and a delete removes what the agent owns
	root.Type(&v1.AgentIdentityChange{}).HandlerFunc(cleanup.DeleteAgentIdentityEvent)
	root.Type(&v1.AgentIdentityDelete{}).HandlerFunc(agentCleanup.DeletedAgent)

	// Auth Provider Cleanup
	root.Type(&v1.AuthProviderCleanup{}).HandlerFunc(authProviderCleanup.Cleanup)

	// Provider Configuration Changes
	root.Type(&v1.ProviderConfigurationChange{}).HandlerFunc(providerConfigurationChanges.Reconcile)

	// Subscription and EntitlementUsage, when the environment is billed
	if c.services.BillingProvider != nil {
		subscriptions := subscription.New(c.services.BillingProvider.Client, c.services.GatewayClient)
		subscriptionRoute := root.Type(&v1.Subscription{}).Namespace(system.DefaultNamespace).Name(system.SubscriptionName)
		subscriptionRoute.HandlerFunc(subscriptions.Sync)
		subscriptionRoute.HandlerFunc(subscriptions.EnsureOverLimitSince)
		root.Type(&v1.EntitlementUsage{}).Namespace(system.DefaultNamespace).Name(system.EntitlementUsageName).HandlerFunc(subscriptions.CountUsage)
	}
	root.Type(&v1.ModelInfo{}).HandlerFunc(cleanup.Cleanup)

	// MDMAssetSource
	root.Type(&v1.MDMAssetSource{}).Namespace(system.DefaultNamespace).Name(system.DefaultMDMAssetSource).HandlerFunc(mdmAssetSource.Sync)

	// MCPCatalog
	root.Type(&v1.MCPCatalog{}).HandlerFunc(mcpCatalog.Sync)
	root.Type(&v1.MCPCatalog{}).HandlerFunc(mcpCatalog.DeleteUnauthorizedMCPServersForCatalog)
	root.Type(&v1.MCPCatalog{}).HandlerFunc(mcpCatalog.DeleteUnauthorizedMCPServerInstancesForCatalog)

	// SystemMCPCatalog
	root.Type(&v1.SystemMCPCatalog{}).HandlerFunc(mcpCatalog.SyncSystem)

	// SkillRepository
	root.Type(&v1.SkillRepository{}).HandlerFunc(skillRepository.Sync)

	// Skill
	root.Type(&v1.Skill{}).HandlerFunc(cleanup.Cleanup)

	// ImagePullSecret
	root.Type(&v1.ImagePullSecret{}).FinalizeFunc(v1.ImagePullSecretFinalizer, imagePullSecretHandler.Cleanup)
	root.Type(&v1.ImagePullSecret{}).HandlerFunc(imagePullSecretHandler.Reconcile)

	// GitCredential
	root.Type(&v1.GitCredential{}).HandlerFunc(gitCredentialHandler.SyncReferences)
	root.Type(&v1.GitCredential{}).FinalizeFunc(v1.GitCredentialFinalizer, gitCredentialHandler.Cleanup)

	// MCPServerCatalogEntry
	root.Type(&v1.MCPServerCatalogEntry{}).HandlerFunc(cleanup.Cleanup)
	root.Type(&v1.MCPServerCatalogEntry{}).FinalizeFunc(v1.MCPServerCatalogEntryFinalizer, mcpServerCatalogEntryHandler.RemoveCredentials)
	root.Type(&v1.MCPServerCatalogEntry{}).HandlerFunc(mcpServerCatalogEntryHandler.DeleteEntriesWithoutRuntime)
	root.Type(&v1.MCPServerCatalogEntry{}).HandlerFunc(mcpServerCatalogEntryHandler.UpdateManifestHashAndLastUpdated)
	root.Type(&v1.MCPServerCatalogEntry{}).HandlerFunc(mcpServerCatalogEntryHandler.EnsureUserCount)
	root.Type(&v1.MCPServerCatalogEntry{}).HandlerFunc(mcpServerCatalogEntryHandler.ReconcileOAuthCredential)
	root.Type(&v1.MCPServerCatalogEntry{}).HandlerFunc(mcpServerCatalogEntryHandler.CleanupStaticConfiguration)

	// SystemMCPServerCatalogEntry
	root.Type(&v1.SystemMCPServerCatalogEntry{}).HandlerFunc(cleanup.Cleanup)
	root.Type(&v1.SystemMCPServerCatalogEntry{}).HandlerFunc(mcpServerCatalogEntryHandler.UpdateSystemManifestHashAndLastUpdated)

	// MCPServer
	root.Type(&v1.MCPServer{}).HandlerFunc(cleanup.UnassociatedMCPResources)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.EnsureMCPCatalogID)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.MigrateSharedWithinMCPCatalogName)
	root.Type(&v1.MCPServer{}).HandlerFunc(credentialCleanup.RemoveAuditLogCred)
	root.Type(&v1.MCPServer{}).HandlerFunc(cleanup.Cleanup)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.SyncVMCPConfiguration)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.ClearOAuthGrantsOnRouteChange)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.DeleteServersWithoutRuntime)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.DeleteServersForAnonymousUser)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.DetectK8sSettingsDrift)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.EnsureMCPNetworkPolicy)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.EnsureMCPServerInstanceUserCount)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.SyncOAuthCredentialStatus)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.SyncOAuthMetadata)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.SyncThirdPartyAuthStatus)
	root.Type(&v1.MCPServer{}).HandlerFunc(c.secretBindingHandler().SyncMCPServerStatus)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.ShutdownIdleServers)
	root.Type(&v1.MCPServer{}).HandlerFunc(mcpserver.SetNonDeployServerStatus)
	root.Type(&v1.MCPServer{}).FinalizeFunc(v1.MCPServerFinalizer, credentialCleanup.RemoveMCPCredentials)

	// MCPNetworkPolicy
	root.Type(&v1.MCPNetworkPolicy{}).HandlerFunc(cleanup.Cleanup)

	// MCPServerInstance
	root.Type(&v1.MCPServerInstance{}).HandlerFunc(cleanup.UnassociatedMCPResources)
	root.Type(&v1.MCPServerInstance{}).HandlerFunc(cleanup.Cleanup)
	root.Type(&v1.MCPServerInstance{}).HandlerFunc(mcpserverinstance.MigrationDeleteSingleUserInstances)
	root.Type(&v1.MCPServerInstance{}).HandlerFunc(mcpserverinstance.UpdateMultiUserConfig)
	root.Type(&v1.MCPServerInstance{}).HandlerFunc(mcpserverinstance.SyncVMCPConfiguration)
	root.Type(&v1.MCPServerInstance{}).FinalizeFunc(v1.MCPServerInstanceFinalizer, credentialCleanup.RemoveMCPInstanceCredentials)

	// VMCP
	root.Type(&v1.VMCP{}).HandlerFunc(vmcpHandler.PruneUnauthorizedComponents)
	root.Type(&v1.VMCP{}).HandlerFunc(vmcpHandler.ReconcileProfiles)
	root.Type(&v1.VMCP{}).HandlerFunc(vmcpHandler.CollectPreconfiguredOAuth)
	root.Type(&v1.VMCP{}).HandlerFunc(vmcpHandler.ClearPreconfiguredOAuthOnRouteChange)
	root.Type(&v1.VMCP{}).HandlerFunc(vmcpHandler.SyncStatus)
	root.Type(&v1.VMCP{}).HandlerFunc(vmcphandler.EnsureMCPServers)
	root.Type(&v1.VMCP{}).HandlerFunc(vmcpdrift.DetectDrift)
	root.Type(&v1.VMCP{}).HandlerFunc(vmcphandler.RecordUpdate)
	root.Type(&v1.VMCPUpdate{}).HandlerFunc(vmcphandler.CleanupUpdate)
	// Last, so the probes, which reach remote servers, delay none of the vMCP's other handlers.
	root.Type(&v1.VMCP{}).HandlerFunc(vmcpHandler.ProbeComponentOAuth)
	// The vMCP's one finalizer deletes its preconfigured OAuth grants, then its static configuration. Its instances,
	// users' own and what users set up through agents alike, are deleted once it is gone (cleanup.Cleanup).
	root.Type(&v1.VMCP{}).FinalizeFunc(v1.VMCPFinalizer, func(req router.Request, resp router.Response) error {
		if err := vmcpHandler.RemovePreconfiguredOAuth(req, resp); err != nil {
			return err
		}
		return credentialCleanup.RemoveVMCPStaticConfigurationCredentials(req, resp)
	})

	// VMCPInstance
	root.Type(&v1.VMCPInstance{}).HandlerFunc(cleanup.Cleanup)
	root.Type(&v1.VMCPInstance{}).HandlerFunc(vmcpinstance.DeleteUnauthorized)
	root.Type(&v1.VMCPInstance{}).HandlerFunc(vmcpinstance.ReconcileToolSelection)
	root.Type(&v1.VMCPInstance{}).HandlerFunc(vmcpinstance.EnsureMCPServers)
	root.Type(&v1.VMCPInstance{}).HandlerFunc(vmcpinstance.EnsureMCPServerInstances)
	root.Type(&v1.VMCPInstance{}).HandlerFunc(vmcpinstance.SyncUserConfigurationHash)
	root.Type(&v1.VMCPInstance{}).FinalizeFunc(v1.VMCPInstanceFinalizer, credentialCleanup.RemoveVMCPInstanceConfigurationCredentials)

	// MCPClientSession
	root.Type(&v1.MCPClientSession{}).HandlerFunc(mcpClientSessionHandler.Cleanup)

	// MCPHookCorrelation
	root.Type(&v1.MCPHookCorrelation{}).HandlerFunc(mcpHookCorrelationHandler.Cleanup)

	// AccessControlRule
	root.Type(&v1.AccessControlRule{}).HandlerFunc(cleanup.Cleanup)
	root.Type(&v1.AccessControlRule{}).HandlerFunc(accesscontrolrule.PruneDeletedResources)
	// This is a hack. We use field selectors to trigger other resources. However, when an access control rule is deleted,
	// we don't trigger because we don't have the object to match the field selectors against.
	// Having a finalizer that does nothing will ensure that the other resources are triggered.
	root.Type(&v1.AccessControlRule{}).FinalizeFunc(v1.AccessControlRuleFinalizer, func(router.Request, router.Response) error {
		return nil
	})

	// ModelAccessPolicys
	root.Type(&v1.ModelAccessPolicy{}).HandlerFunc(modelaccesspolicy.PruneDefaultPolicy)
	root.Type(&v1.ModelAccessPolicy{}).FinalizeFunc(v1.ModelAccessPolicyFinalizer, modelaccesspolicy.DeleteProfileBudgetsAndGuardrailPolicies(c.services.GatewayClient))

	// OAuthClients
	root.Type(&v1.OAuthClient{}).IncludeFinalizing().HandlerFunc(cleanup.OAuthClients)

	// OAuthAuthRequests
	root.Type(&v1.OAuthAuthRequest{}).HandlerFunc(cleanup.OAuthAuth)
	root.Type(&v1.OAuthAuthRequest{}).HandlerFunc(cleanup.Cleanup)

	// OAuthTokens
	root.Type(&v1.OAuthToken{}).HandlerFunc(cleanup.Cleanup)

	// MCP Webhook Validations
	root.Type(&v1.MCPWebhookValidation{}).HandlerFunc(mcpWebhookValidations.CleanupResources)
	root.Type(&v1.MCPWebhookValidation{}).HandlerFunc(mcpWebhookValidations.EnsureSystemServer)

	// UserRoleChange
	root.Type(&v1.UserRoleChange{}).HandlerFunc(powerUserWorkspaceHandler.HandleRoleChange)

	// UserGroupChange
	root.Type(&v1.UserGroupChange{}).HandlerFunc(mcpCatalog.HandleUserGroupChange)

	// GroupRoleChange
	root.Type(&v1.GroupRoleChange{}).HandlerFunc(powerUserWorkspaceHandler.HandleGroupRoleChange)

	// PowerUserWorkspace
	root.Type(&v1.PowerUserWorkspace{}).HandlerFunc(powerUserWorkspaceHandler.CreateACR)
	root.Type(&v1.PowerUserWorkspace{}).HandlerFunc(mcpCatalog.DeleteUnauthorizedMCPServersForWorkspace)
	root.Type(&v1.PowerUserWorkspace{}).HandlerFunc(mcpCatalog.DeleteUnauthorizedMCPServerInstancesForWorkspace)

	// System MCP Servers
	root.Type(&v1.SystemMCPServer{}).HandlerFunc(credentialCleanup.RemoveAuditLogCred)
	root.Type(&v1.SystemMCPServer{}).HandlerFunc(systemMCPServerHandler.EnsureDeployment)
	root.Type(&v1.SystemMCPServer{}).HandlerFunc(cleanup.Cleanup)
	root.Type(&v1.SystemMCPServer{}).FinalizeFunc(v1.SystemMCPServerFinalizer, systemMCPServerHandler.CleanupDeployment)

	// AuditLogExport
	root.Type(&v1.AuditLogExport{}).HandlerFunc(auditLogExportHandler.ExportAuditLogs)

	// ScheduledAuditLogExport
	root.Type(&v1.ScheduledAuditLogExport{}).HandlerFunc(scheduledAuditLogExportHandler.ScheduleExports)

	c.providerHandler = providers
	c.mcpCatalogHandler = mcpCatalog
	c.mdmAssetSourceHandler = mdmAssetSource
	c.adminWorkspaceHandler = adminWorkspaceHandler
}
