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

	"github.com/obot-platform/obot/apiclient/types"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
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

// configurationStorageError is a failure to read or store a vMCP's configuration, not a problem
// with its definition, so keeping deployed snapshots would not help.
type configurationStorageError struct{ error }

// gitAccessOptions says how gitAccessOnDeployed reads Git's vMCP and what it changes.
type gitAccessOptions struct {
	// resolved is whether Git's vMCP was resolved: its components name entries by object, and it
	// records their catalog references.
	resolved bool
	// profilesOnly keeps the deployed components, tool flags included, so the vMCP keeps its servers.
	profilesOnly bool
}

// catalogAgentIDs holds the IDs of every agent of the deployment, deleted ones included, read at most once per sync,
// and only when a catalog vMCP names an agent. ids is nil when they could not be read.
type catalogAgentIDs struct {
	ids    map[string]struct{}
	loaded bool
}

func (e configurationStorageError) Unwrap() error { return e.error }

// prepareCatalogVMCPs resolves catalog vMCP components. A component whose entry cannot be resolved
// keeps its deployed snapshot, and the rest of its vMCP's Git definition applies; an entry in
// versionSkippedRefs is unavailable on this Obot version and is not reported as a sync error. A vMCP
// that cannot be updated, or that keeps a deployed snapshot, is returned in retained: a failed one
// keeps its servers, configuration and snapshots rather than being removed, and removed entries its
// components reference are detached rather than deleted, so it keeps serving.
func (h *Handler) prepareCatalogVMCPs(ctx context.Context, c kclient.Client, catalog *v1.MCPCatalog, objs []kclient.Object, versionSkippedRefs map[string]struct{}, incompleteSources map[string]string, removedEntries map[string]struct{}) (desired []kclient.Object, retained map[string]struct{}, syncErrors map[string]string, err error) {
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

		seenNames[vmcp.Name] = struct{}{}
		vmcpconfig.AssignDerivedProfileIDs(vmcp.Name, &vmcp.Spec.Manifest)
		// Resolution and validation rewrite vmcp; a refused update still applies Git's access.
		git := vmcp.DeepCopy()
		_, incomplete := incompleteSources[sourceURL]
		var (
			kept map[string]error
			err  error
		)
		if incomplete && slices.ContainsFunc(existingComponents(existing), func(old types.VMCPComponent) bool {
			return !slices.ContainsFunc(vmcp.Spec.Manifest.Components, func(next types.VMCPComponent) bool { return next.ID == old.ID })
		}) {
			err = errors.New("component removal requires a complete source read")
		} else {
			kept, err = resolveCatalogVMCPComponents(vmcp, existing, sourceURL, entriesByRef, versionSkippedRefs)
		}
		if err == nil {
			var reverted map[string]error
			vmcp, reverted, err = h.validateWithSnapshotFallback(ctx, vmcp, existing, agentIDs)
			kept = mergeKept(kept, reverted)
		}
		if err != nil {
			if errors.Is(err, errComponentVersionSkipped) {
				slog.Info("Skipping vMCP that references a catalog entry outside supported Obot version range", "vmcp", vmcp.Spec.Manifest.DisplayName, "error", err)
			} else {
				addSyncError(syncErrors, sourceURL, fmt.Sprintf("vMCP %q: %v", vmcp.Spec.Manifest.DisplayName, err))
			}
			if existing != nil {
				retained[existing.Name] = struct{}{}
				refused, accessErr := gitAccessOnDeployed(existing, git, catalog.Name, gitAccessOptions{})
				if accessErr != nil {
					addSyncError(syncErrors, sourceURL, fmt.Sprintf("vMCP %q: access changes from Git were not applied: %v", vmcp.Spec.Manifest.DisplayName, accessErr))
					refused = refusedCatalogVMCP(existing, catalog.Name, err)
				} else if refused != nil {
					refused.Spec.ComponentUpdateErrors = map[string]string{"": err.Error()}
				}
				if refused != nil {
					entries = append(entries, refused)
				}
			}
			continue
		}

		vmcp.Spec.ComponentUpdateErrors = nil
		// Components reverted by one failed validation share its error; report it once.
		reported := make(map[string]struct{}, len(kept))
		for _, id := range slices.Sorted(maps.Keys(kept)) {
			reason := kept[id]
			if vmcp.Spec.ComponentUpdateErrors == nil {
				vmcp.Spec.ComponentUpdateErrors = make(map[string]string, len(kept))
			}
			vmcp.Spec.ComponentUpdateErrors[id] = reason.Error()
			if errors.Is(reason, errComponentVersionSkipped) {
				slog.Info("Keeping the deployed snapshot of a vMCP component whose catalog entry is outside supported Obot version range", "vmcp", vmcp.Spec.Manifest.DisplayName, "error", reason)
			} else if _, ok := reported[reason.Error()]; !ok {
				reported[reason.Error()] = struct{}{}
				addSyncError(syncErrors, sourceURL, fmt.Sprintf("vMCP %q kept the deployed version of a component, without Git's changes to it other than tool access: %v", vmcp.Spec.Manifest.DisplayName, reason))
			}
		}
		if len(kept) > 0 {
			retained[vmcp.Name] = struct{}{}
		}
		entries = append(entries, vmcp)
	}
	return entries, retained, syncErrors, nil
}

