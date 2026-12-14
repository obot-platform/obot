package controller

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/adminmcp"
	"github.com/obot-platform/obot/pkg/controller/data"
	"github.com/obot-platform/obot/pkg/controller/handlers/adminworkspace"
	"github.com/obot-platform/obot/pkg/controller/handlers/agentinstance"
	"github.com/obot-platform/obot/pkg/controller/handlers/catalogmigration"
	"github.com/obot-platform/obot/pkg/controller/handlers/compositemigration"
	"github.com/obot-platform/obot/pkg/controller/handlers/deployment"
	"github.com/obot-platform/obot/pkg/controller/handlers/mcpcatalog"
	"github.com/obot-platform/obot/pkg/controller/handlers/mdmassetsource"
	"github.com/obot-platform/obot/pkg/controller/handlers/modelinfosource"
	"github.com/obot-platform/obot/pkg/controller/handlers/provider"
	"github.com/obot-platform/obot/pkg/controller/handlers/providerconfigurationchange"
	"github.com/obot-platform/obot/pkg/controller/handlers/secretbinding"
	"github.com/obot-platform/obot/pkg/controller/handlers/subscription"
	"github.com/obot-platform/obot/pkg/controller/handlers/tunnelpeer"
	"github.com/obot-platform/obot/pkg/llmengine"
	"github.com/obot-platform/obot/pkg/localauth"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/serviceaccounts"
	"github.com/obot-platform/obot/pkg/services"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/util/retry"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

type Controller struct {
	services              *services.Services
	providerHandler       *provider.Handler
	mcpCatalogHandler     *mcpcatalog.Handler
	mdmAssetSourceHandler *mdmassetsource.Handler
	adminWorkspaceHandler *adminworkspace.Handler
	providerInstaller     networkPolicyProviderInstaller
	now                   func() time.Time
}

func New(services *services.Services) (*Controller, error) {
	c := &Controller{
		services: services,
		now:      time.Now,
	}

	c.setupRoutes()
	c.setupEveryReplicaRoutes()
	c.setupLocalK8sRoutes()

	services.Router.PosStart(c.PostStart)

	return c, nil
}

