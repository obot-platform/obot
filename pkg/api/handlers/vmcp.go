package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/accesscontrolrule"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/operations"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/groupref"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/mcpcatalog"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/retry"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// staticConfigurationUndoTimeout bounds putting a vMCP's stored configuration back after a failed update, which
	// doesn't stop when the request's context does.
	staticConfigurationUndoTimeout = 10 * time.Second
)

type VMCPHandler struct {
	acrHelper                 *accesscontrolrule.Helper
	mcpBackend                string
	secretBindingAllowedLabel string
}

func NewVMCPHandler(acrHelper *accesscontrolrule.Helper, mcpBackend, secretBindingAllowedLabel string) *VMCPHandler {
	return &VMCPHandler{
		acrHelper:                 acrHelper,
		mcpBackend:                mcpBackend,
		secretBindingAllowedLabel: secretBindingAllowedLabel,
	}
}

func (*VMCPHandler) List(req api.Context) error {
	var list v1.VMCPList
	if err := req.List(&list); err != nil {
		return fmt.Errorf("failed to list VMCPs: %w", err)
	}

	all := req.UserCanViewAdmin() && req.URL.Query().Get("all") == "true"
	minimal := req.URL.Query().Get("minimal") == "true"

	instances, err := vmcpconfig.FindInstances(req.Context(), req.Storage, req.Namespace(), req.User.GetUID())
	if err != nil {
		return fmt.Errorf("resolve vMCP callback paths: %w", err)
	}

	items := make([]types.VMCP, 0, len(list.Items))
	for itemIndex := range list.Items {
		if all || authz.UserCanReadVMCP(req.User, &list.Items[itemIndex]) {
			item := convertVMCPForInstance(req, list.Items[itemIndex], instances[list.Items[itemIndex].Name])
			if minimal {
				minimizeVMCP(&item)
			}
			items = append(items, item)
		}
	}
	return req.Write(types.VMCPList{Items: items})
}

func minimizeVMCP(vmcp *types.VMCP) {
	for i := range vmcp.Components {
		component := &vmcp.Components[i]
		component.CatalogEntry.Manifest = minimalVMCPComponentManifest(component.CatalogEntry.Manifest)
		component.ToolOverrides = minimalToolOverrides(component.ToolOverrides)
	}
	for i := range vmcp.Status.Components {
		status := &vmcp.Status.Components[i]
		if status.ConnectionSnapshot != nil {
			snapshot := *status.ConnectionSnapshot
			snapshot.Manifest = minimalVMCPComponentManifest(snapshot.Manifest)
			status.ConnectionSnapshot = &snapshot
		}
	}
}

func minimalVMCPComponentManifest(manifest types.MCPServerCatalogEntryManifest) types.MCPServerCatalogEntryManifest {
	return types.MCPServerCatalogEntryManifest{
		Metadata:         manifest.Metadata,
		EntryKey:         manifest.EntryKey,
		Name:             manifest.Name,
		ShortDescription: manifest.ShortDescription,
		Icon:             manifest.Icon,
		Runtime:          manifest.Runtime,
		RemoteConfig:     manifest.RemoteConfig,
	}
}

func minimalToolOverrides(overrides []types.ToolOverride) []types.ToolOverride {
	if overrides == nil {
		return nil
	}
	result := make([]types.ToolOverride, len(overrides))
	for i, override := range overrides {
		result[i] = types.ToolOverride{
			Name:         override.Name,
			OverrideName: override.OverrideName,
			Enabled:      override.Enabled,
		}
	}
	return result
}

func (*VMCPHandler) Get(req api.Context) error {
	var vmcp v1.VMCP
	if err := req.Get(&vmcp, req.PathValue("vmcp_id")); err != nil {
		return fmt.Errorf("failed to get VMCP: %w", err)
	}
	instance, err := vmcpconfig.FindInstance(req.Context(), req.Storage, vmcp.Namespace, vmcp.Name, req.User.GetUID())
	if err != nil {
		return err
	}
	return req.Write(convertVMCPForInstance(req, vmcp, instance))
}

