package mcpcatalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/obot-platform/nah/pkg/untriggered"
	"github.com/obot-platform/obot/apiclient/types"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/mcp"
	catalogconfig "github.com/obot-platform/obot/pkg/mcpcatalog"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/obot-platform/obot/pkg/utils"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	// errComponentVersionSkipped indicates that a vMCP component references a catalog entry skipped
	// because the running Obot version is outside its supported range.
	errComponentVersionSkipped = errors.New("component catalog entry is outside the supported Obot version range")
)

// catalogAgentIDs holds the IDs of every agent of the deployment, deleted ones included, read at most once per sync,
// and only when a catalog vMCP names an agent. ids is nil when they could not be read.
type catalogAgentIDs struct {
	ids    map[string]struct{}
	loaded bool
}

// prepareCatalogVMCPs resolves catalog vMCP components. vMCPs that reference an entry in
// versionSkippedRefs are unavailable on this Obot version, like the entry, and are left out
// without reporting a sync error. An existing vMCP left out this way is returned in retained, so
// that it is kept as it is rather than removed, with its servers and configuration. A vMCP whose
// tunnel assignment is invalid is kept the same way, or, when it has no stored object, every vMCP of its
// source is, and it is reported in routeErrors, not syncErrors, so that the source is still treated as complete.
func (h *Handler) prepareCatalogVMCPs(ctx context.Context, c kclient.Client, catalog *v1.MCPCatalog, objs []kclient.Object, versionSkippedRefs map[string]struct{}, removedEntries map[string]struct{}, routeErrors map[string]string) (desired []kclient.Object, retained map[string]struct{}, syncErrors map[string]string, err error) {
	entries := make([]kclient.Object, 0, len(objs))
	vmcps := make([]*v1.VMCP, 0)
	entriesByRef := make(map[string]*v1.MCPServerCatalogEntry)
	for _, obj := range objs {
		if entry, ok := obj.(*v1.MCPServerCatalogEntry); ok {
			entries = append(entries, entry)
			if entry.Spec.Manifest.EntryKey != "" {
				ref := sourceRef(mcp.SourceIDForURL(entry.Spec.SourceURL), entry.Spec.Manifest.EntryKey)
				entriesByRef[ref] = entry
			}
		} else if vmcp, ok := obj.(*v1.VMCP); ok {
			vmcps = append(vmcps, vmcp)
		}
	}
	if len(vmcps) == 0 {
		return objs, nil, nil, nil
	}

	// Assignments stay out of the desired Git entries. Only the vMCP snapshots receive the validated tunnel.
	var savedEntries v1.MCPServerCatalogEntryList
	if err := c.List(ctx, &savedEntries, kclient.InNamespace(catalog.Namespace), kclient.MatchingFields{"spec.mcpCatalogName": catalog.Name}); err != nil {
		return nil, nil, nil, fmt.Errorf("failed to list saved catalog entries: %w", err)
	}
	// A component's assignment is looked up by the source URL and entry key it was saved for, not by object name. In
	// the pass that replaces a renamed entry, the assignment is still on the old object, since sync moves it only after
	// apply creates the replacement. And when Git gives a name to another key, the object with that name still holds
	// the other key's assignment in this pass.
	savedByRef := make(map[string][]*v1.MCPServerCatalogEntry)
	for i := range savedEntries.Items {
		entry := &savedEntries.Items[i]
		if assignment := catalog.CurrentTunnelAssignment(entry); assignment != nil {
			ref := sourceRef(mcp.SourceIDForURL(assignment.SourceURL), assignment.EntryKey)
			savedByRef[ref] = append(savedByRef[ref], entry)
		}
	}

	var existingList v1.VMCPList
	if err := c.List(ctx, &existingList, kclient.InNamespace(catalog.Namespace)); err != nil {
		return nil, nil, nil, fmt.Errorf("failed to list vMCPs: %w", err)
	}
	existingByName := make(map[string]*v1.VMCP, len(existingList.Items))
	for index := range existingList.Items {
		existing := &existingList.Items[index]
		// Older vMCPs predate retained source references. Recover them before
		// renamed catalog entries are removed by this sync.
		if existing.Spec.ComponentCatalogReferences == nil {
			existing.Spec.ComponentCatalogReferences = make(map[string]string)
		}
		for _, component := range existing.Spec.Manifest.Components {
			if existing.Spec.ComponentCatalogReferences[component.ID] != "" || component.MCPServerCatalogEntryID == "" {
				continue
			}
			var entry v1.MCPServerCatalogEntry
			if err := c.Get(ctx, kclient.ObjectKey{Namespace: existing.Namespace, Name: component.MCPServerCatalogEntryID}, &entry); apierrors.IsNotFound(err) {
				continue
			} else if err != nil {
				return nil, nil, nil, fmt.Errorf("failed to recover vMCP component catalog reference: %w", err)
			}
			if entry.Spec.SourceURL != "" && entry.Spec.Manifest.EntryKey != "" {
				existing.Spec.ComponentCatalogReferences[component.ID] = sourceRef(mcp.SourceIDForURL(entry.Spec.SourceURL), entry.Spec.Manifest.EntryKey)
			}
		}

		existingByName[existing.Name] = existing
	}

	// The reserved source resolves stored resource IDs across Obot's catalogs.
	if slices.ContainsFunc(vmcps, func(vmcp *v1.VMCP) bool {
		return slices.ContainsFunc(vmcp.Spec.Manifest.Components, func(component types.VMCPComponent) bool {
			return strings.HasPrefix(component.MCPServerCatalogEntryID, sourceRef(mcp.ObotCatalogSourceID, ""))
		})
	}) {
		var stored v1.MCPServerCatalogEntryList
		if err := c.List(ctx, &stored, kclient.InNamespace(catalog.Namespace)); err != nil {
			return nil, nil, nil, fmt.Errorf("failed to list Obot catalog entries: %w", err)
		}
		deletingEntries := make(map[string]struct{})
		versionSkippedRefs = maps.Clone(versionSkippedRefs)
		for i := range stored.Items {
			entry := &stored.Items[i]
			// A Git entry of this catalog that is outside the supported Obot version range is
			// version-skipped under its obot:: ID too. Check before the exclusions below, which
			// would otherwise report it as missing, including once it has been detached.
			if entry.Spec.MCPCatalogName == catalog.Name && entry.Spec.SourceURL != "" && entry.Spec.Manifest.EntryKey != "" {
				if _, skipped := versionSkippedRefs[sourceRef(mcp.SourceIDForURL(entry.Spec.SourceURL), entry.Spec.Manifest.EntryKey)]; skipped {
					versionSkippedRefs[sourceRef(mcp.ObotCatalogSourceID, entry.Name)] = struct{}{}
					continue
				}
			}
			// Power User workspace entries are personal, and detached entries were removed from
			// their source and only kept for running servers, so Git sources cannot reference them.
			if _, removed := removedEntries[entry.Name]; removed || entry.Spec.PowerUserWorkspaceID != "" || entry.Spec.Detached {
				continue
			}
			// A hosted entry is unavailable in remote-only mode, so vMCPs that reference it are left out the same way.
			if mcp.ErrHostedRuntimeUnavailable(h.mcpBackend, entry.Spec.Manifest.Runtime) != nil {
				versionSkippedRefs[sourceRef(mcp.ObotCatalogSourceID, entry.Name)] = struct{}{}
				continue
			}
			if entry.DeletionTimestamp.IsZero() {
				entriesByRef[sourceRef(mcp.ObotCatalogSourceID, entry.Name)] = entry
			} else {
				deletingEntries[entry.Name] = struct{}{}
			}
		}
		for _, obj := range entries {
			entry := obj.(*v1.MCPServerCatalogEntry)
			ref := sourceRef(mcp.ObotCatalogSourceID, entry.Name)
			if _, deleting := deletingEntries[entry.Name]; !deleting {
				entriesByRef[ref] = entry
			}
		}
	}

	retained = make(map[string]struct{})
	syncErrors = make(map[string]string)
	seenNames := make(map[string]struct{}, len(vmcps))
	heldSources := make(map[string]struct{})
	agentIDs := &catalogAgentIDs{}
	for _, vmcp := range vmcps {
		sourceURL := vmcp.Spec.SourceURL
		existing := existingByName[vmcp.Name]
		if existing != nil {
			adopting := existing.Spec.Adopted != nil && !*existing.Spec.Adopted
			if !catalogOwnsVMCP(existing, catalog.Name) && !adopting {
				addSyncError(syncErrors, sourceURL, fmt.Sprintf("vMCP %q conflicts with an Obot-managed vMCP", vmcp.Spec.Manifest.DisplayName))
				continue
			}
			vmcp.Name = existing.Name
			vmcp.Spec.Adopted = existing.Spec.Adopted
			if adopting {
				vmcp.Spec.Adopted = new(true)
			}
			vmcp.Spec.LegacySlug = existing.Spec.LegacySlug
			vmcp.Spec.CreatorUserID = existing.Spec.CreatorUserID
			vmcp.Spec.UserID = existing.Spec.UserID
		}
		if _, duplicate := seenNames[vmcp.Name]; duplicate {
			addSyncError(syncErrors, sourceURL, fmt.Sprintf("duplicate vMCP identity %q", vmcp.Name))
			continue
		}

		if err := resolveCatalogVMCPComponents(vmcp, existing, sourceURL, entriesByRef, versionSkippedRefs); errors.Is(err, errComponentVersionSkipped) {
			slog.Info("Skipping vMCP that references a catalog entry outside supported Obot version range or hosted in remote-only mode", "vmcp", vmcp.Spec.Manifest.DisplayName, "error", err)
			if existing != nil {
				retained[existing.Name] = struct{}{}
			}
			continue
		} else if err != nil {
			addSyncError(syncErrors, sourceURL, fmt.Sprintf("vMCP %q: %v", vmcp.Spec.Manifest.DisplayName, err))
			continue
		}
		// A profile whose YAML sets no ID gets one derived from the vMCP and profile names, so syncing unchanged YAML
		// keeps every profile's ID, which audit records name it by. Renaming such a profile makes it a new profile.
		vmcpconfig.AssignDerivedProfileIDs(vmcp.Name, &vmcp.Spec.Manifest)
		held, err := applyComponentTunnelAssignments(ctx, c, catalog.Name, vmcp, existing, entriesByRef, savedByRef)
		if err != nil {
			// An unreadable tunnel says nothing about the assignment, so the sync is retried rather than reported.
			if !tunnel.IsInvalidReference(err) {
				return nil, nil, nil, err
			}
			// A component without a serving snapshot to keep cannot be published, so the whole vMCP waits.
			if existing != nil {
				retained[existing.Name] = struct{}{}
			} else {
				// A Git rename gives the vMCP a new name, so it has no stored object to keep, and its old object, under
				// the old name, is not one Git still lists. That old object cannot be told apart from a vMCP removed
				// from the source, so every vMCP of the source is kept this pass.
				heldSources[sourceURL] = struct{}{}
			}
			if routeErrors != nil {
				addSyncError(routeErrors, sourceURL, fmt.Sprintf("vMCP %q: %v", vmcp.Spec.Manifest.DisplayName, err))
			}
			continue
		}
		if held != nil && routeErrors != nil {
			addSyncError(routeErrors, sourceURL, fmt.Sprintf("vMCP %q: %v", vmcp.Spec.Manifest.DisplayName, held))
		}
		if err := vmcp.Spec.Manifest.Validate(); err != nil {
			addSyncError(syncErrors, sourceURL, fmt.Sprintf("vMCP %q: %v", vmcp.Spec.Manifest.DisplayName, err))
			continue
		}
		if unassigned := h.unassignedAgentIDs(ctx, agentIDs, vmcp.Spec.Manifest); len(unassigned) > 0 {
			slog.Warn("Catalog vMCP names agent IDs that no agent has yet; each grants the agent that gets its ID once one is created",
				"vmcp", vmcp.Spec.Manifest.DisplayName, "source", sourceURL, "agentIDs", unassigned)
		}
		if err := mcp.ValidateSecretBindingsVMCP(vmcp.Spec.Manifest, h.mcpBackend); err != nil {
			addSyncError(syncErrors, sourceURL, fmt.Sprintf("vMCP %q: %v", vmcp.Spec.Manifest.DisplayName, err))
			continue
		}

		var previousConfiguration map[string]string
		if existing != nil {
			credential, err := h.gatewayClient.RevealCredential(ctx,
				[]string{vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name)},
				vmcpconfig.StaticConfigurationCredentialName(existing),
			)
			if err != nil {
				if _, notFound := errors.AsType[gclient.CredentialNotFoundError](err); !notFound {
					addSyncError(syncErrors, sourceURL, fmt.Sprintf("failed to read vMCP %q configuration: %v", vmcp.Name, err))
					continue
				}
			}
			previousConfiguration = credential.Secrets
		}

		staticConfiguration := vmcpconfig.ExtractStaticConfiguration(&vmcp.Spec.Manifest, previousConfiguration)
		if err := validateCatalogVMCPStaticConfiguration(vmcp.Spec.Manifest, staticConfiguration); err != nil {
			addSyncError(syncErrors, sourceURL, fmt.Sprintf("vMCP %q: %v", vmcp.Spec.Manifest.DisplayName, err))
			continue
		}
		vmcpconfig.VersionStaticConfiguration(vmcp, staticConfiguration)
		if err := h.gatewayClient.UpsertCredential(ctx, gatewaytypes.Credential{
			Context: vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name),
			Name:    vmcpconfig.StaticConfigurationCredentialName(vmcp),
			Secrets: staticConfiguration,
		}); err != nil {
			addSyncError(syncErrors, sourceURL, fmt.Sprintf("failed to store vMCP %q configuration: %v", vmcp.Name, err))
			continue
		}
		// Reported here, so the vMCP stays as last deployed, rather than only when a connection's URL is refused.
		if err := h.checkCatalogVMCPComponentURLs(ctx, vmcp); err != nil {
			addSyncError(syncErrors, sourceURL, fmt.Sprintf("vMCP %q: %v", vmcp.Spec.Manifest.DisplayName, err))
			if err := h.deleteRefusedStaticConfiguration(ctx, c, vmcp); err != nil {
				addSyncError(syncErrors, sourceURL, fmt.Sprintf("failed to delete refused vMCP %q configuration: %v", vmcp.Name, err))
			}
			continue
		}

		seenNames[vmcp.Name] = struct{}{}
		entries = append(entries, vmcp)
	}
	for _, existing := range existingByName {
		if _, held := heldSources[existing.Spec.SourceURL]; held && catalogOwnsVMCP(existing, catalog.Name) {
			retained[existing.Name] = struct{}{}
		}
	}
	return entries, retained, syncErrors, nil
}