func (c *Controller) PreStart(ctx context.Context) error {
	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, "remove_hosted_agent_runtime", func() error {
		if err := deleteHostedAgentRuntime(ctx, c.services.LocalK8sClient, c.services.MCPServerNamespace); err != nil {
			return err
		}
		return c.services.GatewayClient.DeleteHostedAgentRecords(ctx)
	}); err != nil {
		return fmt.Errorf("failed to remove legacy Hosted Agents: %w", err)
	}

	if err := data.Data(ctx, c.services.StorageClient, data.Defaults{
		SkillRepoURL: c.services.DefaultSkillRepoURL,
		SkillRepoRef: c.services.DefaultSkillRepoRef,
	}); err != nil {
		return fmt.Errorf("failed to apply data: %w", err)
	}

	if err := migrateDefaultModelAccessPolicyModels(ctx, c.services.StorageClient); err != nil {
		return fmt.Errorf("failed to migrate default model access policy models: %w", err)
	}

	if err := ensureDefaultUserRoleSetting(ctx, c.services.StorageClient); err != nil {
		return fmt.Errorf("failed to ensure default user role setting: %w", err)
	}

	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, "reset_unsupported_default_user_role", func() error {
		return repairDefaultUserRoleSetting(ctx, c.services.StorageClient)
	}); err != nil {
		return fmt.Errorf("failed to repair default user role setting: %w", err)
	}

	resourceMaximums, err := c.services.MCPSessionManager.StartupKubernetesResourceMaximums(ctx, c.services.StorageClient)
	if err != nil {
		return fmt.Errorf("failed to get effective K8s resource maximums: %w", err)
	}
	if err := ensureK8sSettings(ctx, c.services.StorageClient, c.services.PodSchedulingSettingsFromHelm, c.services.PSASettingsFromHelm, resourceMaximums); err != nil {
		return fmt.Errorf("failed to ensure K8s settings: %w", err)
	}
	if err := ensureAppPreferences(ctx, c.services.StorageClient); err != nil {
		return fmt.Errorf("failed to ensure app preferences: %w", err)
	}

	if err := addCatalogIDToAccessControlRules(ctx, c.services.StorageClient); err != nil {
		return fmt.Errorf("failed to add catalog ID to access control rules: %w", err)
	}

	if err := migrateAuditLogExportSourceTypes(ctx, c.services.StorageClient); err != nil {
		return fmt.Errorf("failed to migrate audit-log export source types: %w", err)
	}

	if err := deleteToolReferenceOwnedModels(ctx, c.services.StorageClient); err != nil {
		return fmt.Errorf("failed to delete ToolReference-owned models: %w", err)
	}

	// Ensure PowerUserWorkspaces exist for all admin users on startup
	if err := c.adminWorkspaceHandler.EnsureAllAdminAndOwnerWorkspaces(ctx, c.services.StorageClient, system.DefaultNamespace); err != nil {
		return fmt.Errorf("failed to ensure admin workspaces: %w", err)
	}

	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, obotAgentRemovalMigrationName, func() error {
		return deleteObotAgentResources(ctx, c.services.StorageClient, c.services.GatewayClient)
	}); err != nil {
		return fmt.Errorf("failed to delete Obot Agent resources: %w", err)
	}

	if err := c.reconcileServiceAccountKeys(ctx); err != nil {
		return fmt.Errorf("failed to reconcile service account keys: %w", err)
	}

	if err := c.ensureAuthProvidersAndModelProviders(ctx); err != nil {
		return fmt.Errorf("failed to ensure auth providers and model providers: %w", err)
	}

	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, "everything_acr_admin_obot_group", func() error {
		return migrateEverythingAccessControlRuleAdminGroup(ctx, c.services.StorageClient)
	}); err != nil {
		return fmt.Errorf("failed to migrate everything access control rule admin group: %w", err)
	}

	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, compositemigration.MigrationName, func() error {
		return compositemigration.New(c.services.GatewayClient).MigrateAll(ctx, c.services.StorageClient)
	}); err != nil {
		return fmt.Errorf("failed to migrate composite MCP servers: %w", err)
	}

	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, catalogmigration.MigrationName, func() error {
		return catalogmigration.New(c.services.GatewayClient, c.syncCatalogForMigration).MigrateAll(ctx, c.services.StorageClient)
	}); err != nil {
		return fmt.Errorf("failed to migrate standalone MCP servers: %w", err)
	}
	if err := catalogmigration.Cleanup(ctx, c.services.StorageClient); err != nil {
		return fmt.Errorf("failed to clean up legacy MCP servers: %w", err)
	}

	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, "vmcp_default_admin_obot_groups", func() error {
		return migrateVMCPDefaultAdminGroups(ctx, c.services.StorageClient)
	}); err != nil {
		return fmt.Errorf("failed to migrate vMCP default admin groups: %w", err)
	}
	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, vmcpEverythingAdminGroupsMigrationName, func() error {
		return migrateVMCPEverythingAdminGroups(ctx, c.services.StorageClient)
	}); err != nil {
		return fmt.Errorf("failed to migrate vMCP everything admin groups: %w", err)
	}

	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, catalogEntryStaticConfigurationMigrationName, func() error {
		return migrateCatalogEntryStaticConfiguration(ctx, c.services.StorageClient, c.services.GatewayClient)
	}); err != nil {
		return fmt.Errorf("failed to migrate catalog entry static configuration: %w", err)
	}

	if err := c.services.GatewayClient.MigrateKinmIfNotRun(ctx, vmcpSourceDigestMigrationName, func() error {
		return migrateVMCPSourceDigests(ctx, c.services.StorageClient)
	}); err != nil {
		return fmt.Errorf("failed to migrate vMCP component source digests: %w", err)
	}

	return nil
}