// vmcpForUser limits a shared VMCP to the components, tools, and profiles that
// apply to the requesting user. Administrators and personal owners manage the definition,
// and admin read-only users and auditors review it, so they see all of it.
func vmcpForUser(req api.Context, vmcp v1.VMCP) v1.VMCP {
	if req.UserCanViewAdmin() || authz.UserCanManageVMCP(req.User, &vmcp) {
		return vmcp
	}

	vmcp = *vmcp.DeepCopy()
	manifest := &vmcp.Spec.Manifest
	manifest.Components = vmcpconfig.EnabledComponents(req.User, vmcp, manifest.Components)
	// Only the profiles grant tools here. An instance's selection narrows its own
	// connection, not the VMCP definition.
	grant := vmcpconfig.AllowedTools(req.User, vmcp, nil)
	for i := range manifest.Components {
		component := &manifest.Components[i]
		component.ToolOverrides, _ = vmcpconfig.GrantedToolOverrides(component.ID, component.ToolOverrides, grant)
	}
	manifest.Profiles = vmcpconfig.CallerProfiles(req.User, vmcp)

	// A GitOps vMCP with a missing catalog entry refuses every connection, including ones that
	// only use visible components, so check before hiding statuses.
	sourceMissing := vmcpSourceMissing(vmcp)

	// Component statuses are keyed by name. Readiness only reflects the visible components.
	visible := make(map[string]struct{}, len(manifest.Components))
	for _, component := range manifest.Components {
		visible[component.Name] = struct{}{}
	}
	vmcp.Status.Components = slices.DeleteFunc(vmcp.Status.Components, func(status v1.VMCPComponentStatus) bool {
		_, ok := visible[status.Name]
		return !ok
	})
	vmcp.Status.Ready = !sourceMissing && len(vmcp.Status.Components) == len(manifest.Components) && !slices.ContainsFunc(vmcp.Status.Components, func(status v1.VMCPComponentStatus) bool {
		return !status.Ready
	})
	return vmcp
}

// vmcpSourceMissing reports whether a GitOps vMCP refuses connections because a catalog entry it uses is missing.
func vmcpSourceMissing(vmcp v1.VMCP) bool {
	return vmcp.Spec.SourceURL != "" && slices.ContainsFunc(vmcp.Status.Components, func(status v1.VMCPComponentStatus) bool {
		return status.SourceMissing
	})
}