// applyComponentTunnelAssignments projects each component's current tunnel assignment onto its snapshot. A component
// whose assignment is invalid keeps the snapshot it serves in existing, so the rest of the vMCP's Git definition, such
// as a profile or access change, is still applied; those errors are returned as held. A component with no snapshot to
// keep, such as a new one, fails the whole vMCP with the returned error.
func applyComponentTunnelAssignments(ctx context.Context, client kclient.Client, catalogName string, vmcp, existing *v1.VMCP, desired map[string]*v1.MCPServerCatalogEntry, savedByRef map[string][]*v1.MCPServerCatalogEntry) (held, err error) {
	var heldErrs []error
	for i := range vmcp.Spec.Manifest.Components {
		component := &vmcp.Spec.Manifest.Components[i]
		ref := vmcp.Spec.ComponentCatalogReferences[component.ID]
		entry := desired[ref]
		var manifest types.MCPServerCatalogEntryManifest
		if entry != nil && entry.Spec.MCPCatalogName != catalogName {
			// A component can name an entry of another catalog by its stored ID (obot::<name>). Its assignments are not
			// in savedByRef, so the assignment is found the way it is for a vMCP managed in Obot.
			var deployed *types.MCPServerCatalogEntryManifest
			if previous := servingComponent(existing, component); previous != nil {
				deployed = &previous.CatalogEntry.Manifest
			}
			manifest, err = catalogconfig.ComponentManifest(ctx, client, entry, deployed)
		} else {
			// A component can also name a Git entry of this catalog by its stored ID. Its assignment is still saved for
			// the entry's source URL and key.
			lookup := ref
			if entry != nil && strings.HasPrefix(ref, sourceRef(mcp.ObotCatalogSourceID, "")) && entry.Spec.SourceURL != "" && entry.Spec.Manifest.EntryKey != "" {
				lookup = sourceRef(mcp.SourceIDForURL(entry.Spec.SourceURL), entry.Spec.Manifest.EntryKey)
			}
			// Two objects hold an assignment for the same key only while a rename is pending and an administrator saved
			// one on the replacement, which the API resolves to, so the replacement's is used. EffectiveManifest still
			// checks the assignment against this entry's source URL and key, and approves only its expected URL.
			var current *v1.MCPServerCatalogEntry
			for _, holder := range savedByRef[lookup] {
				if len(savedByRef[lookup]) == 1 || holder.Name == component.MCPServerCatalogEntryID {
					current = holder
				}
			}
			if current == nil {
				continue
			}
			manifest, err = catalogconfig.EffectiveManifest(ctx, client, entry, current)
		}
		if err != nil {
			err = fmt.Errorf("component %q tunnel assignment: %w", component.Name, err)
			previous := servingComponent(existing, component)
			if previous == nil || !tunnel.IsInvalidReference(err) {
				return nil, err
			}
			// Keep the serving snapshot, and the fields derived from it, until the destination is approved.
			component.MCPCatalogID = previous.MCPCatalogID
			component.CatalogEntry = previous.CatalogEntry
			component.SourceDigest = previous.SourceDigest
			component.OAuthCredentialID = previous.OAuthCredentialID
			heldErrs = append(heldErrs, err)
			continue
		}
		component.CatalogEntry.Manifest = manifest
		component.SourceDigest = vmcpconfig.SourceDigest(component.CatalogEntry)
	}
	return errors.Join(heldErrs...), nil
}