// syncCatalogForMigration syncs a catalog before the vMCP migration snapshots
// its entries. The default catalog's source is migrated first; otherwise this
// would sync the old source and the post-start migration would sync it again.
func (c *Controller) syncCatalogForMigration(ctx context.Context, key kclient.ObjectKey) error {
	if key.Namespace == system.DefaultNamespace && key.Name == system.DefaultCatalog {
		if err := c.mcpCatalogHandler.SetUpDefaultMCPCatalog(ctx, c.services.StorageClient); err != nil {
			return err
		}
	}
	return c.mcpCatalogHandler.SyncNow(ctx, c.services.StorageClient, key)
}

func (c *Controller) PostStart(ctx context.Context, client kclient.Client) {
	// This process was just promoted. As a standby its watches waited on
	// notifications, and a peer that was not sending them leaves the cache up to a
	// poll interval behind. Have every watch list again before acting on it.
	c.services.StorageDB.Refresh()
	// The engine starts independently; wait without blocking unrelated leader startup work.
	go func() {
		if err := c.services.BifrostEngine.Wait(ctx); err != nil {
			slog.Warn("legacy provider import skipped because the LLM gateway did not start", "error", err)
			return
		}
		allowPrivateNetwork := c.services.MCPSessionManager.RemoteMCPURLValidationConfig().AllowPrivateIPMCP
		if err := c.services.BifrostEngine.ImportLegacyModelProviders(ctx, client, c.services.GatewayClient, allowPrivateNetwork); err != nil {
			slog.Warn("legacy provider import failed; failed families will retry on the next leader startup", "error", err)
		}
		// Initial discovery may have run before import; refresh models for all successful families.
		if err := llmengine.TriggerModelSync(ctx, client); err != nil {
			slog.Warn("failed to trigger model discovery after legacy provider import", "error", err)
		}
	}()
	// A billed environment's Subscription and EntitlementUsage have to exist for the leader to keep them current.
	if c.services.BillingProvider != nil {
		if err := subscription.EnsureResources(ctx, client); err != nil {
			panic(err)
		}
	}
	// Delete expired and retained data from the leader only, so replicas don't repeat the same deletes.
	c.services.GatewayClient.StartCleanups(ctx, c.services.EntitlementProvider, c.services.EgressAuditLogRetentionDays, c.services.AgentDelegationCleanup)
	if c.services.Substrate != nil {
		handler := &agentinstance.Handler{Substrate: c.services.Substrate, Gateway: c.services.GatewayClient}
		go handler.RunMaintenance(ctx, client)
	}

	if err := providerconfigurationchange.CleanupOrphanedStagedCredentials(
		ctx,
		client,
		c.services.GatewayClient,
		time.Now(),
		providerconfigurationchange.OrphanedStagedCredentialGracePeriod,
	); err != nil {
		panic(fmt.Errorf("cleanup orphaned staged provider credentials: %w", err))
	}
	if err := providerconfigurationchange.EnsureDaemonSync(ctx, client); err != nil {
		panic(err)
	}
	go c.providerHandler.PollRegistries(ctx, client)

	if err := c.services.PersistentTokenServer.EnsureJWK(ctx); err != nil {
		panic(fmt.Errorf("failed to ensure JWK: %w", err))
	}

	if err := modelinfosource.DeleteDefaultSource(ctx, client); err != nil {
		panic(err)
	}
	if err := c.mdmAssetSourceHandler.SetUpDefaultMDMAssetSource(ctx, client); err != nil {
		panic(fmt.Errorf("failed to set up default MDM asset source: %w", err))
	}

	if err := c.mcpCatalogHandler.SetUpDefaultMCPCatalog(ctx, client); err != nil {
		panic(fmt.Errorf("failed to set up default mcp catalog: %w", err))
	}

	if err := adminmcp.EnsureCatalogEntry(ctx, client); err != nil {
		// Obot Admin is optional, so its absence until the next startup must not stop Obot from starting.
		slog.Error("failed to seed Obot Admin; it will be retried on the next startup", "error", err)
	}

	if err := c.mcpCatalogHandler.SetUpDefaultSystemMCPCatalog(ctx, client); err != nil {
		panic(fmt.Errorf("failed to set up default system mcp catalog: %w", err))
	}

	if err := c.reconcileNetworkPolicyProvider(ctx); err != nil {
		panic(fmt.Errorf("failed to ensure network policy provider: %w", err))
	}

	// Re-trigger all MCPServerCatalogEntries after startup to ensure MCPServers
	// that were reconciled before their catalog entries get notified of any pending updates.
	// This fixes a race condition where catalog entry changes might not trigger MCPServer
	// reconciliation if the server hadn't registered its watch yet.
	go c.retriggerCatalogEntries(ctx, client)

	go c.runServiceAccountKeyRotation(ctx)
}