func (h *VMCPHandler) Create(req api.Context) error {
	var manifest types.VMCPManifest
	if err := req.Read(&manifest); err != nil {
		return types.NewErrBadRequest("failed to read VMCP manifest: %v", err)
	}
	personalServer := !req.UserIsAdmin() || req.URL.Query().Get("scope") == "personal"

	manifest.Default(personalServer)
	var userID string
	if personalServer {
		userID = req.User.GetUID()
	}

	if err := h.loadComponentSnapshots(req, &manifest, userID, nil, true, nil); err != nil {
		return err
	}

	if err := manifest.Validate(); err != nil {
		return types.NewErrBadRequest("invalid VMCP manifest: %v", err)
	}
	if err := h.validateConfigurationSecretBindings(req, manifest, userID); err != nil {
		return err
	}

	if err := vmcpconfig.InitializeComponentIDs(&manifest); err != nil {
		return types.NewErrBadRequest("invalid VMCP manifest: %v", err)
	}
	if err := vmcpconfig.InitializeProfileIDs(&manifest); err != nil {
		return types.NewErrBadRequest("invalid VMCP manifest: %v", err)
	}

	staticConfiguration := vmcpconfig.ExtractStaticConfiguration(&manifest, nil)

	vmcp := v1.VMCP{
		Finalizers:   []string{v1.VMCPFinalizer},
		GenerateName: system.VMCPPrefix,
		Namespace:    req.Namespace(),
		Spec: v1.VMCPSpec{
			Manifest:      manifest,
			UserID:        userID,
			CreatorUserID: req.User.GetUID(),
		},
	}
	if err := writeNewSubjects(req, groupref.VMCPProfileSubjects(manifest), nil, func() error {
		if err := req.Create(&vmcp); err != nil {
			return fmt.Errorf("failed to create VMCP: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}
	// The subjects the vMCP grants are recorded once it is created for good. A create that fails after this deletes the
	// vMCP, which then granted no one anything; only a vMCP that could not be deleted is recorded as created.
	removeOnFailure := func(err error) error {
		if cleanupErr := req.Delete(&vmcp); cleanupErr != nil {
			recordProfileSubjectChanges(req, vmcp.Name, subjectChangeCreate, nil, manifest.Profiles)
			return errors.Join(err, cleanupErr)
		}
		return err
	}
	if err := req.GatewayClient.UpsertCredential(req.Context(), gatewaytypes.Credential{
		Context: vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name),
		Name:    vmcpconfig.ConfigurationCredentialName(),
		Secrets: staticConfiguration,
	}); err != nil {
		return removeOnFailure(fmt.Errorf("failed to store VMCP static configuration: %w", err))
	}
	if err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		if err := req.Get(&vmcp, vmcp.Name); err != nil {
			return err
		}
		vmcpconfig.SetStaticConfigurationHashes(&vmcp, staticConfiguration)
		return req.Update(&vmcp)
	}); err != nil {
		return removeOnFailure(fmt.Errorf("failed to publish VMCP static configuration: %w", err))
	}
	recordProfileSubjectChanges(req, vmcp.Name, subjectChangeCreate, nil, manifest.Profiles)
	instance, err := vmcpconfig.FindInstance(req.Context(), req.Storage, vmcp.Namespace, vmcp.Name, req.User.GetUID())
	if err != nil {
		return err
	}
	return req.WriteCreated(convertVMCPForInstance(req, vmcp, instance))
}

func (h *VMCPHandler) Update(req api.Context) error {
	var vmcp v1.VMCP
	if err := req.Get(&vmcp, req.PathValue("vmcp_id")); err != nil {
		return fmt.Errorf("failed to get VMCP: %w", err)
	}

	if vmcp.Spec.SourceURL != "" {
		return types.NewErrBadRequest("catalog synced vMCP %s cannot be updated via API", vmcp.Name)
	}

	var manifest types.VMCPManifest
	if err := req.Read(&manifest); err != nil {
		return types.NewErrBadRequest("failed to read VMCP manifest: %v", err)
	}

	manifest.Default(vmcp.Spec.UserID != "")

	if err := vmcpconfig.ReconcileComponentIDs(vmcp.Spec.Manifest, &manifest); err != nil {
		return types.NewErrBadRequest("invalid VMCP manifest: %v", err)
	}
	if err := vmcpconfig.ReconcileProfileIDs(vmcp.Spec.Manifest, &manifest); err != nil {
		return types.NewErrBadRequest("invalid VMCP manifest: %v", err)
	}
	vmcpconfig.PruneRemovedComponentProfiles(vmcp.Spec.Manifest.Components, &manifest)
	if err := h.loadComponentSnapshots(req, &manifest, vmcp.Spec.UserID, vmcp.Spec.Manifest.Components, true, nil); err != nil {
		return err
	}
	if err := manifest.Validate(); err != nil {
		return types.NewErrBadRequest("invalid VMCP manifest: %v", err)
	}
	if err := h.validateConfigurationSecretBindings(req, manifest, vmcp.Spec.UserID); err != nil {
		return err
	}
	previousSubjects := groupref.VMCPProfileSubjects(vmcp.Spec.Manifest)

	credentialContext := vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name)
	credentialName := vmcpconfig.StaticConfigurationCredentialName(&vmcp)
	// What the stored vMCP publishes now. If it still does after a failed update, no other update published since.
	publishedHash := vmcp.Spec.StaticConfigurationHash

	cred, err := req.GatewayClient.RevealCredential(req.Context(), []string{credentialContext}, credentialName)
	if err != nil && !errors.As(err, &gclient.CredentialNotFoundError{}) {
		return fmt.Errorf("failed to reveal VMCP static configuration: %w", err)
	}
	hadCredential := err == nil

	staticConfiguration := vmcpconfig.ExtractStaticConfiguration(&manifest, cred.Secrets)
	previousProfiles := slices.Clone(vmcp.Spec.Manifest.Profiles)
	vmcp.Spec.Manifest = manifest
	if vmcp.Spec.StaticConfigurationCredentialName != "" {
		vmcpconfig.VersionStaticConfiguration(&vmcp, staticConfiguration)
	} else {
		vmcpconfig.SetStaticConfigurationHashes(&vmcp, staticConfiguration)
	}

	if err := writeNewSubjects(req, groupref.VMCPProfileSubjects(manifest), previousSubjects, func() error {
		if err := req.GatewayClient.UpsertCredential(req.Context(), gatewaytypes.Credential{
			Context: credentialContext,
			Name:    vmcpconfig.StaticConfigurationCredentialName(&vmcp),
			Secrets: staticConfiguration,
		}); err != nil {
			return fmt.Errorf("failed to store VMCP static configuration: %w", err)
		}
		if err := req.Update(&vmcp); err != nil {
			err = fmt.Errorf("failed to update VMCP: %w", err)

			// The vMCP wasn't updated, so undo the credential write, even if the caller has gone away.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), staticConfigurationUndoTimeout)
			defer cancel()

			// Check what the stored vMCP publishes first. If another update published its configuration since this
			// one read the vMCP, the credential may be its own, so leave it. A conflict with a write that published
			// nothing, like a controller's status update, is undone.
			var stored v1.VMCP
			if getErr := req.Storage.Get(ctx, kclient.ObjectKeyFromObject(&vmcp), &stored); getErr != nil {
				// A deleted vMCP has nothing left to undo.
				return errors.Join(err, kclient.IgnoreNotFound(getErr))
			}
			if stored.Spec.StaticConfigurationHash != publishedHash {
				return err
			}

			var cleanupErr error
			if hadCredential {
				// Put back what was stored.
				cleanupErr = req.GatewayClient.UpsertCredential(ctx, gatewaytypes.Credential{
					Context: credentialContext,
					Name:    credentialName,
					Secrets: cred.Secrets,
				})
			} else {
				// Nothing was stored before, remove what this update stored.
				_, cleanupErr = req.GatewayClient.DeleteCredential(ctx, credentialContext, credentialName)
			}
			return errors.Join(err, cleanupErr)
		}
		return nil
	}); err != nil {
		return err
	}
	recordProfileSubjectChanges(req, vmcp.Name, subjectChangeUpdate, previousProfiles, manifest.Profiles)
	instance, err := vmcpconfig.FindInstance(req.Context(), req.Storage, vmcp.Namespace, vmcp.Name, req.User.GetUID())
	if err != nil {
		return err
	}
	return req.Write(convertVMCPForInstance(req, vmcp, instance))
}