// servingComponent returns the component of existing that serves component: the same component ID from the same
// catalog entry. It returns nil when there is none.
func servingComponent(existing *v1.VMCP, component *types.VMCPComponent) *types.VMCPComponent {
	if existing == nil {
		return nil
	}
	for i := range existing.Spec.Manifest.Components {
		previous := &existing.Spec.Manifest.Components[i]
		if previous.ID == component.ID && previous.MCPServerCatalogEntryID == component.MCPServerCatalogEntryID {
			return previous
		}
	}
	return nil
}

// deleteRefusedStaticConfiguration deletes the static configuration revision a sync stored for a vMCP it refused, since
// nothing publishes it, unless the deployed vMCP already uses it. The vMCP is read from storage, because the cache can
// still hold it at an older revision after the last sync published this one. A failed delete is retried only by a later
// sync that refuses the same values; otherwise the vMCP's next published revision supersedes it.
func (h *Handler) deleteRefusedStaticConfiguration(ctx context.Context, c kclient.Client, vmcp *v1.VMCP) error {
	name := vmcpconfig.StaticConfigurationCredentialName(vmcp)
	var deployed v1.VMCP
	if err := c.Get(ctx, kclient.ObjectKeyFromObject(vmcp), untriggered.UncachedGet(&deployed)); err == nil {
		if vmcpconfig.StaticConfigurationCredentialName(&deployed) == name {
			return nil
		}
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	_, err := h.gatewayClient.DeleteCredential(ctx, vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name), name)
	return err
}