// retriggerCatalogEntries touches all MCPServerCatalogEntries to trigger their handlers,
// which in turn fires triggers to all MCPServers watching them. This ensures that any
// MCPServers that missed initial catalog entry change notifications get reconciled.
func (c *Controller) retriggerCatalogEntries(ctx context.Context, client kclient.Client) {
	// Wait a short period to allow initial reconciliation of MCPServers to complete.
	// This gives MCPServers time to register their watches on catalog entries.
	select {
	case <-ctx.Done():
		return
	case <-time.After(5 * time.Second):
	}

	var entries v1.MCPServerCatalogEntryList
	if err := client.List(ctx, &entries, &kclient.ListOptions{
		Namespace: system.DefaultNamespace,
	}); err != nil {
		slog.Error("Failed to list MCPServerCatalogEntries for re-trigger", "error", err)
		return
	}

	slog.Info("Re-triggering MCPServerCatalogEntries to ensure MCPServer watches are established", "count", len(entries.Items))

	for _, entry := range entries.Items {
		// Touch the entry's metadata to trigger reconciliation.
		// We use an annotation update to avoid modifying actual data.
		patch := kclient.MergeFrom(entry.DeepCopy())
		if entry.Annotations == nil {
			entry.Annotations = make(map[string]string)
		}
		entry.Annotations["obot.ai/startup-retrigger"] = time.Now().Format(time.RFC3339)

		if err := client.Patch(ctx, &entry, patch); err != nil {
			slog.Warn("Failed to re-trigger MCPServerCatalogEntry", "name", entry.Name, "error", err)
			continue
		}
	}

	slog.Info("Completed re-triggering MCPServerCatalogEntries")
}

func (c *Controller) Start(ctx context.Context) error {
	if err := c.services.Router.Start(ctx); err != nil {
		return fmt.Errorf("failed to start router: %w", err)
	}

	// Start the local Kubernetes router if it exists
	if c.services.LocalRouter != nil {
		if err := c.services.LocalRouter.Start(ctx); err != nil {
			return fmt.Errorf("failed to start local Kubernetes router: %w", err)
		}
	}
	// Tunnel peers are process-local, so this separate router intentionally has
	// no leader election and runs its handler on every Obot replica.
	if c.services.K8SEveryReplicaRouter != nil {
		if err := c.services.K8SEveryReplicaRouter.Start(ctx); err != nil {
			return fmt.Errorf("failed to start tunnel peer Kubernetes router: %w", err)
		}
	}
	if c.services.EveryReplicaRouter != nil {
		if err := c.services.EveryReplicaRouter.Start(ctx); err != nil {
			return fmt.Errorf("failed to start every replica router: %w", err)
		}
	}

	return nil
}

func ensureDefaultUserRoleSetting(ctx context.Context, client kclient.Client) error {
	var defaultRoleSetting v1.UserDefaultRoleSetting
	if err := client.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: system.DefaultRoleSettingName}, &defaultRoleSetting); apierrors.IsNotFound(err) {
		defaultRoleSetting = v1.UserDefaultRoleSetting{
			Name:      system.DefaultRoleSettingName,
			Namespace: system.DefaultNamespace,
			Spec: v1.UserDefaultRoleSettingSpec{
				Role: types.RoleBasic,
			},
		}

		return client.Create(ctx, &defaultRoleSetting)
	} else if err != nil {
		return err
	}

	return nil
}