// TriggerUpdate adopts current catalog snapshots in one resource update. It does
// not change policies or credentials; ordinary edits never refresh snapshots.
// A catalog-synced vMCP adopts snapshots only through catalog sync, which checks
// what Git must provide, so for one it only releases outdated connection snapshots.
func (h *VMCPHandler) TriggerUpdate(req api.Context) error {
	var (
		vmcp       v1.VMCP
		allBlocked error
	)
	if err := req.Get(&vmcp, req.PathValue("vmcp_id")); err != nil {
		return err
	}
	if vmcp.Spec.SourceURL != "" {
		return releaseCatalogVMCPConnectionSnapshots(req, vmcp)
	}
	blocked := map[string]error{}
	// Controllers write the vMCP's status concurrently, so reload and retry on conflict.
	if err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		if err := req.Get(&vmcp, req.PathValue("vmcp_id")); err != nil {
			return err
		}
		previous := slices.Clone(vmcp.Spec.Manifest.Components)
		clear(blocked)
		allBlocked = nil
		if err := h.loadComponentSnapshots(req, &vmcp.Spec.Manifest, vmcp.Spec.UserID, previous, false, blocked); err != nil {
			return err
		}
		// A partial update still succeeds; one that can adopt nothing reports why. It has nothing to publish, but
		// connections still release their outdated snapshots below, or drift would report an update that never clears.
		if len(blocked) == len(previous) {
			for _, component := range previous {
				if err := blocked[component.ID]; err != nil {
					allBlocked = err
					return nil
				}
			}
		}
		if err := vmcp.Spec.Manifest.Validate(); err != nil {
			return types.NewErrBadRequest("invalid VMCP manifest: %v", err)
		}
		for _, component := range vmcp.Spec.Manifest.Components {
			if _, err := types.MapCatalogEntryToServer(component.CatalogEntry.Manifest, "", true); err != nil {
				return types.NewErrBadRequest("invalid component %q: %v", component.Name, err)
			}
		}
		return req.Update(&vmcp)
	}); err != nil {
		return err
	}
	// Release snapshots only after any update is published; when every component is blocked, nothing was
	// published and connections move onto the unchanged snapshots. Drift detection keeps reporting
	// snapshots that remain, so a failed release is completed by triggering the update again.
	if err := releaseOutdatedLegacyComponents(req, vmcp); err != nil {
		return err
	}
	return allBlocked
}

// releaseCatalogVMCPConnectionSnapshots releases the outdated snapshots that a catalog-synced vMCP's
// connections retain, and refuses the update when there are none, since only catalog sync updates
// the vMCP itself.
func releaseCatalogVMCPConnectionSnapshots(req api.Context, vmcp v1.VMCP) error {
	var instances v1.VMCPInstanceList
	if err := req.List(&instances, kclient.MatchingFields{"spec.manifest.vmcpID": vmcp.Name}); err != nil {
		return err
	}
	if !slices.ContainsFunc(instances.Items, func(instance v1.VMCPInstance) bool {
		return releaseOutdatedLegacyComponentsOf(vmcp, instance.DeepCopy())
	}) {
		return types.NewErrBadRequest("catalog synced vMCP %s is updated by catalog sync", vmcp.Name)
	}
	return releaseOutdatedLegacyComponents(req, vmcp)
}