// validateWithSnapshotFallback validates and stores vmcp. If that fails, it retries once with the
// changed components on their deployed snapshots, so an entry edit, such as a new required
// configuration, does not hold back Git's other changes. It returns the vMCP to apply, and the
// first error in kept, by reverted component ID, when the retry succeeded.
func (h *Handler) validateWithSnapshotFallback(ctx context.Context, vmcp, existing *v1.VMCP, agentIDs *catalogAgentIDs) (applied *v1.VMCP, kept map[string]error, err error) {
	// Validation rewrites the manifest, so keep the resolved one for a retry. The retry changes
	// this copy in place.
	resolved := vmcp.DeepCopy()
	err = h.validateAndStoreCatalogVMCP(ctx, vmcp, existing, agentIDs)
	if err == nil {
		return vmcp, nil, nil
	}
	if _, storage := errors.AsType[configurationStorageError](err); storage {
		return vmcp, nil, err
	}
	fallback, reverted := deployedSnapshotFallback(resolved, existing)
	if fallback == nil {
		return vmcp, nil, err
	}
	if retryErr := h.validateAndStoreCatalogVMCP(ctx, fallback, existing, agentIDs); retryErr != nil {
		return vmcp, nil, fmt.Errorf("%w; with deployed component snapshots: %w", err, retryErr)
	}
	kept = make(map[string]error, len(reverted))
	for _, id := range reverted {
		kept[id] = err
	}
	return fallback, kept, nil
}

// refusedCatalogVMCP returns the deployed vMCP with only its update errors replaced by why this
// sync refused it, so the vMCP does not keep showing a reason that no longer holds. It returns nil
// for a vMCP the catalog does not manage yet, such as an orphan awaiting adoption.
func refusedCatalogVMCP(existing *v1.VMCP, catalogName string, refusal error) *v1.VMCP {
	if !catalogOwnsVMCP(existing, catalogName) || existing.Spec.Adopted != nil && !*existing.Spec.Adopted {
		return nil
	}
	refused := existing.DeepCopy()
	refused.Spec.ComponentUpdateErrors = map[string]string{"": refusal.Error()}
	return refused
}

// mergeKept adds more kept reasons to kept, allocating it when needed.
func mergeKept(kept, more map[string]error) map[string]error {
	if len(more) == 0 {
		return kept
	}
	if kept == nil {
		kept = make(map[string]error, len(more))
	}
	maps.Copy(kept, more)
	return kept
}