func repairDefaultUserRoleSetting(ctx context.Context, client kclient.Client) error {
	key := kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: system.DefaultRoleSettingName}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var setting v1.UserDefaultRoleSetting
		if err := client.Get(ctx, key, &setting); err != nil {
			return err
		}
		previous := setting.Spec.Role
		if previous.IsValidUserRole() {
			return nil
		}
		// Preserve the configured role on direct upgrades from the pre-bitflag encoding.
		switch previous {
		case 1:
			setting.Spec.Role = types.RoleAdmin
		case 2:
			setting.Spec.Role = types.RolePowerUserPlus
		case 3:
			setting.Spec.Role = types.RolePowerUser
		default:
			setting.Spec.Role = types.RoleBasic
		}
		if err := client.Update(ctx, &setting); err != nil {
			return err
		}
		slog.Info("Repaired saved default user role", "previousRole", previous, "role", setting.Spec.Role)
		return nil
	})
}

// ensureK8sSettings ensures the K8sSettings resource exists with proper configuration.
// podSchedulingSettings: affinity, tolerations, resources, runtimeClassName - can be managed via Helm OR UI.
//
//	If provided (non-nil), SetViaHelm=true and UI cannot modify these settings.
//
// psaSettings: Pod Security Admission settings - always sourced from Helm/environment.
//
//	These are always applied regardless of SetViaHelm flag and cannot be modified via UI.
func ensureK8sSettings(ctx context.Context, client kclient.Client, podSchedulingSettings *v1.K8sSettingsSpec, psaSettings *v1.PodSecurityAdmissionSettings, resourceMaximums mcp.ResourceMaximums) error {
	settingsSetViaHelm := hasHelmPodSchedulingSettings(podSchedulingSettings)
	maximumsSetViaHelm := podSchedulingSettings != nil && podSchedulingSettings.MaximumsSetViaHelm

	var k8sSettings v1.K8sSettings
	if err := client.Get(ctx, kclient.ObjectKey{
		Namespace: system.DefaultNamespace,
		Name:      system.K8sSettingsName,
	}, &k8sSettings); apierrors.IsNotFound(err) {
		// Create default settings
		// SetViaHelm only applies to pod scheduling settings, not PSA
		k8sSettings = v1.K8sSettings{
			Name:      system.K8sSettingsName,
			Namespace: system.DefaultNamespace,
			Spec: v1.K8sSettingsSpec{
				SetViaHelm:         settingsSetViaHelm,
				MaximumsSetViaHelm: maximumsSetViaHelm,
			},
		}

		if settingsSetViaHelm {
			k8sSettings.Spec.Affinity = podSchedulingSettings.Affinity
			k8sSettings.Spec.Tolerations = podSchedulingSettings.Tolerations
			k8sSettings.Spec.Resources = podSchedulingSettings.Resources
			k8sSettings.Spec.RuntimeClassName = podSchedulingSettings.RuntimeClassName
		}
		if maximumsSetViaHelm {
			setK8sSettingsMaximums(&k8sSettings.Spec, podSchedulingSettings)
		}

		// PSA settings are always applied from environment/Helm (independent of SetViaHelm)
		k8sSettings.Spec.PodSecurityAdmission = psaSettings

		if err := validateStartupK8sSettingsResourceMaximums(k8sSettings.Spec, resourceMaximums); err != nil {
			return err
		}

		return client.Create(ctx, &k8sSettings)
	} else if err != nil {
		return err
	}

	// Determine if we need to update
	needsUpdate := false

	if settingsSetViaHelm {
		// Pod scheduling settings provided via Helm - lock them
		if !k8sSettings.Spec.SetViaHelm ||
			!affinityEqual(k8sSettings.Spec.Affinity, podSchedulingSettings.Affinity) ||
			!tolerationsEqual(k8sSettings.Spec.Tolerations, podSchedulingSettings.Tolerations) ||
			!resourcesEqual(k8sSettings.Spec.Resources, podSchedulingSettings.Resources) ||
			!classNameEqual(k8sSettings.Spec.RuntimeClassName, podSchedulingSettings.RuntimeClassName) {
			k8sSettings.Spec.SetViaHelm = true
			k8sSettings.Spec.Affinity = podSchedulingSettings.Affinity
			k8sSettings.Spec.Tolerations = podSchedulingSettings.Tolerations
			k8sSettings.Spec.Resources = podSchedulingSettings.Resources
			k8sSettings.Spec.RuntimeClassName = podSchedulingSettings.RuntimeClassName
			needsUpdate = true
		}
	} else if k8sSettings.Spec.SetViaHelm {
		// Pod scheduling settings were previously set via Helm but are now blank
		// Clear them and allow UI management
		k8sSettings.Spec.SetViaHelm = false
		k8sSettings.Spec.Affinity = nil
		k8sSettings.Spec.Tolerations = nil
		k8sSettings.Spec.Resources = nil
		k8sSettings.Spec.RuntimeClassName = nil
		needsUpdate = true
	}

	if maximumsSetViaHelm {
		if !k8sSettings.Spec.MaximumsSetViaHelm || !resourceMaximumsEqual(k8sSettings.Spec, *podSchedulingSettings) {
			k8sSettings.Spec.MaximumsSetViaHelm = true
			setK8sSettingsMaximums(&k8sSettings.Spec, podSchedulingSettings)
			needsUpdate = true
		}
	} else if k8sSettings.Spec.MaximumsSetViaHelm {
		k8sSettings.Spec.MaximumsSetViaHelm = false
		setK8sSettingsMaximums(&k8sSettings.Spec, nil)
		needsUpdate = true
	}

	// PSA settings are always sourced from environment/Helm (independent of SetViaHelm)
	if !psaSettingsEqual(k8sSettings.Spec.PodSecurityAdmission, psaSettings) {
		k8sSettings.Spec.PodSecurityAdmission = psaSettings
		needsUpdate = true
	}

	if err := validateStartupK8sSettingsResourceMaximums(k8sSettings.Spec, resourceMaximums); err != nil {
		return err
	}

	if needsUpdate {
		return client.Update(ctx, &k8sSettings)
	}

	return nil
}