// releaseOutdatedLegacyComponents releases the outdated snapshots that migrated connections retain
// for components of the published vMCP. Snapshots retained for a component the update changed
// are already released by the change itself. Those of a blocked component are released too: the
// connection moves onto the component's kept snapshot, which the blocked assignment does not affect.
func releaseOutdatedLegacyComponents(req api.Context, vmcp v1.VMCP) error {
	var instances v1.VMCPInstanceList
	if err := req.List(&instances, kclient.MatchingFields{"spec.manifest.vmcpID": vmcp.Name}); err != nil {
		return err
	}
	var refusal string
	for i := range instances.Items {
		instance := &instances.Items[i]
		err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
			if !releaseOutdatedLegacyComponentsOf(vmcp, instance) {
				return nil
			}
			err := req.Update(instance)
			if apierrors.IsConflict(err) {
				// Reload the connection so the next attempt releases from its current snapshots.
				if err := req.Get(instance, instance.Name); err != nil {
					return err
				}
			}
			return err
		})
		if refused, ok := mcp.ComputeLimitRefusal(err); ok {
			// Keep releasing the others. This connection keeps its snapshot until there's room.
			refusal = refused
			continue
		}
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to update VMCP instance %q: %w", instance.Name, err)
		}
	}
	if refusal != "" {
		return types.NewErrHTTP(http.StatusPaymentRequired, "The vMCP was updated, but some of its connections keep their current versions. "+refusal)
	}
	return nil
}

// releaseOutdatedLegacyComponentsOf removes an instance's outdated snapshots and reports whether
// it removed any.
func releaseOutdatedLegacyComponentsOf(vmcp v1.VMCP, instance *v1.VMCPInstance) bool {
	if !instance.DeletionTimestamp.IsZero() {
		return false
	}
	var outdated []types.VMCPComponent
	for _, component := range vmcp.Spec.Manifest.Components {
		if legacy, ok := vmcpconfig.LegacyComponent(vmcp, *instance, component); ok && vmcpconfig.LegacyComponentNeedsUpdate(legacy, component) {
			outdated = append(outdated, legacy)
		}
	}
	if len(outdated) == 0 {
		return false
	}
	instance.Spec.LegacyComponents = slices.DeleteFunc(instance.Spec.LegacyComponents, func(legacy types.VMCPComponent) bool {
		return slices.ContainsFunc(outdated, func(released types.VMCPComponent) bool {
			return released.ID == legacy.ID && released.SourceDigest == legacy.SourceDigest
		})
	})
	return true
}

func (*VMCPHandler) Reveal(req api.Context) error {
	var vmcp v1.VMCP
	if err := req.Get(&vmcp, req.PathValue("vmcp_id")); err != nil {
		return fmt.Errorf("failed to get VMCP: %w", err)
	}

	secrets, err := readVMCPStaticConfiguration(req, &vmcp)
	if err != nil {
		return fmt.Errorf("failed to reveal VMCP configuration: %w", err)
	}

	return req.Write(vmcpConfiguration(vmcp.Spec.Manifest.Components, secrets, types.VMCPConfigurationPolicyFixed))
}

func (*VMCPHandler) ConfigurationPresence(req api.Context) error {
	var vmcp v1.VMCP
	if err := req.Get(&vmcp, req.PathValue("vmcp_id")); err != nil {
		return fmt.Errorf("failed to get VMCP: %w", err)
	}

	componentID := req.PathValue("component_id")
	index := slices.IndexFunc(vmcp.Spec.Manifest.Components, func(component types.VMCPComponent) bool {
		return component.ID == componentID
	})
	if index < 0 {
		return types.NewErrNotFound("VMCP component %q not found", componentID)
	}

	secrets, err := readVMCPStaticConfiguration(req, &vmcp)
	if err != nil {
		return fmt.Errorf("failed to check VMCP configuration presence: %w", err)
	}

	// Only list keys from the current component's fixed policies. The credential may still
	// contain values for a policy or component that was removed.
	presence := types.VMCPConfigurationPresence{ConfiguredFields: []string{}}
	for _, policy := range vmcp.Spec.Manifest.Components[index].Configuration {
		if policy.Policy == types.VMCPConfigurationPolicyFixed && policy.SecretBinding == nil &&
			secrets[vmcpconfig.ConfigurationKey(componentID, policy.Key)] != "" {
			presence.ConfiguredFields = append(presence.ConfiguredFields, policy.Key)
		}
	}
	req.ResponseWriter.Header().Set("Cache-Control", "no-store")
	return req.Write(presence)
}