func (h *Handler) validateAndStoreCatalogVMCP(ctx context.Context, vmcp, existing *v1.VMCP, agentIDs *catalogAgentIDs) error {
	if err := vmcp.Spec.Manifest.Validate(); err != nil {
		return err
	}
	if unassigned := h.unassignedAgentIDs(ctx, agentIDs, vmcp.Spec.Manifest); len(unassigned) > 0 {
		slog.Warn("Catalog vMCP names agent IDs that no agent has yet; each grants the agent that gets its ID once one is created",
			"vmcp", vmcp.Spec.Manifest.DisplayName, "source", vmcp.Spec.SourceURL, "agentIDs", unassigned)
	}
	if err := mcp.ValidateSecretBindingsVMCP(vmcp.Spec.Manifest, h.mcpBackend); err != nil {
		return err
	}

	var previousConfiguration map[string]string
	if existing != nil {
		credential, err := h.gatewayClient.RevealCredential(ctx,
			[]string{vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name)},
			vmcpconfig.StaticConfigurationCredentialName(existing),
		)
		if err != nil {
			if _, notFound := errors.AsType[gclient.CredentialNotFoundError](err); !notFound {
				return configurationStorageError{fmt.Errorf("failed to read configuration: %w", err)}
			}
		}
		previousConfiguration = credential.Secrets
		// A removal can publish while keeping the previous credential revision.
		// A subsequent edit must not revive fixed values for a removed component.
		for key := range previousConfiguration {
			id, _, ok := vmcpconfig.ParseConfigurationKey(key)
			if ok && !slices.ContainsFunc(existing.Spec.Manifest.Components, func(component types.VMCPComponent) bool {
				return component.ID == id
			}) {
				delete(previousConfiguration, key)
			}
		}
	}

	staticConfiguration := vmcpconfig.ExtractStaticConfiguration(&vmcp.Spec.Manifest, previousConfiguration)
	if err := validateCatalogVMCPStaticConfiguration(vmcp.Spec.Manifest, staticConfiguration); err != nil {
		return err
	}
	vmcpconfig.VersionStaticConfiguration(vmcp, staticConfiguration)
	if err := h.gatewayClient.UpsertCredential(ctx, gatewaytypes.Credential{
		Context: vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name),
		Name:    vmcpconfig.StaticConfigurationCredentialName(vmcp),
		Secrets: staticConfiguration,
	}); err != nil {
		return configurationStorageError{fmt.Errorf("failed to store configuration: %w", err)}
	}
	return nil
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

// resolveCatalogVMCPComponents snapshots each component's catalog entry. A component whose entry
// cannot be resolved keeps its deployed snapshot when deployedComponent finds one, and the reason
// is returned in kept by component ID; a version-skip reason wraps errComponentVersionSkipped. Otherwise the
// component fails the whole vMCP.
func resolveCatalogVMCPComponents(vmcp *v1.VMCP, existing *v1.VMCP, sourceURL string, entriesByRef map[string]*v1.MCPServerCatalogEntry, versionSkippedRefs map[string]struct{}) (kept map[string]error, err error) {
	sourceID := mcp.SourceIDForURL(sourceURL)
	vmcp.Spec.ComponentCatalogReferences = make(map[string]string)
	// A version skip is reported only once every other component resolves, so it cannot hide a
	// real resolution error that blocks pruning, such as a component whose source was removed.
	var versionSkipped error
	for index := range vmcp.Spec.Manifest.Components {
		component := &vmcp.Spec.Manifest.Components[index]
		refSourceID, entryKey, _, valid := parseSourceRef(sourceID, component.MCPServerCatalogEntryID)
		if !valid {
			return nil, fmt.Errorf("invalid component catalog entry reference %q", component.MCPServerCatalogEntryID)
		}
		reference := sourceRef(refSourceID, entryKey)
		entry := entriesByRef[reference]
		if entry == nil {
			reason := fmt.Errorf("component catalog entry %q was not found", component.MCPServerCatalogEntryID)
			if _, skipped := versionSkippedRefs[reference]; skipped {
				reason = fmt.Errorf("component %q: %w", component.MCPServerCatalogEntryID, errComponentVersionSkipped)
			}
			if deployed, ok := deployedComponent(existing, component.ID, reference); ok {
				*component = withGitToolFlags(deployed, *component)
				vmcp.Spec.ComponentCatalogReferences[component.ID] = reference
				kept = mergeKept(kept, map[string]error{component.ID: reason})
				continue
			}
			if errors.Is(reason, errComponentVersionSkipped) {
				versionSkipped = reason
				continue
			}
			return nil, reason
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
				return nil, fmt.Errorf("component %q cannot change ID", component.Name)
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
				return nil, fmt.Errorf("component %q matches multiple existing components; specify an id", component.Name)
			}
		}
		vmcp.Spec.ComponentCatalogReferences[component.ID] = reference
	}
	if versionSkipped != nil {
		// The skip leaves the vMCP out, so report a kept component's real error instead: it must
		// still block pruning of the entry that component's deployed snapshot uses.
		for _, id := range slices.Sorted(maps.Keys(kept)) {
			if reason := kept[id]; !errors.Is(reason, errComponentVersionSkipped) {
				return nil, reason
			}
		}
	}
	return kept, versionSkipped
}