func validateStartupK8sSettingsResourceMaximums(settings v1.K8sSettingsSpec, maximums mcp.ResourceMaximums) error {
	if err := mcp.ValidateConfiguredK8sSettingsResourceMaximums(settings, maximums); err != nil {
		return fmt.Errorf("configured K8s settings resource defaults exceed configured MCP Kubernetes resource maximums: %w. Increase the OBOT_SERVER_MCPK8S_MAX_* values or lower the configured K8s settings resources", err)
	}
	return nil
}

// Helper functions for comparing settings
func affinityEqual(a, b *corev1.Affinity) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return equality.Semantic.DeepEqual(a, b)
}

func tolerationsEqual(a, b []corev1.Toleration) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return equality.Semantic.DeepEqual(a, b)
}

func resourcesEqual(a, b *corev1.ResourceRequirements) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return equality.Semantic.DeepEqual(a, b)
}

func quantityEqual(a, b *resource.Quantity) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Cmp(*b) == 0
}

func hasHelmPodSchedulingSettings(settings *v1.K8sSettingsSpec) bool {
	if settings == nil {
		return false
	}
	return settings.SetViaHelm || settings.Affinity != nil || len(settings.Tolerations) > 0 ||
		settings.Resources != nil || settings.RuntimeClassName != nil
}

func resourceMaximumsEqual(a, b v1.K8sSettingsSpec) bool {
	return quantityEqual(a.MaxCPURequest, b.MaxCPURequest) &&
		quantityEqual(a.MaxCPULimit, b.MaxCPULimit) &&
		quantityEqual(a.MaxMemoryRequest, b.MaxMemoryRequest) &&
		quantityEqual(a.MaxMemoryLimit, b.MaxMemoryLimit)
}