func readVMCPStaticConfiguration(req api.Context, vmcp *v1.VMCP) (map[string]string, error) {
	credential, err := req.GatewayClient.RevealCredential(req.Context(),
		[]string{vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name)},
		vmcpconfig.StaticConfigurationCredentialName(vmcp),
	)
	if _, ok := errors.AsType[gclient.CredentialNotFoundError](err); ok {
		return nil, nil
	}
	return credential.Secrets, err
}

func (*VMCPHandler) Deconfigure(req api.Context) error {
	var vmcp v1.VMCP
	if err := req.Get(&vmcp, req.PathValue("vmcp_id")); err != nil {
		return fmt.Errorf("failed to get VMCP: %w", err)
	}

	// Publish an empty revision so a failed update leaves the active credentials intact.
	if vmcp.Spec.StaticConfigurationCredentialName != "" {
		vmcpconfig.VersionStaticConfiguration(&vmcp, map[string]string{})
		if err := req.GatewayClient.UpsertCredential(req.Context(), gatewaytypes.Credential{
			Context: vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name),
			Name:    vmcpconfig.StaticConfigurationCredentialName(&vmcp),
			Secrets: map[string]string{},
		}); err != nil {
			return fmt.Errorf("failed to clear VMCP configuration: %w", err)
		}
		if err := req.Update(&vmcp); err != nil {
			return fmt.Errorf("failed to update vMCP configuration hashes: %v", err)
		}

		instance, err := vmcpconfig.FindInstance(req.Context(), req.Storage, vmcp.Namespace, vmcp.Name, req.User.GetUID())
		if err != nil {
			return err
		}
		return req.Write(convertVMCPForInstance(req, vmcp, instance))
	}

	if _, err := req.GatewayClient.DeleteCredential(req.Context(),
		vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name),
		vmcpconfig.ConfigurationCredentialName(),
	); err != nil {
		return fmt.Errorf("failed to delete VMCP configuration: %w", err)
	}
	vmcpconfig.SetStaticConfigurationHashes(&vmcp, map[string]string{})
	if err := req.Update(&vmcp); err != nil {
		return fmt.Errorf("failed to update VMCP configuration hashes: %w", err)
	}
	instance, err := vmcpconfig.FindInstance(req.Context(), req.Storage, vmcp.Namespace, vmcp.Name, req.User.GetUID())
	if err != nil {
		return err
	}
	return req.Write(convertVMCPForInstance(req, vmcp, instance))
}