// checkCatalogVMCPComponentURLs refuses fixed values that its components' URLs refuse, such as a value that moves the
// host an obot:: referenced entry's URL template pins. It reads the static configuration the sync just stored.
func (h *Handler) checkCatalogVMCPComponentURLs(ctx context.Context, vmcp *v1.VMCP) error {
	targets := mcp.NewComponentTargets(h.gatewayClient)
	var errs []error
	for _, component := range vmcp.Spec.Manifest.Components {
		_, refused, err := vmcpconfig.ResolveComponentTarget(ctx, targets, *vmcp, component)
		if err != nil {
			return fmt.Errorf("resolve the URL of component %q: %w", component.Name, err)
		}
		if httpErr, ok := errors.AsType[*types.ErrHTTP](refused); ok {
			errs = append(errs, errors.New(httpErr.Message))
		}
	}
	return errors.Join(errs...)
}

// validateCatalogVMCPStaticConfiguration rejects required fixed configuration
// without a value. Catalog synced vMCPs cannot be configured through the API,
// so a missing value would otherwise leave the vMCP unusable.
func validateCatalogVMCPStaticConfiguration(manifest types.VMCPManifest, staticConfiguration map[string]string) error {
	var errs []error
	for _, component := range manifest.Components {
		for _, key := range vmcpconfig.MissingRequiredConfiguration(component, staticConfiguration, false) {
			if _, configurationKey, ok := vmcpconfig.ParseConfigurationKey(key); ok {
				key = configurationKey
			}
			errs = append(errs, fmt.Errorf("component %q required configuration %q must set a fixed value or secretBinding", component.Name, key))
		}
	}
	return errors.Join(errs...)
}