func setK8sSettingsMaximums(settings *v1.K8sSettingsSpec, maximums *v1.K8sSettingsSpec) {
	if maximums == nil {
		settings.MaxCPURequest = nil
		settings.MaxCPULimit = nil
		settings.MaxMemoryRequest = nil
		settings.MaxMemoryLimit = nil
		return
	}
	settings.MaxCPURequest = maximums.MaxCPURequest
	settings.MaxCPULimit = maximums.MaxCPULimit
	settings.MaxMemoryRequest = maximums.MaxMemoryRequest
	settings.MaxMemoryLimit = maximums.MaxMemoryLimit
}

func classNameEqual(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func psaSettingsEqual(a, b *v1.PodSecurityAdmissionSettings) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Enabled == b.Enabled &&
		a.Enforce == b.Enforce &&
		a.EnforceVersion == b.EnforceVersion &&
		a.Audit == b.Audit &&
		a.AuditVersion == b.AuditVersion &&
		a.Warn == b.Warn &&
		a.WarnVersion == b.WarnVersion
}

func ensureAppPreferences(ctx context.Context, client kclient.Client) error {
	var appPrefs v1.AppPreferences
	err := client.Get(ctx, kclient.ObjectKey{
		Namespace: system.DefaultNamespace,
		Name:      system.AppPreferencesName,
	}, &appPrefs)
	if apierrors.IsNotFound(err) {
		// Create default preferences
		appPrefs = v1.AppPreferences{
			Name:      system.AppPreferencesName,
			Namespace: system.DefaultNamespace,
		}
		return kclient.IgnoreAlreadyExists(client.Create(ctx, &appPrefs))
	}
	return err
}

// setupLocalK8sRoutes sets up routes for the local Kubernetes router
func (c *Controller) setupLocalK8sRoutes() {
	if c.services.LocalRouter != nil && mcp.IsKubernetesBackend(c.services.MCPRuntimeBackend) {
		deploymentHandler := deployment.New(
			c.services.MCPServerNamespace,
			c.services.Router.Backend(),
			c.services.MCPSessionManager,
			c.services.MCPImagePullSecrets,
		)
		c.services.LocalRouter.Type(&appsv1.Deployment{}).IncludeRemoved().HandlerFunc(deploymentHandler.UpdateMCPServerStatus)
		c.services.LocalRouter.Type(&appsv1.Deployment{}).HandlerFunc(deploymentHandler.CleanupOldIDs)

		// Reconcile delete/update events for the provider token secret immediately,
		// instead of waiting for the periodic service-account key rotation loop.
		c.services.LocalRouter.Type(&corev1.Secret{}).Namespace(c.services.ServiceNamespace).Name(serviceaccounts.NetworkPolicySecretName).IncludeRemoved().HandlerFunc(c.reconcileServiceAccountSecretChange)
		// Secrets bound to MCP server config live in the obot namespace. Recheck the
		// servers bound to one when it changes, so their status stays current.
		c.services.LocalRouter.Type(&corev1.Secret{}).Namespace(c.services.ObotNamespace).IncludeRemoved().HandlerFunc(c.secretBindingHandler().SyncMCPServersForSecret)
	}
	if c.services.K8SEveryReplicaRouter != nil {
		peerHandler := tunnelpeer.New(c.services.TunnelManager.ID, c.services.TunnelManager)
		c.services.K8SEveryReplicaRouter.Type(&corev1.Service{}).Namespace(c.services.TunnelManager.ServiceNamespace).Name(c.services.TunnelManager.ServiceName).HandlerFunc(peerHandler.Reconcile)
	}
}

// secretBindingHandler returns the handler that records which MCP server secret
// bindings cannot be resolved. It reads Secrets from the local router's cache.
func (c *Controller) secretBindingHandler() *secretbinding.Handler {
	var secretClient kclient.Client
	if c.services.LocalRouter != nil && mcp.IsKubernetesBackend(c.services.MCPRuntimeBackend) {
		secretClient = c.services.LocalRouter.Backend()
	}
	return secretbinding.New(c.services.Router.Backend(), secretClient, c.services.ObotNamespace, c.services.MCPSecretBindingAllowedLabel)
}