func (h *VMCPHandler) loadComponentSnapshots(req api.Context, manifest *types.VMCPManifest, ownerID string, existing []types.VMCPComponent, rejectUnconfiguredOAuth bool, blocked map[string]error) error {
	for i := range manifest.Components {
		component := &manifest.Components[i]
		if component.MCPServerCatalogEntryID == "" {
			return types.NewErrBadRequest("component mcpServerCatalogEntryID is required")
		}
		var previous *types.VMCPComponent
		for j := range existing {
			if existing[j].ID == component.ID && existing[j].MCPServerCatalogEntryID == component.MCPServerCatalogEntryID {
				previous = &existing[j]
				break
			}
		}
		var entry v1.MCPServerCatalogEntry
		err := req.Get(&entry, component.MCPServerCatalogEntryID)
		if err != nil && (blocked != nil || previous == nil || !apierrors.IsNotFound(err)) {
			return fmt.Errorf("get component catalog entry %q: %w", component.MCPServerCatalogEntryID, err)
		}
		if err == nil {
			if err := authz.CheckVMCPComponentAccess(req.Context(), req.User, ownerID, &entry, h.acrHelper, req.GatewayClient.UserInfoByID); err != nil {
				return err
			}
			if previous == nil && rejectUnconfiguredOAuth && operations.CatalogEntryRequiresStaticOAuthCredentials(entry) {
				name := entry.Spec.Manifest.Name
				if name == "" {
					name = entry.Name
				}
				return types.NewErrBadRequest("MCP server %q requires administrator OAuth configuration before it can be added to a vMCP", name)
			}
		}
		refresh := previous == nil || blocked != nil
		var effective types.MCPServerCatalogEntryManifest
		if refresh {
			var deployed *types.MCPServerCatalogEntryManifest
			if previous != nil {
				deployed = &previous.CatalogEntry.Manifest
			}
			effective, err = mcpcatalog.ComponentManifest(req.Context(), req.Storage, &entry, deployed)
			if err != nil {
				// Only an invalid assignment blocks a component. A failed check says nothing about the assignment, and
				// blocking would report success with nothing left to retry it, so it fails the request instead.
				if !tunnel.IsInvalidReference(err) {
					return fmt.Errorf("check the tunnel assignment of component %q: %w", entry.Name, err)
				}
				err := types.NewErrBadRequest("component %q tunnel assignment: %v", entry.Name, err)
				if previous == nil || blocked == nil {
					return err
				}
				// Keep the serving snapshot until the destination is approved.
				blocked[component.ID] = err
				continue
			}
		}
		if refresh {
			if err := mcp.ErrHostedRuntimeUnavailable(h.mcpBackend, effective.Runtime); err != nil {
				err := types.NewErrBadRequest("component %q: %v", entry.Name, err)
				if previous == nil || blocked == nil {
					return err
				}
				// Keep the serving snapshot of a component added before the switch to remote-only mode.
				blocked[component.ID] = err
				continue
			}
		}
		if !refresh {
			component.MCPCatalogID = previous.MCPCatalogID
			component.CatalogEntry = previous.CatalogEntry
			component.SourceDigest = previous.SourceDigest
			component.OAuthCredentialID = previous.OAuthCredentialID
			if component.Name == "" {
				component.Name = previous.Name
			}
		} else {
			component.MCPCatalogID = entry.Spec.MCPCatalogName
			component.CatalogEntry = types.MCPServerCatalogEntrySnapshot{
				Manifest:         effective,
				UnsupportedTools: entry.Spec.UnsupportedTools,
			}
			component.SourceDigest = vmcpconfig.SourceDigest(component.CatalogEntry)
			component.OAuthCredentialID = vmcpconfig.StaticOAuthCredentialReference(entry.Spec.Manifest, entry.Name)
			if component.Name == "" {
				component.Name = entry.Spec.Manifest.Name
				if component.Name == "" {
					component.Name = entry.Name
				}
			}
		}
		static := map[string]bool{}
		for _, field := range component.CatalogEntry.Manifest.Config {
			static[field.Key] = field.Static || field.SecretBinding != nil
		}
		component.Configuration = slices.DeleteFunc(component.Configuration, func(policy types.VMCPConfigurationPolicy) bool {
			return static[policy.Key]
		})
		for _, profile := range manifest.Profiles {
			grant, ok := profile.Permissions.AllowedComponents[component.ID]
			if !ok || component.ID == "" {
				continue
			}
			grant.AllowedTools = slices.DeleteFunc(grant.AllowedTools, func(name string) bool {
				return name != "" && manifest.ValidateToolReference(types.VMCPToolReference{ComponentID: component.ID, Name: name}) != nil
			})
			profile.Permissions.AllowedComponents[component.ID] = grant
		}
	}
	return nil
}

// validateConfigurationSecretBindings restricts API-selected Secrets to shared,
// administrator-managed vMCPs and the labeled Secrets exposed by the lookup API.
func (h *VMCPHandler) validateConfigurationSecretBindings(req api.Context, manifest types.VMCPManifest, ownerID string) error {
	for _, component := range manifest.Components {
		var config []types.MCPConfig
		for _, policy := range component.Configuration {
			if policy.SecretBinding == nil {
				continue
			}
			if !req.UserIsAdmin() || ownerID != "" {
				return types.NewErrBadRequest("component %q configuration %q: secretBinding is only allowed on administrator-managed shared vMCPs", component.Name, policy.Key)
			}
			config = append(config, types.MCPConfig{Key: policy.Key, SecretBinding: policy.SecretBinding})
		}
		if len(config) == 0 {
			continue
		}
		if err := mcp.ValidateSecretBindingsVMCP(types.VMCPManifest{Components: []types.VMCPComponent{component}}, h.mcpBackend); err != nil {
			return types.NewErrBadRequest("invalid VMCP secret binding: %v", err)
		}
		unresolved, err := mcp.UnresolvedSecretBindingKeys(req.Context(), req.LocalK8sClient, req.ObotNamespace, config, h.secretBindingAllowedLabel)
		if err != nil {
			return fmt.Errorf("validate component %q secret bindings: %w", component.Name, err)
		}
		if len(unresolved) > 0 {
			return types.NewErrBadRequest("component %q: secretBinding must reference an allowed Kubernetes Secret with a nonempty key value for configuration %v", component.Name, unresolved)
		}
	}
	return nil
}

func (*VMCPHandler) Delete(req api.Context) error {
	vmcpID := req.PathValue("vmcp_id")

	var vMCP v1.VMCP
	if err := req.Get(&vMCP, vmcpID); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}

	if vMCP.Spec.SourceURL != "" {
		return types.NewErrBadRequest("cannot delete vMCP %s synced from a catalog", vmcpID)
	}

	if err := req.Delete(&v1.VMCP{
		Name:      vmcpID,
		Namespace: req.Namespace(),
	}); err != nil {
		return err
	}
	recordProfileSubjectChanges(req, vmcpID, subjectChangeDelete, vMCP.Spec.Manifest.Profiles, nil)
	return nil
}