func resolveCatalogVMCPComponents(vmcp *v1.VMCP, existing *v1.VMCP, sourceURL string, entriesByRef map[string]*v1.MCPServerCatalogEntry, versionSkippedRefs map[string]struct{}) error {
	sourceID := mcp.SourceIDForURL(sourceURL)
	vmcp.Spec.ComponentCatalogReferences = make(map[string]string)
	// A version skip is reported only once every other component resolves, so it cannot hide a
	// real resolution error that blocks pruning, such as a component whose source was removed.
	var versionSkipped error
	for index := range vmcp.Spec.Manifest.Components {
		component := &vmcp.Spec.Manifest.Components[index]
		refSourceID, entryKey, _, valid := parseSourceRef(sourceID, component.MCPServerCatalogEntryID)
		if !valid {
			return fmt.Errorf("invalid component catalog entry reference %q", component.MCPServerCatalogEntryID)
		}
		reference := sourceRef(refSourceID, entryKey)
		entry := entriesByRef[reference]
		if entry == nil {
			if _, skipped := versionSkippedRefs[reference]; skipped {
				versionSkipped = fmt.Errorf("component %q: %w", component.MCPServerCatalogEntryID, errComponentVersionSkipped)
				continue
			}
			return fmt.Errorf("component catalog entry %q was not found", component.MCPServerCatalogEntryID)
		}

		component.MCPServerCatalogEntryID = entry.Name
		component.MCPCatalogID = entry.Spec.MCPCatalogName
		component.CatalogEntry = types.MCPServerCatalogEntrySnapshot{
			Manifest:         entry.Spec.Manifest,
			UnsupportedTools: entry.Spec.UnsupportedTools,
		}
		component.SourceDigest = vmcpconfig.SourceDigest(component.CatalogEntry)
		component.OAuthCredentialID = vmcpconfig.StaticOAuthCredentialReference(entry.Spec.Manifest, entry.Name)
		if component.Name == "" {
			component.Name = entry.Spec.Manifest.Name
		}
		// Prefer an explicit stable ID; otherwise match the referenced entry.
		// Retain migrated single-user runtimes so sync does not replace their OAuth identities.
		var (
			matches       []types.VMCPComponent
			named         *types.VMCPComponent
			explicitMatch bool
		)
		for _, previous := range existingComponents(existing) {
			if component.ID != "" && previous.ID == component.ID {
				component.ForceSingleUser = component.ForceSingleUser || previous.ForceSingleUser
				explicitMatch = true
				break
			}
			previousReference := existing.Spec.ComponentCatalogReferences[previous.ID]
			if previousReference != "" && previousReference != reference || previousReference == "" && previous.MCPServerCatalogEntryID != component.MCPServerCatalogEntryID {
				continue
			}
			matches = append(matches, previous)
			if previous.Name == component.Name {
				named = &previous
			}
		}

		if explicitMatch {
			vmcp.Spec.ComponentCatalogReferences[component.ID] = reference
			continue
		}

		if named != nil {
			if component.ID != "" && component.ID != named.ID {
				return fmt.Errorf("component %q cannot change ID", component.Name)
			}
			component.ID = named.ID
			component.ForceSingleUser = component.ForceSingleUser || named.ForceSingleUser
		} else if component.ID == "" {
			switch len(matches) {
			case 0:
				component.ID = utils.Digest([]string{reference, component.Name})[:32]
			case 1:
				component.ID = matches[0].ID
				component.ForceSingleUser = component.ForceSingleUser || matches[0].ForceSingleUser
			default:
				return fmt.Errorf("component %q matches multiple existing components; specify an id", component.Name)
			}
		}
		vmcp.Spec.ComponentCatalogReferences[component.ID] = reference
	}
	return versionSkipped
}