// deployedSnapshotFallback replaces vmcp's components that have a changed snapshot with their
// deployed ones, in place, and returns vmcp and the IDs it replaced, or nil when no component
// qualifies. NeedsUpdate also accepts the legacy digest forms of an unchanged snapshot.
func deployedSnapshotFallback(vmcp, existing *v1.VMCP) (fallback *v1.VMCP, reverted []string) {
	for index, component := range vmcp.Spec.Manifest.Components {
		deployed, ok := deployedComponent(existing, component.ID, vmcp.Spec.ComponentCatalogReferences[component.ID])
		if ok && vmcpconfig.NeedsUpdate(deployed, component.CatalogEntry) {
			vmcp.Spec.Manifest.Components[index] = withGitToolFlags(deployed, component)
			reverted = append(reverted, component.ID)
		}
	}
	if len(reverted) == 0 {
		return nil, nil
	}
	return vmcp, reverted
}

// withGitToolFlags returns the deployed component with the tool access Git defines for it, so a tool
// Git disables does not stay available while the component keeps its deployed form. Snapshots do
// not record their tools, so a deployed component that enables every tool takes Git's overrides,
// which can only restrict it, and one that lists its tools takes Git's flags for those tools and
// ignores the rest.
func withGitToolFlags(deployed, git types.VMCPComponent) types.VMCPComponent {
	if len(deployed.ToolOverrides) == 0 {
		if len(git.ToolOverrides) == 0 {
			return deployed
		}
		// Only tool access is taken from Git; its tool names and descriptions are not.
		deployed.ToolOverrides = make([]types.ToolOverride, 0, len(git.ToolOverrides))
		for _, tool := range git.ToolOverrides {
			deployed.ToolOverrides = append(deployed.ToolOverrides, types.ToolOverride{Name: tool.Name, Enabled: tool.Enabled})
		}
		return deployed
	}
	deployed.ToolOverrides = slices.Clone(deployed.ToolOverrides)
	for i := range deployed.ToolOverrides {
		tool := &deployed.ToolOverrides[i]
		// Without overrides Git enables every tool; with them, a tool it leaves out is disabled.
		tool.Enabled = len(git.ToolOverrides) == 0 || slices.ContainsFunc(git.ToolOverrides, func(next types.ToolOverride) bool {
			return next.Name == tool.Name && next.Enabled
		})
	}
	return deployed
}