func vmcpConfiguration(components []types.VMCPComponent, secrets map[string]string, policyType types.VMCPConfigurationPolicyType) types.VMCPConfiguration {
	configuration := types.VMCPConfiguration{Components: map[string]map[string]string{}}
	for _, component := range components {
		for _, policy := range component.Configuration {
			if policy.Policy != policyType {
				continue
			}
			value, ok := secrets[vmcpconfig.ConfigurationKey(component.ID, policy.Key)]
			if !ok {
				continue
			}
			if configuration.Components[component.ID] == nil {
				configuration.Components[component.ID] = make(map[string]string, 1)
			}
			configuration.Components[component.ID][policy.Key] = value
		}
	}
	return configuration
}

func convertVMCP(vmcp v1.VMCP) types.VMCP {
	manifest := vmcp.Spec.Manifest
	manifest.Components = slices.Clone(manifest.Components)
	for i := range manifest.Components {
		component := &manifest.Components[i]
		component.CatalogEntry.Manifest.Config = slices.Clone(component.CatalogEntry.Manifest.Config)
		sensitive := map[string]bool{}
		for i := range component.CatalogEntry.Manifest.Config {
			field := &component.CatalogEntry.Manifest.Config[i]
			sensitive[field.Key] = field.Sensitive
			if field.Sensitive && field.Value != "" {
				field.Value = "******"
			}
		}
		component.Configuration = slices.Clone(component.Configuration)
		for i := range component.Configuration {
			policy := &component.Configuration[i]
			if sensitive[policy.Key] && policy.Value != "" {
				policy.Value = "******"
			}
		}
	}

	componentStatuses := make([]types.VMCPComponentStatus, 0, len(vmcp.Status.Components))
	for _, status := range vmcp.Status.Components {
		componentStatuses = append(componentStatuses, types.VMCPComponentStatus{
			Name:                  status.Name,
			Ready:                 status.Ready,
			Error:                 status.Error,
			SourceMissing:         status.SourceMissing,
			NeedsUpdate:           status.NeedsUpdate,
			TunnelAssignmentError: status.TunnelAssignmentError,
			UpdateTunnelName:      status.UpdateTunnelName,
			ConnectionSnapshot:    status.ConnectionSnapshot,
		})
	}
	return types.VMCP{
		LegacySlug:              vmcp.Spec.LegacySlug,
		SourceURL:               vmcp.Spec.SourceURL,
		Adopted:                 vmcp.Spec.Adopted,
		Metadata:                MetadataFrom(&vmcp),
		VMCPManifest:            manifest,
		UserID:                  vmcp.Spec.UserID,
		CreatorUserID:           vmcp.Spec.CreatorUserID,
		StaticConfigurationHash: vmcp.Spec.StaticConfigurationHash,
		Status: types.VMCPStatus{
			Ready:      vmcp.Status.Ready,
			Components: componentStatuses,
		},
	}
}

// convertVMCPForInstance exposes callback paths from the effective snapshots without
// exposing private legacy configuration. Callers resolve the user's instance first.
func convertVMCPForInstance(req api.Context, vmcp v1.VMCP, instance *v1.VMCPInstance) types.VMCP {
	components := slices.Clone(vmcp.Spec.Manifest.Components)
	if instance != nil {
		components = vmcpconfig.ComponentsForInstance(vmcp, *instance)
	}
	components = vmcpconfig.EnabledComponents(req.User, vmcp, components)
	result := convertVMCP(vmcpForUser(req, vmcp))
	result.Status.SourceMissing = vmcpSourceMissing(vmcp)
	result.LocalhostCallbackPaths = []string{}
	result.ConnectionURLComponents = []string{}
	for _, component := range components {
		remote := component.CatalogEntry.Manifest.RemoteConfig
		if remote == nil {
			continue
		}
		// Same rule ComponentsForInstance uses to require __url, applied to the effective snapshots.
		if remote.FixedURL == "" && remote.Hostname != "" {
			result.ConnectionURLComponents = append(result.ConnectionURLComponents, component.ID)
		}
		if !remote.LocalhostCallbackEnabled {
			continue
		}
		path := remote.LocalhostCallbackPath
		if path == "" {
			path = mcp.DefaultLocalhostCallbackPath
		}
		if !slices.Contains(result.LocalhostCallbackPaths, path) {
			result.LocalhostCallbackPaths = append(result.LocalhostCallbackPaths, path)
		}
	}
	return result
}