func existingComponents(vmcp *v1.VMCP) []types.VMCPComponent {
	if vmcp == nil {
		return nil
	}
	return vmcp.Spec.Manifest.Components
}

func catalogOwnsVMCP(vmcp *v1.VMCP, catalogName string) bool {
	for _, owner := range vmcp.OwnerReferences {
		if owner.APIVersion == v1.SchemeGroupVersion.String() && owner.Kind == "MCPCatalog" && owner.Name == catalogName {
			return true
		}
	}
	return false
}

// reconcileRemovedVMCPs deletes the catalog's vMCPs that are neither desired nor retained.
func reconcileRemovedVMCPs(ctx context.Context, c kclient.Client, catalog *v1.MCPCatalog, desired []kclient.Object, retained map[string]struct{}) error {
	desiredNames := make(map[string]struct{})
	for _, obj := range desired {
		if vmcp, ok := obj.(*v1.VMCP); ok {
			desiredNames[vmcp.Name] = struct{}{}
		}
	}

	var existing v1.VMCPList
	if err := c.List(ctx, &existing, kclient.InNamespace(catalog.Namespace)); err != nil {
		return fmt.Errorf("failed to list catalog vMCPs: %w", err)
	}
	for index := range existing.Items {
		vmcp := &existing.Items[index]
		if !catalogOwnsVMCP(vmcp, catalog.Name) {
			continue
		}
		if _, wanted := desiredNames[vmcp.Name]; wanted {
			continue
		}
		if _, kept := retained[vmcp.Name]; kept {
			continue
		}
		if err := c.Delete(ctx, vmcp); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to delete removed catalog vMCP %q: %w", vmcp.Name, err)
		}
	}
	return nil
}