// ensureLocalAuthProvider creates or updates the AuthProvider resource for the built-in local
// auth provider. It doesn't come from the provider registry like the others, because it runs
// inside this process rather than as a daemon.
func (c *Controller) ensureLocalAuthProvider(ctx context.Context) error {
	if c.services.LocalAuthProvider == nil {
		// Authentication is disabled, so there is nothing to log into.
		return nil
	}

	authProvider := localauth.AuthProvider()

	var existing v1.AuthProvider
	if err := c.services.StorageClient.Get(ctx, kclient.ObjectKeyFromObject(authProvider), &existing); apierrors.IsNotFound(err) {
		return c.services.StorageClient.Create(ctx, authProvider)
	} else if err != nil {
		return fmt.Errorf("failed to get local auth provider: %w", err)
	}

	if equality.Semantic.DeepEqual(existing.Spec, authProvider.Spec) {
		return nil
	}

	existing.Spec = authProvider.Spec
	return c.services.StorageClient.Update(ctx, &existing)
}

// ensureBifrostModelProvider creates the ModelProvider resource for the embedded LLM
// gateway. Like the local auth provider it runs inside this process, so it doesn't come
// from the provider registry.
func (c *Controller) ensureBifrostModelProvider(ctx context.Context) error {
	modelProvider := llmengine.ModelProviderResource()

	var existing v1.ModelProvider
	if err := c.services.StorageClient.Get(ctx, kclient.ObjectKeyFromObject(modelProvider), &existing); apierrors.IsNotFound(err) {
		// Replicas starting together race to create it; the one that loses has nothing to do.
		if err := c.services.StorageClient.Create(ctx, modelProvider); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
		return nil
	} else if err != nil {
		return fmt.Errorf("failed to get LLM gateway model provider: %w", err)
	}

	if equality.Semantic.DeepEqual(existing.Spec, modelProvider.Spec) {
		return nil
	}

	existing.Spec = modelProvider.Spec
	return c.services.StorageClient.Update(ctx, &existing)
}

func (c *Controller) ensureAuthProvidersAndModelProviders(ctx context.Context) error {
	if err := c.ensureLocalAuthProvider(ctx); err != nil {
		return fmt.Errorf("failed to ensure local auth provider: %w", err)
	}
	if err := c.ensureBifrostModelProvider(ctx); err != nil {
		return fmt.Errorf("failed to ensure LLM gateway model provider: %w", err)
	}

	var authProviders v1.AuthProviderList
	if err := c.services.StorageClient.List(ctx, &authProviders); err != nil {
		return fmt.Errorf("failed to list auth providers: %w", err)
	}

	// If there are no auth providers from the registry, then read the registry to get them
	// populated and statuses set. This works around a problem where the controllers weren't
	// shutting down properly, which caused a significant delay in startup when upgrading from
	// v0.22.1. The built-in local auth provider doesn't come from the registry, so it doesn't
	// count towards this check.
	if len(authProviders.Items) <= 1 {
		if err := c.providerHandler.ReadFromRegistry(ctx, c.services.StorageClient); err != nil {
			return fmt.Errorf("failed to read from registry: %w", err)
		}

		if err := c.services.StorageClient.List(ctx, &authProviders); err != nil {
			return fmt.Errorf("failed to list auth providers: %w", err)
		}

		for _, authProvider := range authProviders.Items {
			if err := provider.SetAuthProviderConfiguredStatus(ctx, c.services.GatewayClient, c.services.EntitlementProvider, &authProvider); err != nil {
				return fmt.Errorf("failed to set auth provider configured status: %w", err)
			}

			if err := c.services.StorageClient.Status().Update(ctx, &authProvider); err != nil {
				return fmt.Errorf("failed to update auth provider: %w", err)
			}
		}
	}

	storage := c.services.StorageClient
	go c.services.BifrostEngine.RunStartupTasks(ctx, storage)
	return nil
}