// gitAccessOnDeployed returns the deployed vMCP with the access Git defines: Git's profiles and
// tool flags, limited to the deployed components Git still defines with the same catalog
// reference. Access changes in Git, revocations included, then apply even when the rest of the
// update is refused. Git's grants never reach a deployed component Git removed or points at another
// entry, and grants of tools the deployed form does not enable grant nothing. It returns nil for a
// vMCP the catalog does not manage yet, such as an orphan awaiting adoption, and an error when
// Git's access does not validate against the deployed components.
func gitAccessOnDeployed(existing, git *v1.VMCP, catalogName string, options gitAccessOptions) (*v1.VMCP, error) {
	if !catalogOwnsVMCP(existing, catalogName) || existing.Spec.Adopted != nil && !*existing.Spec.Adopted {
		return nil, nil
	}
	updated := existing.DeepCopy()
	manifest := &updated.Spec.Manifest
	sourceID := mcp.SourceIDForURL(git.Spec.SourceURL)
	// Git's access applies only to the deployed components Git still defines with the same ID and
	// catalog reference.
	sameComponent := func(deployed, next types.VMCPComponent) bool {
		if next.ID != deployed.ID {
			return false
		}
		deployedReference := existing.Spec.ComponentCatalogReferences[deployed.ID]
		if !options.resolved {
			// A vMCP read from Git names its entries by key.
			refSourceID, entryKey, _, valid := parseSourceRef(sourceID, next.MCPServerCatalogEntryID)
			return valid && deployedReference == sourceRef(refSourceID, entryKey)
		}
		if deployedReference == "" {
			// A component with no stored reference, such as one stored before catalog references,
			// matches as resolution does: by the entry it snapshots.
			return next.MCPServerCatalogEntryID == deployed.MCPServerCatalogEntryID
		}
		return deployedReference == git.Spec.ComponentCatalogReferences[next.ID]
	}
	matched := make(map[string]struct{}, len(manifest.Components))
	for index, component := range manifest.Components {
		for _, next := range git.Spec.Manifest.Components {
			if sameComponent(component, next) {
				if !options.profilesOnly {
					manifest.Components[index] = withGitToolFlags(component, next)
				}
				matched[component.ID] = struct{}{}
			}
		}
	}
	manifest.Profiles = git.DeepCopy().Spec.Manifest.Profiles
	for index := range manifest.Profiles {
		permissions := &manifest.Profiles[index].Permissions
		if permissions.AllowAllComponents && len(matched) < len(manifest.Components) {
			permissions.AllowAllComponents = false
			permissions.AllowedComponents = make(map[string]types.VMCPComponentSet, len(matched))
			for id := range matched {
				permissions.AllowedComponents[id] = types.VMCPComponentSet{}
			}
		}
		for id, grant := range permissions.AllowedComponents {
			if _, ok := matched[id]; !ok {
				delete(permissions.AllowedComponents, id)
				continue
			}
			if grant.AllowedTools != nil {
				// A non-nil empty list grants no tools, so dropping unknown tools fails closed.
				grant.AllowedTools = slices.DeleteFunc(slices.Clone(grant.AllowedTools), func(tool string) bool {
					return manifest.ValidateToolReference(types.VMCPToolReference{ComponentID: id, Name: tool}) != nil
				})
				permissions.AllowedComponents[id] = grant
			}
		}
	}
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	return updated, nil
}

// deployedComponent returns the deployed component a failed component can fall back to. Only a
// component with the same ID and catalog reference qualifies: the snapshot of a different entry
// would serve that entry under permissions written for another.
func deployedComponent(existing *v1.VMCP, id, reference string) (types.VMCPComponent, bool) {
	if existing == nil || id == "" || existing.Spec.ComponentCatalogReferences[id] != reference {
		return types.VMCPComponent{}, false
	}
	for _, component := range existing.Spec.Manifest.Components {
		if component.ID == id {
			return component, true
		}
	}
	return types.VMCPComponent{}, false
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
func reconcileRemovedVMCPs(ctx context.Context, c kclient.Client, catalog *v1.MCPCatalog, desired []kclient.Object, retained map[string]struct{}, incompleteSources map[string]string) error {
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
	configuredSources := make(map[string]struct{}, len(catalog.Spec.SourceURLs))
	for _, sourceURL := range catalog.Spec.SourceURLs {
		configuredSources[mcp.SourceIDForURL(sourceURL)] = struct{}{}
	}
	// Compare by source ID: a vMCP keeps the URL spelling it was stored with, which can differ
	// from the configured spelling of the same source (for example, a trailing slash).
	incompleteIDs := make(map[string]struct{}, len(incompleteSources))
	for sourceURL := range incompleteSources {
		incompleteIDs[mcp.SourceIDForURL(sourceURL)] = struct{}{}
	}
	for index := range existing.Items {
		vmcp := &existing.Items[index]
		if _, incomplete := incompleteIDs[mcp.SourceIDForURL(vmcp.Spec.SourceURL)]; incomplete || !catalogOwnsVMCP(vmcp, catalog.Name) {
			continue
		}
		// A renamed source that failed to read may still supply vMCPs stored under its old URL.
		if _, configured := configuredSources[mcp.SourceIDForURL(vmcp.Spec.SourceURL)]; !configured && len(incompleteSources) > 0 {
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