// unassignedAgentIDs returns the agent IDs that profiles of manifest name and no agent of this deployment, deleted or
// not, has yet. Agent IDs are assigned in order and never reused, so such an ID grants whichever agent gets it next,
// unlike a deleted agent's, which grants nobody. It returns none when the agents can't be read: this only informs.
func (h *Handler) unassignedAgentIDs(ctx context.Context, known *catalogAgentIDs, manifest types.VMCPManifest) []string {
	var unassigned []string
	for _, profile := range manifest.Profiles {
		for _, subject := range profile.Subjects {
			if subject.Type != types.SubjectTypeAgent || slices.Contains(unassigned, subject.ID) {
				continue
			}
			if !known.loaded {
				known.loaded = true
				if h.gatewayClient == nil {
					return nil
				}
				agents, err := h.gatewayClient.ListAgents(ctx, true)
				if err != nil {
					slog.Warn("Failed to list agents to check the agents catalog vMCPs name", "error", err)
					return nil
				}
				known.ids = make(map[string]struct{}, len(agents))
				for _, agent := range agents {
					known.ids[strconv.FormatUint(uint64(agent.ID), 10)] = struct{}{}
				}
			}
			// The agents could not be read.
			if known.ids == nil {
				return nil
			}
			if _, ok := known.ids[subject.ID]; !ok {
				unassigned = append(unassigned, subject.ID)
			}
		}
	}
	return unassigned
}
