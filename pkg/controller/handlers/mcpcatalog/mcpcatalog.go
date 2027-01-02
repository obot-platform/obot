package mcpcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/obot-platform/nah/pkg/apply"
	"github.com/obot-platform/nah/pkg/name"
	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/nah/pkg/untriggered"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/accesscontrolrule"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/git"
	"github.com/obot-platform/obot/pkg/gitcredential"
	"github.com/obot-platform/obot/pkg/imageregistry"
	"github.com/obot-platform/obot/pkg/mcp"
	catalogvalidation "github.com/obot-platform/obot/pkg/mcpcatalog"
	"github.com/obot-platform/obot/pkg/openapi"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/safehttp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/obot-platform/obot/pkg/utils"
	"github.com/obot-platform/obot/pkg/version"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/util/retry"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const (
	// CatalogCredentialToolName is the fixed tool name used for the single
	// credential that stores all source-URL tokens for a catalog. Each URL's
	// token is stored as a key in the credential's Env map.
	CatalogCredentialToolName = "catalog-source-tokens"

	catalogReferenceSeparator = "::"

	// These are used to force catalog sync on startup, used for times when changes are made to
	// catalogs, and they must be synced on the next start.
	forceSyncStartupAnnotation = "obot.ai/force-sync-startup"
)

var (
	// startupSyncGeneration forces a catalog sync on startup when it changes. It includes the Obot
	// version so that entries gated by minObotVersion and maxObotVersion are re-evaluated on upgrade.
	// Bump the leading generation any time a sync is needed for other reasons.
	startupSyncGeneration = "1/" + version.Tag
)

type openAPIImporter interface {
	Import(context.Context, types.OpenAPIRuntimeConfig) (*openapi.Result, error)
}

type Handler struct {
	maxRepoSizeMB             int
	defaultCatalogPath        string
	defaultSystemCatalogPath  string
	imageRegistry             string
	httpClient                *http.Client
	gatewayClient             *gclient.Client
	accessControlRuleHelper   *accesscontrolrule.Helper
	remoteURLValidationConfig mcp.ValidationOptions
	mcpBackend                string
	mcpSessionManager         *mcp.SessionManager
	openAPIImporter           openAPIImporter
}

// userInfo is a wrapper around kuser.Info that includes the user's role.
type userInfo struct {
	kuser.Info
	role types.Role
}

// discardResponse satisfies router.Response for syncs run outside the controller;
// the controller schedules the next periodic sync once it starts.
type discardResponse struct{}

// sourceEntryKey identifies the entry Git defines for a key within one source.
type sourceEntryKey struct {
	source, entryKey string
}

// tunnelAssignmentMove carries a renamed entry's assignment from the object Git replaced to the one that replaced it.
type tunnelAssignmentMove struct {
	from, to   kclient.ObjectKey
	assignment v1.CatalogEntryTunnelAssignment
	revision   string
}

// uncachedReads reads from storage rather than the controller's cache, so a check made under the tunnel policy lock
// sees what the previous holder of the lock wrote.
type uncachedReads struct {
	kclient.Client
}

func New(defaultCatalogPath, defaultSystemCatalogPath, imageRegistry string, gatewayClient *gclient.Client, accessControlRuleHelper *accesscontrolrule.Helper, mcpSessionManager *mcp.SessionManager, maxRepoSizeMB int) *Handler {
	remoteURLValidationConfig := mcpSessionManager.RemoteMCPURLValidationConfig()
	validationOptions := mcpSessionManager.ValidationOptions()
	safeHTTPOptions := remoteURLValidationConfig.SafeHTTPOptions()

	return &Handler{
		maxRepoSizeMB:             maxRepoSizeMB,
		defaultCatalogPath:        defaultCatalogPath,
		defaultSystemCatalogPath:  defaultSystemCatalogPath,
		imageRegistry:             imageRegistry,
		gatewayClient:             gatewayClient,
		httpClient:                safehttp.NewClient(safeHTTPOptions),
		accessControlRuleHelper:   accessControlRuleHelper,
		remoteURLValidationConfig: validationOptions,
		mcpBackend:                mcpSessionManager.MCPRuntimeBackend(),
		mcpSessionManager:         mcpSessionManager,
		openAPIImporter:           openapi.NewImporter(safeHTTPOptions, validationOptions.DevMode),
	}
}

func (h *Handler) Sync(req router.Request, resp router.Response) error {
	mcpCatalog := req.Object.(*v1.MCPCatalog)
	maximums, err := h.mcpSessionManager.EffectiveKubernetesResourceMaximums(req.Ctx, req.Client)
	if err != nil {
		return fmt.Errorf("failed to get effective resource maximums: %w", err)
	}
	validationOptions := h.remoteURLValidationConfig
	validationOptions.ResourceMaximums = maximums

	forceSync := mcpCatalog.Annotations[v1.MCPCatalogSyncAnnotation] != "" || mcpCatalog.Annotations[forceSyncStartupAnnotation] != startupSyncGeneration
	if !forceSync && !mcpCatalog.Status.LastSyncTime.IsZero() {
		timeSinceLastSync := time.Since(mcpCatalog.Status.LastSyncTime.Time)
		if timeSinceLastSync < time.Hour {
			resp.RetryAfter(time.Hour - timeSinceLastSync)
			return nil
		}
	}

	mcpCatalog.Status.IsSyncing = true
	if err := req.Client.Status().Update(req.Ctx, mcpCatalog); err != nil {
		return fmt.Errorf("failed to update catalog status: %w", err)
	}

	var syncCompleted bool
	defer func() {
		// Fetch the catalog again
		var catalog v1.MCPCatalog
		if err := req.Client.Get(req.Ctx, router.Key(system.DefaultNamespace, mcpCatalog.Name), &catalog); err != nil {
			slog.Error("failed to get catalog", "error", err)
			return
		}

		if syncCompleted {
			catalog.Status.LastSyncTime = metav1.Now()
		}
		catalog.Status.IsSyncing = false
		if err := req.Client.Status().Update(req.Ctx, &catalog); err != nil {
			slog.Error("failed to update catalog status", "error", err)
		}
	}()

	toAdd := make([]kclient.Object, 0)
	versionSkippedRefs := make(map[string]struct{})
	duplicateKeys := make(map[sourceEntryKey]struct{})
	mcpCatalog.Status.SyncErrors = make(map[string]string)

	for _, sourceURL := range mcpCatalog.Spec.SourceURLs {
		if mcp.SourceIDForURL(sourceURL) == mcp.ObotCatalogSourceID {
			addSyncError(mcpCatalog.Status.SyncErrors, sourceURL, fmt.Sprintf("catalog source ID %q is reserved", mcp.ObotCatalogSourceID))
			continue
		}
		credentialID := mcpCatalog.Spec.SourceURLGitCredentialIDs[sourceURL]
		token, err := gitcredential.ResolveOrReveal(req.Ctx, req.Client, h.gatewayClient, mcpCatalog.Namespace, credentialID, sourceURL, mcpCatalog.Name, CatalogCredentialToolName)
		if errors.Is(err, gitcredential.ErrLegacyCredential) {
			slog.Error("failed to retrieve legacy credential for catalog source, continuing without authentication", "catalog", mcpCatalog.Name, "source", sourceURL, "error", err)
			err = nil
		} else if err != nil {
			slog.Error("failed to resolve credential for catalog source", "catalog", mcpCatalog.Name, "source", sourceURL, "error", err)
			mcpCatalog.Status.SyncErrors[sourceURL] = err.Error()
			continue
		}
		objs, skippedRefs, duplicates, err := h.readMCPCatalogEntries(req.Ctx, mcpCatalog.Name, sourceURL, token, validationOptions)
		maps.Copy(versionSkippedRefs, skippedRefs)
		maps.Copy(duplicateKeys, duplicates)
		if err != nil {
			slog.Warn("Catalog source is incomplete; skipping invalid entries and retaining missing entries", "source", sourceURL, "error", err)
			mcpCatalog.Status.SyncErrors[sourceURL] = err.Error()
		} else {
			slog.Info("Read MCP catalog source successfully", "catalog", mcpCatalog.Name, "source", sourceURL, "entries", len(objs))
			delete(mcpCatalog.Status.SyncErrors, sourceURL)
		}

		toAdd = append(toAdd, objs...)
	}

	toAdd, conflictErrors, err := filterConflictingCatalogEntries(req.Ctx, req.Client, mcpCatalog.Namespace, toAdd)
	if err != nil {
		return fmt.Errorf("failed to check catalog entry conflicts: %w", err)
	}
	for sourceURL, errMsg := range conflictErrors {
		addSyncError(mcpCatalog.Status.SyncErrors, sourceURL, errMsg)
	}
	toAdd, staticConfigurationErrors, err := storeCatalogEntryStaticConfiguration(req.Ctx, req.Client, h.gatewayClient, toAdd)
	if err != nil {
		return err
	}
	for sourceURL, errMsg := range staticConfigurationErrors {
		addSyncError(mcpCatalog.Status.SyncErrors, sourceURL, errMsg)
	}
	// Entries removed from complete reads cannot be referenced, even though they are only
	// deleted once the whole sync succeeds.
	var removedEntries map[string]struct{}
	if len(mcpCatalog.Status.SyncErrors) == 0 {
		removed, err := removedCatalogEntries(req.Ctx, req.Client, mcpCatalog, toAdd)
		if err != nil {
			return err
		}
		removedEntries = make(map[string]struct{}, len(removed))
		for _, entry := range removed {
			removedEntries[entry.Name] = struct{}{}
		}
	}
	routeErrors := make(map[string]string)
	toAdd, retainedVMCPs, vmcpErrors, err := h.prepareCatalogVMCPs(req.Ctx, req.Client, mcpCatalog, toAdd, versionSkippedRefs, removedEntries, routeErrors)
	if err != nil {
		return err
	}
	for sourceURL, errMsg := range vmcpErrors {
		addSyncError(mcpCatalog.Status.SyncErrors, sourceURL, errMsg)
	}

	// An invalid route keeps its affected vMCP in retainedVMCPs. The Git
	// source is still complete, so unrelated removals can be reconciled.
	incompleteSource := len(mcpCatalog.Status.SyncErrors) > 0
	for sourceURL, errMsg := range routeErrors {
		addSyncError(mcpCatalog.Status.SyncErrors, sourceURL, errMsg)
	}

	// The moves are planned before reconcile and apply, and written once apply has created the new objects.
	moves, err := clearSupersededTunnelAssignments(req.Ctx, req.Client, mcpCatalog, toAdd, duplicateKeys)
	if err != nil {
		return fmt.Errorf("failed to clear superseded tunnel assignments: %w", err)
	}
	if err := clearStaleToolPreviews(req.Ctx, req.Client, toAdd); err != nil {
		return fmt.Errorf("failed to clear stale tool previews: %w", err)
	}

	if err := req.Client.Status().Update(req.Ctx, mcpCatalog); err != nil {
		return fmt.Errorf("failed to update catalog status: %w", err)
	}

	// We want to refresh this every hour.
	// TODO(g-linville): make this configurable.
	resp.RetryAfter(time.Hour)

	// I know we don't want to do apply anymore. But we were doing it before in a different place.
	// Now we're doing it here. It's not important enough to change right now.
	// Apply must not prune because its informer may still observe stale ownership metadata and
	// delete a freshly detached entry
	app := apply.New(req.Client).WithOwnerSubContext(fmt.Sprintf("catalog-%s", mcpCatalog.Name)).WithNoPrune()
	applyObjects := func() error {
		refused, err := applyWithinLimits(req.Ctx, app, mcpCatalog, toAdd)
		if err != nil {
			return err
		}
		if len(refused) > 0 {
			for sourceURL, errMsg := range refused {
				addSyncError(mcpCatalog.Status.SyncErrors, sourceURL, errMsg)
			}
			if err := req.Client.Status().Update(req.Ctx, mcpCatalog); err != nil {
				return fmt.Errorf("failed to update catalog status: %w", err)
			}
		}
		moved, err := h.moveTunnelAssignments(req.Ctx, req.Client, mcpCatalog, moves)
		if err != nil {
			return fmt.Errorf("failed to move tunnel assignments to renamed entries: %w", err)
		}
		// Missing entries cannot be reconciled safely from a partial desired set, and a vMCP
		// retained after an error or refusal may still snapshot them. Deleting after the apply
		// keeps a vMCP that moves to another entry from briefly referencing a deleted one. A route
		// error leaves the source complete: the vMCP it holds back is retained, and its entries are
		// detached rather than deleted.
		if !incompleteSource && len(refused) == 0 {
			// The old object of a renamed entry holds its assignment until the move takes it, so it is kept this pass:
			// deleting or detaching it first would leave a moment with no assignment, when a tunnel change could pass its
			// checks, and would lose an administrator's change made before the move.
			kept := slices.Clone(toAdd)
			for _, move := range moves {
				kept = append(kept, &v1.MCPServerCatalogEntry{Name: move.from.Name, Namespace: move.from.Namespace})
			}
			if err := reconcileRemovedEntries(req.Ctx, req.Client, mcpCatalog, kept, retainedVMCPs); err != nil {
				return err
			}
		}
		// A full sync kept the old objects of moved assignments; sync again so it removes them now that they hold none.
		resync := moved && !incompleteSource
		if forceSync || resync {
			delete(mcpCatalog.Annotations, v1.MCPCatalogSyncAnnotation)
			if mcpCatalog.Annotations == nil {
				mcpCatalog.Annotations = make(map[string]string, 1)
			}
			mcpCatalog.Annotations[forceSyncStartupAnnotation] = startupSyncGeneration
			if resync {
				mcpCatalog.Annotations[v1.MCPCatalogSyncAnnotation] = "true"
			}
			if err := req.Client.Update(req.Ctx, mcpCatalog); err != nil {
				return fmt.Errorf("failed to update catalog: %w", err)
			}
		}

		syncCompleted = true
		return nil
	}

	// Missing entries cannot be reconciled safely from a partial desired set.
	if incompleteSource {
		slog.Info("Applying MCP catalog entries without reconciling missing entries due to source errors", "catalog", mcpCatalog.Name, "entries", len(toAdd), "sourceErrors", len(mcpCatalog.Status.SyncErrors))
		return applyObjects()
	}

	if err := reconcileRemovedVMCPs(req.Ctx, req.Client, mcpCatalog, toAdd, retainedVMCPs); err != nil {
		return err
	}

	slog.Info("Applying MCP catalog entries without prune", "catalog", mcpCatalog.Name, "entries", len(toAdd))
	return applyObjects()
}

func (discardResponse) Attributes() map[string]any { return map[string]any{} }

func (discardResponse) RetryAfter(time.Duration) {}

// SyncNow synchronizes a catalog from its sources immediately, even if it was
// synchronized recently.
func (h *Handler) SyncNow(ctx context.Context, client kclient.WithWatch, key kclient.ObjectKey) error {
	var catalog v1.MCPCatalog
	if err := client.Get(ctx, key, &catalog); err != nil {
		return err
	}

	// Sync consumes this annotation, so it only needs to be set in memory.
	if catalog.Annotations == nil {
		catalog.Annotations = make(map[string]string, 1)
	}
	catalog.Annotations[v1.MCPCatalogSyncAnnotation] = "true"

	return h.Sync(router.Request{
		Client:    client,
		Object:    &catalog,
		Ctx:       ctx,
		Namespace: key.Namespace,
		Name:      key.Name,
		Key:       key.String(),
	}, discardResponse{})
}

// applyWithinLimits applies the catalog's objects. Storage refuses a vMCP that takes compute past the entitlements'
// limits. It returns why vMCPs were left out, by source. A vMCP left out keeps its current version, since the apply
// doesn't prune.
func applyWithinLimits(ctx context.Context, app apply.Apply, catalog *v1.MCPCatalog, objs []kclient.Object) (map[string]string, error) {
	err := app.Apply(ctx, catalog, objs...)
	if _, ok := mcp.ComputeLimitRefusal(err); !ok {
		return nil, err
	}

	// Some vMCP doesn't fit. Apply each one on its own to find which, after everything else.
	var (
		others []kclient.Object
		vmcps  []*v1.VMCP
	)
	for _, obj := range objs {
		if vmcp, ok := obj.(*v1.VMCP); ok {
			vmcps = append(vmcps, vmcp)
		} else {
			others = append(others, obj)
		}
	}
	if err := app.Apply(ctx, catalog, others...); err != nil {
		return nil, err
	}

	refused := make(map[string]string)
	for _, vmcp := range vmcps {
		err := app.Apply(ctx, catalog, vmcp)
		if refusal, ok := mcp.ComputeLimitRefusal(err); ok {
			addSyncError(refused, vmcp.Spec.SourceURL, fmt.Sprintf("vMCP %s: %s", vmcp.Name, refusal))
		} else if err != nil {
			return nil, err
		}
	}
	return refused, nil
}

func addSyncError(syncErrors map[string]string, sourceURL, errMsg string) {
	if existing := syncErrors[sourceURL]; existing != "" {
		syncErrors[sourceURL] = existing + "; " + errMsg
	} else {
		syncErrors[sourceURL] = errMsg
	}
}

func filterConflictingCatalogEntries(ctx context.Context, c kclient.Client, namespace string, objs []kclient.Object) ([]kclient.Object, map[string]string, error) {
	result := make([]kclient.Object, 0, len(objs))
	errsBySourceURL := make(map[string]string)
	var existingEntries v1.MCPServerCatalogEntryList
	if err := c.List(ctx, &existingEntries, kclient.InNamespace(namespace)); err != nil {
		return nil, nil, err
	}
	existingByName := make(map[kclient.ObjectKey]v1.MCPServerCatalogEntry, len(existingEntries.Items))
	for i := range existingEntries.Items {
		entry := &existingEntries.Items[i]
		existingByName[kclient.ObjectKeyFromObject(entry)] = *entry
	}

	for _, obj := range objs {
		entry, ok := obj.(*v1.MCPServerCatalogEntry)
		if !ok {
			result = append(result, obj)
			continue
		}

		key := kclient.ObjectKeyFromObject(entry)
		existing, found := existingByName[key]
		if !found {
			if err := c.Get(ctx, key, &existing); err == nil {
				found = true
			} else if !apierrors.IsNotFound(err) {
				return nil, nil, err
			}
		}
		if !found {
			result = append(result, obj)
			continue
		}
		if existing.Spec.Detached {
			result = append(result, obj)
			continue
		}
		if !existing.IsGitManaged() {
			addSyncError(errsBySourceURL, entry.Spec.SourceURL, fmt.Sprintf("catalog entry %q conflicts with an Obot-managed entry of the same identity", entry.Spec.Manifest.Name))
			continue
		}
		result = append(result, obj)
	}

	return result, errsBySourceURL, nil
}

type toolPreviewConnectionKey struct {
	Runtime             types.Runtime
	UVXConfig           *types.UVXRuntimeConfig
	NPXConfig           *types.NPXRuntimeConfig
	ContainerizedConfig *types.ContainerizedRuntimeConfig
	RemoteConfig        *types.RemoteCatalogConfig
	OpenAPIConfig       *types.OpenAPIRuntimeConfig
	Config              []types.MCPConfig
	InjectObotHeaders   []types.ObotHeader
}

func toolPreviewConnectionChanged(oldManifest, newManifest types.MCPServerCatalogEntryManifest) bool {
	return utils.Digest(toolPreviewConnectionKey{
		Runtime:             oldManifest.Runtime,
		UVXConfig:           oldManifest.UVXConfig,
		NPXConfig:           oldManifest.NPXConfig,
		ContainerizedConfig: oldManifest.ContainerizedConfig,
		RemoteConfig:        oldManifest.RemoteConfig,
		OpenAPIConfig:       oldManifest.OpenAPIConfig,
		Config:              oldManifest.Config,
		InjectObotHeaders:   oldManifest.InjectObotHeaders,
	}) != utils.Digest(toolPreviewConnectionKey{
		Runtime:             newManifest.Runtime,
		UVXConfig:           newManifest.UVXConfig,
		NPXConfig:           newManifest.NPXConfig,
		ContainerizedConfig: newManifest.ContainerizedConfig,
		RemoteConfig:        newManifest.RemoteConfig,
		OpenAPIConfig:       newManifest.OpenAPIConfig,
		Config:              newManifest.Config,
		InjectObotHeaders:   newManifest.InjectObotHeaders,
	})
}

func clearStaleToolPreviews(ctx context.Context, c kclient.Client, objs []kclient.Object) error {
	for _, obj := range objs {
		desired, ok := obj.(*v1.MCPServerCatalogEntry)
		if !ok {
			continue
		}
		var existing v1.MCPServerCatalogEntry
		if err := c.Get(ctx, kclient.ObjectKeyFromObject(desired), &existing); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return err
		}
		if len(existing.Status.ToolPreview) == 0 && existing.Status.ToolPreviewsLastGenerated == nil {
			continue
		}
		if !toolPreviewConnectionChanged(existing.Spec.Manifest, desired.Spec.Manifest) {
			continue
		}
		existing.Status.ToolPreview = nil
		existing.Status.ToolPreviewsLastGenerated = nil
		if err := c.Status().Update(ctx, &existing); err != nil {
			return err
		}
	}
	return nil
}

// clearSupersededTunnelAssignments clears the saved tunnel assignment of every stored entry that the entries about to be
// applied no longer correspond to, and returns the assignments of renamed entries, which are moved to the replacement
// instead. It takes the final list, after conflicting and failed entries were dropped, because an entry that is never
// applied is no evidence about the stored one.
//
// An entry is named from its display name alone, so entries can share an object name, and apply writes them in order:
// the object ends up as the last of them, which is the only entry a saved assignment can still belong to. An
// assignment approved for another would stop counting as current, and come back if that entry later went away. Git
// also renames an entry by replacing its object, and the old object stays until a sync that parsed the whole source
// removes it, which a partial sync skips. Git now defining an assignment's source and key under another object name
// is positive evidence that the object was superseded. Only that evidence is used: an entry missing from a partial
// sync is not one, and keeps its assignment.
//
// The approval is for the source and key, not the object name, so a rename keeps it. The move does not approve
// anything new: the assignment still names the URL it was approved for, and stops counting if Git changed that URL.
func clearSupersededTunnelAssignments(ctx context.Context, c kclient.Client, catalog *v1.MCPCatalog, objs []kclient.Object, duplicateKeys map[sourceEntryKey]struct{}) ([]tunnelAssignmentMove, error) {
	appliedLast := make(map[kclient.ObjectKey]sourceEntryKey)
	desiredNames := make(map[sourceEntryKey]map[string]struct{})
	for _, obj := range objs {
		if entry, ok := obj.(*v1.MCPServerCatalogEntry); ok {
			ref := sourceEntryKey{entry.Spec.SourceURL, entry.Spec.Manifest.EntryKey}
			appliedLast[kclient.ObjectKeyFromObject(entry)] = ref
			if desiredNames[ref] == nil {
				desiredNames[ref] = make(map[string]struct{})
			}
			desiredNames[ref][entry.Name] = struct{}{}
		}
	}

	var (
		existingEntries v1.MCPServerCatalogEntryList
		moves           []tunnelAssignmentMove
	)
	if err := c.List(ctx, &existingEntries, kclient.InNamespace(catalog.Namespace)); err != nil {
		return nil, err
	}
	holdsAssignment := make(map[kclient.ObjectKey]bool, len(existingEntries.Items))
	for i := range existingEntries.Items {
		holdsAssignment[kclient.ObjectKeyFromObject(&existingEntries.Items[i])] = existingEntries.Items[i].Spec.TunnelAssignment != nil
	}
	for i := range existingEntries.Items {
		stored := &existingEntries.Items[i]
		assignment := stored.Spec.TunnelAssignment
		if assignment == nil || !stored.IsGitManaged() {
			continue
		}
		ref := sourceEntryKey{assignment.SourceURL, assignment.EntryKey}
		key := kclient.ObjectKeyFromObject(stored)
		last, applied := appliedLast[key]
		_, duplicated := duplicateKeys[ref]
		switch {
		case applied && last == ref:
			continue
		case !applied && (duplicated || len(desiredNames[ref]) == 0):
			// A key the source defines twice is not defined by Git at all: the reader kept one entry for it by file
			// order, which says nothing about which one was meant.
			continue
		}
		// Git renamed the entry. When the same commit gives the old name to another entry, apply reuses the old object
		// for it, so the assignment cannot stay there; it still moves, unless the replacement holds an assignment of its
		// own. That is a swap of two assigned entries, whose moves would overwrite each other, so both are cleared. An
		// assignment that is no longer current, for a source that was removed and added again, is not moved, so the
		// rename cannot bring it back.
		if to, ok := renamedTo(key, ref, desiredNames, appliedLast); ok && !duplicated && catalog.CurrentTunnelAssignment(stored) != nil &&
			(!applied || !holdsAssignment[to]) {
			moves = append(moves, tunnelAssignmentMove{
				from:       key,
				to:         to,
				assignment: *assignment,
				revision:   stored.Annotations[v1.CatalogEntryTunnelSourceRevisionAnnotation],
			})
			continue
		}
		if err := clearTunnelAssignment(ctx, c, key); err != nil {
			return nil, err
		}
	}
	return moves, nil
}

// renamedTo returns the object that replaced from, when Git defines its source and key under exactly one other object
// that apply leaves as that entry. An object that another entry, applied later, takes over is not the replacement.
func renamedTo(from kclient.ObjectKey, ref sourceEntryKey, desiredNames map[sourceEntryKey]map[string]struct{}, appliedLast map[kclient.ObjectKey]sourceEntryKey) (kclient.ObjectKey, bool) {
	if len(desiredNames[ref]) != 1 {
		return kclient.ObjectKey{}, false
	}
	for name := range desiredNames[ref] {
		to := kclient.ObjectKey{Namespace: from.Namespace, Name: name}
		return to, appliedLast[to] == ref
	}
	return kclient.ObjectKey{}, false
}

func (u uncachedReads) Get(ctx context.Context, key kclient.ObjectKey, obj kclient.Object, opts ...kclient.GetOption) error {
	return u.Client.Get(ctx, key, untriggered.UncachedGet(obj), opts...)
}

// moveTunnelAssignments saves each renamed entry's assignment on its replacement and then clears it from the old object,
// which sync keeps until the move is done. It reports whether any old object was cleared.
//
// Each move runs under the tunnel policy lock, like the assignment API, so a tunnel change cannot pass its checks between
// the two writes, and an assignment delete cannot list the entries between the copy and the clear. An assignment whose
// tunnel no longer allows its URL is not moved: it could not route, and moving it would make it block that tunnel again.
//
// The move reads current storage, so it does not undo an administrator's change made after it was planned: it is
// dropped if the old object no longer holds the same assignment. The old object is cleared only if it is unchanged since
// that read; if it was cleared or removed some other way in between, such as by detaching it, the retry takes the moved
// copy back off the replacement. A replacement that apply did not create is left for a later sync, with the old object
// keeping the assignment. A replacement that already has a current assignment of its own keeps it.
func (h *Handler) moveTunnelAssignments(ctx context.Context, c kclient.Client, catalog *v1.MCPCatalog, moves []tunnelAssignmentMove) (bool, error) {
	withLock := func(_ context.Context, fn func() error) error { return fn() }
	if h.gatewayClient != nil {
		withLock = h.gatewayClient.WithTunnelPolicyLock
	}
	storage := uncachedReads{c}

	var cleared bool
	for _, move := range moves {
		var copied bool
		if err := withLock(ctx, func() error {
			return retry.RetryOnConflict(retry.DefaultRetry, func() error {
				var from, to v1.MCPServerCatalogEntry
				if err := storage.Get(ctx, move.from, &from); err != nil && !apierrors.IsNotFound(err) {
					return err
				} else if err != nil || from.Spec.TunnelAssignment == nil || *from.Spec.TunnelAssignment != move.assignment ||
					from.Annotations[v1.CatalogEntryTunnelSourceRevisionAnnotation] != move.revision {
					if copied {
						return uncopyTunnelAssignment(ctx, storage, move)
					}
					return nil
				}
				if err := storage.Get(ctx, move.to, &to); err != nil {
					return kclient.IgnoreNotFound(err)
				}

				if catalog.CurrentTunnelAssignment(&to) == nil {
					if err := tunnel.ValidateReference(ctx, storage, move.assignment.TunnelName, move.assignment.ExpectedURL); err == nil {
						to.Spec.TunnelAssignment = &move.assignment
						if to.Annotations == nil {
							to.Annotations = make(map[string]string, 1)
						}
						to.Annotations[v1.CatalogEntryTunnelSourceRevisionAnnotation] = move.revision
						if err := c.Update(ctx, &to); err != nil {
							return err
						}
						copied = true
					} else if !tunnel.IsInvalidReference(err) {
						return err
					}
				}

				from.Spec.TunnelAssignment = nil
				delete(from.Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
				if err := c.Update(ctx, &from); err != nil {
					return err
				}
				cleared = true
				return nil
			})
		}); err != nil {
			return cleared, err
		}
	}
	return cleared, nil
}

// uncopyTunnelAssignment takes a moved assignment back off the replacement after the old object was cleared by someone
// else before the move finished. An assignment that has since been saved on the replacement is left in place.
func uncopyTunnelAssignment(ctx context.Context, storage kclient.Client, move tunnelAssignmentMove) error {
	var to v1.MCPServerCatalogEntry
	if err := storage.Get(ctx, move.to, &to); err != nil {
		return kclient.IgnoreNotFound(err)
	}
	if to.Spec.TunnelAssignment == nil || *to.Spec.TunnelAssignment != move.assignment {
		return nil
	}
	to.Spec.TunnelAssignment = nil
	delete(to.Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
	return storage.Update(ctx, &to)
}

// clearTunnelAssignment removes the saved tunnel assignment from the entry, with the revision it was saved under.
func clearTunnelAssignment(ctx context.Context, c kclient.Client, key kclient.ObjectKey) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var entry v1.MCPServerCatalogEntry
		if err := c.Get(ctx, key, &entry); err != nil {
			return kclient.IgnoreNotFound(err)
		}

		entry.Spec.TunnelAssignment = nil
		delete(entry.Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)

		return c.Update(ctx, &entry)
	})
}

// removedCatalogEntries returns the catalog's source-managed entries that are not desired.
func removedCatalogEntries(ctx context.Context, c kclient.Client, catalog *v1.MCPCatalog, desired []kclient.Object) ([]v1.MCPServerCatalogEntry, error) {
	desiredNames := make(map[string]struct{}, len(desired))
	for _, obj := range desired {
		if entry, ok := obj.(*v1.MCPServerCatalogEntry); ok {
			desiredNames[entry.Name] = struct{}{}
		}
	}
	var entries v1.MCPServerCatalogEntryList
	if err := c.List(ctx, &entries, kclient.InNamespace(catalog.Namespace), kclient.MatchingFields{"spec.mcpCatalogName": catalog.Name}); err != nil {
		return nil, fmt.Errorf("failed to list catalog entries: %w", err)
	}
	var removed []v1.MCPServerCatalogEntry
	for _, entry := range entries.Items {
		if _, ok := desiredNames[entry.Name]; !ok && entry.Spec.SourceURL != "" {
			removed = append(removed, entry)
		}
	}
	return removed, nil
}

// reconcileRemovedEntries deletes entries no longer in the desired set, detaching those still used
// by servers or by retained vMCPs, which keep serving their saved snapshots.
func reconcileRemovedEntries(ctx context.Context, c kclient.Client, catalog *v1.MCPCatalog, desired []kclient.Object, retained map[string]struct{}) error {
	removed, err := removedCatalogEntries(ctx, c, catalog, desired)
	if err != nil {
		return err
	}
	configuredSources := make(map[string]struct{}, len(catalog.Spec.SourceURLs))
	for _, sourceURL := range catalog.Spec.SourceURLs {
		configuredSources[mcp.SourceIDForURL(sourceURL)] = struct{}{}
	}

	missingNames := make(map[string]struct{})
	for i := range removed {
		entry := &removed[i]
		if _, configured := configuredSources[mcp.SourceIDForURL(entry.Spec.SourceURL)]; !configured {
			if err := c.Delete(ctx, entry); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("failed to delete catalog entry %q from removed source: %w", entry.Name, err)
			}
			slog.Info("Deleted MCP catalog entry from removed source", "catalog", catalog.Name, "entry", entry.Name, "source", entry.Spec.SourceURL)
			continue
		}

		missingNames[entry.Name] = struct{}{}
	}

	if len(missingNames) == 0 {
		return nil
	}

	var servers v1.MCPServerList
	if err := c.List(ctx, &servers, kclient.InNamespace(catalog.Namespace)); err != nil {
		return fmt.Errorf("failed to list servers for removed catalog entries: %w", err)
	}
	referencedNames := make([]string, 0, len(missingNames))
	for _, server := range servers.Items {
		entryName := server.Spec.MCPServerCatalogEntryName
		if _, missing := missingNames[entryName]; missing {
			referencedNames = append(referencedNames, entryName)
			delete(missingNames, entryName)
		}
	}

	// Component servers name their entry only once created (shared ones with the vMCP, per-user
	// ones on first connection), so the server check above misses components without one.
	// Pruning only runs without sync errors, so retained vMCPs here are the version-skipped ones;
	// detaching their entries keeps them serving their snapshots instead of reporting them missing.
	if len(retained) > 0 {
		var vmcps v1.VMCPList
		if err := c.List(ctx, &vmcps, kclient.InNamespace(catalog.Namespace)); err != nil {
			return fmt.Errorf("failed to list vMCPs for removed catalog entries: %w", err)
		}
		for _, vmcp := range vmcps.Items {
			if _, ok := retained[vmcp.Name]; !ok {
				continue
			}
			for _, component := range vmcp.Spec.Manifest.Components {
				entryName := component.MCPServerCatalogEntryID
				if _, missing := missingNames[entryName]; missing {
					referencedNames = append(referencedNames, entryName)
					delete(missingNames, entryName)
				}
			}
		}
	}

	for entryName := range missingNames {
		entry := &v1.MCPServerCatalogEntry{Name: entryName, Namespace: catalog.Namespace}
		if err := c.Delete(ctx, entry); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to delete unused catalog entry %q: %w", entryName, err)
		}
		slog.Info("Deleted unused removed MCP catalog entry", "catalog", catalog.Name, "entry", entryName)
	}

	for _, entryName := range referencedNames {
		if err := detachCatalogEntry(ctx, c, catalog, entryName); err != nil {
			return fmt.Errorf("failed to detach catalog entry %q: %w", entryName, err)
		}
		slog.Info("Detached removed MCP catalog entry still in use", "catalog", catalog.Name, "entry", entryName)
	}

	return nil
}

func detachCatalogEntry(ctx context.Context, c kclient.Client, catalog *v1.MCPCatalog, entryName string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var entry v1.MCPServerCatalogEntry
		if err := c.Get(ctx, kclient.ObjectKey{Namespace: catalog.Namespace, Name: entryName}, &entry); err != nil {
			if apierrors.IsNotFound(err) {
				return nil
			}
			return err
		}

		entry.Spec.Editable = false
		entry.Spec.Detached = true
		// Existing deployments retain their snapshots, while a future import needs fresh approval.
		entry.Spec.TunnelAssignment = nil
		delete(entry.Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
		for key := range entry.Annotations {
			if strings.HasPrefix(key, apply.LabelPrefix) {
				delete(entry.Annotations, key)
			}
		}
		for key := range entry.Labels {
			if strings.HasPrefix(key, apply.LabelPrefix) {
				delete(entry.Labels, key)
			}
		}
		entry.OwnerReferences = slices.DeleteFunc(entry.OwnerReferences, func(ref metav1.OwnerReference) bool {
			return ref.APIVersion == v1.SchemeGroupVersion.String() && ref.Kind == "MCPCatalog" && ref.Name == catalog.Name
		})

		return c.Update(ctx, &entry)
	})
}

// sourceRef builds an explicit source::entryKey reference.
func sourceRef(sourceID, entryKey string) string {
	return sourceID + catalogReferenceSeparator + entryKey
}

// parseSourceRef returns the source/key pair for either an explicit
// source::entryKey reference or a same-source shorthand entryKey.
func parseSourceRef(sourceID, catalogEntryID string) (refSourceID, entryKey string, hasSep, valid bool) {
	refSourceID, entryKey, hasSep = strings.Cut(catalogEntryID, catalogReferenceSeparator)
	if !hasSep {
		return sourceID, catalogEntryID, false, true
	}
	if strings.Contains(entryKey, catalogReferenceSeparator) {
		return refSourceID, entryKey, true, false
	}
	return refSourceID, entryKey, true, refSourceID != "" && entryKey != ""
}

func (h *Handler) SyncSystem(req router.Request, resp router.Response) error {
	systemCatalog := req.Object.(*v1.SystemMCPCatalog)

	forceSync := systemCatalog.Annotations[v1.SystemMCPCatalogSyncAnnotation] == "true" || systemCatalog.Annotations[forceSyncStartupAnnotation] != startupSyncGeneration
	if !forceSync && !systemCatalog.Status.LastSyncTime.IsZero() {
		timeSinceLastSync := time.Since(systemCatalog.Status.LastSyncTime.Time)
		if timeSinceLastSync < time.Hour {
			resp.RetryAfter(time.Hour - timeSinceLastSync)
			return nil
		}
	}

	systemCatalog.Status.IsSyncing = true
	if err := req.Client.Status().Update(req.Ctx, systemCatalog); err != nil {
		return fmt.Errorf("failed to update system catalog status: %w", err)
	}

	defer func() {
		var catalog v1.SystemMCPCatalog
		if err := req.Client.Get(req.Ctx, router.Key(system.DefaultNamespace, systemCatalog.Name), &catalog); err != nil {
			slog.Error("failed to get system catalog", "error", err)
			return
		}

		catalog.Status.IsSyncing = false
		if err := req.Client.Status().Update(req.Ctx, &catalog); err != nil {
			slog.Error("failed to update system catalog status", "error", err)
		}
	}()

	toAdd := make([]kclient.Object, 0)
	systemCatalog.Status.SyncErrors = make(map[string]string)

	for _, sourceURL := range systemCatalog.Spec.SourceURLs {
		credentialID := systemCatalog.Spec.SourceURLGitCredentialIDs[sourceURL]
		token, err := gitcredential.ResolveOrReveal(req.Ctx, req.Client, h.gatewayClient, systemCatalog.Namespace, credentialID, sourceURL, systemCatalog.Name, CatalogCredentialToolName)
		if errors.Is(err, gitcredential.ErrLegacyCredential) {
			slog.Error("failed to retrieve legacy credential for system catalog source, continuing without authentication", "catalog", systemCatalog.Name, "source", sourceURL, "error", err)
			err = nil
		} else if err != nil {
			slog.Error("failed to resolve credential for system catalog source", "catalog", systemCatalog.Name, "source", sourceURL, "error", err)
			systemCatalog.Status.SyncErrors[sourceURL] = err.Error()
			continue
		}
		objs, err := h.readSystemMCPCatalog(req.Ctx, systemCatalog.Name, sourceURL, token)
		if err != nil {
			slog.Warn("System catalog source is incomplete; skipping invalid entries and retaining missing entries", "source", sourceURL, "error", err)
			systemCatalog.Status.SyncErrors[sourceURL] = err.Error()
		} else {
			slog.Info("Read system MCP catalog source successfully", "catalog", systemCatalog.Name, "source", sourceURL, "entries", len(objs))
			delete(systemCatalog.Status.SyncErrors, sourceURL)
		}

		toAdd = append(toAdd, objs...)
	}

	systemCatalog.Status.LastSyncTime = metav1.Now()
	if err := req.Client.Status().Update(req.Ctx, systemCatalog); err != nil {
		return fmt.Errorf("failed to update system catalog status: %w", err)
	}
	if forceSync {
		delete(systemCatalog.Annotations, v1.SystemMCPCatalogSyncAnnotation)
		if systemCatalog.Annotations == nil {
			systemCatalog.Annotations = make(map[string]string, 1)
		}
		systemCatalog.Annotations[forceSyncStartupAnnotation] = startupSyncGeneration
		if err := req.Client.Update(req.Ctx, systemCatalog); err != nil {
			return fmt.Errorf("failed to update system catalog: %w", err)
		}
	}

	resp.RetryAfter(time.Hour)

	app := apply.New(req.Client).WithOwnerSubContext(fmt.Sprintf("system-catalog-%s", systemCatalog.Name))
	if len(systemCatalog.Status.SyncErrors) > 0 {
		slog.Info("Applying system MCP catalog entries without prune due to source errors", "catalog", systemCatalog.Name, "entries", len(toAdd), "sourceErrors", len(systemCatalog.Status.SyncErrors))
		app = app.WithNoPrune()
	} else {
		slog.Info("Applying system MCP catalog entries with prune enabled", "catalog", systemCatalog.Name, "entries", len(toAdd))
		app = app.WithPruneTypes(&v1.SystemMCPServerCatalogEntry{})
	}

	return app.Apply(req.Ctx, systemCatalog, toAdd...)
}

func (h *Handler) readSystemMCPCatalog(ctx context.Context, catalogName, sourceURL, token string) ([]kclient.Object, error) {
	entries, err := readCatalogManifests[json.RawMessage](ctx, h.httpClient, sourceURL, token, h.maxRepoSizeMB)

	systemObjs := make([]kclient.Object, 0, len(entries))
	errs := []error{err}
	for _, item := range entries {
		if inRange, err := inObotVersionRange(item, "system catalog entry"); err != nil {
			errs = append(errs, err)
			continue
		} else if !inRange {
			continue
		}

		if err := catalogvalidation.ValidateConfigurationFields(item); err != nil {
			errs = append(errs, err)
			continue
		}

		var entry types.SystemMCPServerCatalogEntryManifest
		if err := yaml.Unmarshal(item, &entry); err != nil {
			errs = append(errs, fmt.Errorf("invalid system catalog entry: %w", err))
			continue
		}

		if entry.Metadata["categories"] == "Official" {
			delete(entry.Metadata, "categories")
		}

		cleanName := catalogvalidation.SanitizeName(entry.Name)
		if cleanName == "" {
			err := fmt.Errorf("invalid system catalog entry name after sanitization: original=%q sanitized=%q", entry.Name, cleanName)
			errs = append(errs, err)
			continue
		}

		catalogvalidation.NormalizeSystemManifest(&entry)
		if entry.ContainerizedConfig != nil {
			entry.ContainerizedConfig.Image = imageregistry.Rewrite(entry.ContainerizedConfig.Image, h.imageRegistry)
		}
		if err := mcp.ValidateSystemMCPServerCatalogEntryManifest(ctx, entry, mcp.ValidationOptions{}); err != nil {
			errs = append(errs, fmt.Errorf("failed to validate system catalog entry %s: %w", entry.Name, err))
			continue
		}

		systemObjs = append(systemObjs, &v1.SystemMCPServerCatalogEntry{
			Name:      name.SafeHashConcatName(catalogName, cleanName),
			Namespace: system.DefaultNamespace,
			Spec: v1.SystemMCPServerCatalogEntrySpec{
				SystemMCPCatalogName: catalogName,
				SourceURL:            sourceURL,
				Editable:             false,
				Manifest:             entry,
			},
		})
	}

	return systemObjs, errors.Join(errs...)
}

// readMCPCatalog returns the catalog entries and vMCPs read from a source, and the source references
// of entries skipped because the running Obot version is outside their supported range.
func (h *Handler) readMCPCatalog(ctx context.Context, catalogName, sourceURL, token string, options ...mcp.ValidationOptions) ([]kclient.Object, map[string]struct{}, error) {
	objs, versionSkippedRefs, _, err := h.readMCPCatalogEntries(ctx, catalogName, sourceURL, token, options...)
	return objs, versionSkippedRefs, err
}

// readMCPCatalogEntries is readMCPCatalog that also returns the keys the source defines more than once. It keeps the
// first entry for such a key and rejects the others, so which entry the key means is not something Git decided.
func (h *Handler) readMCPCatalogEntries(ctx context.Context, catalogName, sourceURL, token string, options ...mcp.ValidationOptions) ([]kclient.Object, map[string]struct{}, map[sourceEntryKey]struct{}, error) {
	validationOptions := h.remoteURLValidationConfig
	if len(options) > 0 {
		validationOptions = options[0]
	}
	items, err := readCatalogManifests[json.RawMessage](ctx, h.httpClient, sourceURL, token, h.maxRepoSizeMB)

	objs := make([]kclient.Object, 0, len(items))
	errs := []error{err}
	uniqueEntryKeys := make(map[string]struct{})
	duplicateKeys := make(map[sourceEntryKey]struct{})
	uniqueVMCPKeys := make(map[string]struct{})
	versionSkippedRefs := make(map[string]struct{})
	for _, item := range items {
		var header struct {
			Type     string `json:"type"`
			EntryKey string `json:"entryKey"`
		}
		if err := yaml.Unmarshal(item, &header); err != nil {
			errs = append(errs, fmt.Errorf("invalid catalog item: %w", err))
			continue
		}

		if header.Type == "vmcp" {
			manifest, err := catalogvalidation.DecodeVMCPManifest(item)
			if err != nil {
				errs = append(errs, fmt.Errorf("invalid vMCP catalog item: %w", err))
				continue
			}

			if manifest.DisplayName == "" {
				errs = append(errs, fmt.Errorf("vMCP displayName is required"))
				continue
			}
			if err := catalogvalidation.ValidateEntryKey(header.EntryKey); err != nil {
				errs = append(errs, err)
				continue
			}

			key := catalogvalidation.VMCPEntryKey(header.EntryKey, manifest.DisplayName)
			if _, exists := uniqueVMCPKeys[key]; exists {
				errs = append(errs, fmt.Errorf("duplicate vMCP source entry key %q", key))
				continue
			}
			uniqueVMCPKeys[key] = struct{}{}

			manifest.Default(false)
			objs = append(objs, &v1.VMCP{
				Name:       catalogvalidation.VMCPName(catalogName, sourceURL, key, manifest.DisplayName),
				Namespace:  system.DefaultNamespace,
				Finalizers: []string{v1.VMCPFinalizer},
				Spec: v1.VMCPSpec{
					SourceURL: sourceURL,
					Manifest:  manifest,
				},
			})

			continue
		}

		// Check the range before the item type so that items of types introduced by newer Obot
		// versions are skipped rather than reported as unsupported. vMCPs do not support bounds,
		// and DecodeVMCPManifest rejects them.
		if inRange, err := inObotVersionRange(item, "catalog entry"); err != nil {
			errs = append(errs, err)
			continue
		} else if !inRange {
			if header.EntryKey != "" {
				versionSkippedRefs[sourceRef(mcp.SourceIDForURL(sourceURL), header.EntryKey)] = struct{}{}
			}
			continue
		}

		if header.Type != "" && header.Type != "entry" {
			errs = append(errs, fmt.Errorf("unsupported catalog item type %q", header.Type))
			continue
		}

		if err := catalogvalidation.ValidateConfigurationFields(item); err != nil {
			errs = append(errs, err)
			continue
		}

		var entry types.MCPServerCatalogEntryManifest
		if err := yaml.Unmarshal(item, &entry); err != nil {
			errs = append(errs, fmt.Errorf("invalid catalog entry: %w", err))
			continue
		}
		if entry.Metadata["categories"] == "Official" {
			delete(entry.Metadata, "categories") // This shouldn't happen, but do this just in case.
			// We don't want to mark random MCP servers from the catalog as official.
		}

		if err := catalogvalidation.ValidateSourceFields(entry); err != nil {
			errs = append(errs, err)
			continue
		}
		cleanName := catalogvalidation.SanitizeName(entry.Name)
		catalogEntryName := name.SafeHashConcatName(catalogName, cleanName)

		if entry.EntryKey != "" {
			if _, ok := uniqueEntryKeys[entry.EntryKey]; ok {
				duplicateKeys[sourceEntryKey{sourceURL, entry.EntryKey}] = struct{}{}
				errs = append(errs, fmt.Errorf("duplicate source entry key %q also used by catalog entry %q", entry.EntryKey, catalogEntryName))
				continue
			}
			uniqueEntryKeys[entry.EntryKey] = struct{}{}
		}

		catalogEntry := v1.MCPServerCatalogEntry{
			Name:      catalogEntryName,
			Namespace: system.DefaultNamespace,
			Spec: v1.MCPServerCatalogEntrySpec{
				MCPCatalogName: catalogName,
				SourceURL:      sourceURL,
				Editable:       false, // entries from source URLs are not editable
			},
		}

		// Check the metadata for default disabled tools.
		if entry.Metadata["unsupportedTools"] != "" {
			catalogEntry.Spec.UnsupportedTools = strings.Split(entry.Metadata["unsupportedTools"], ",")
		}

		catalogvalidation.NormalizeManifest(&entry)
		if entry.Runtime == types.RuntimeOpenAPI {
			if entry.OpenAPIConfig == nil {
				errs = append(errs, fmt.Errorf("catalog entry %s: openAPIConfig is required", entry.Name))
				continue
			}
			entry.OpenAPIConfig.Source.URL = strings.TrimSpace(entry.OpenAPIConfig.Source.URL)
			entry.OpenAPIConfig.BaseURL = strings.TrimSpace(entry.OpenAPIConfig.BaseURL)
			if err := openapi.ValidateInput(*entry.OpenAPIConfig); err != nil {
				errs = append(errs, fmt.Errorf("catalog entry %s: %w", entry.Name, err))
				continue
			}
			// Always import the source, even when Git and info.version are unchanged.
			// Never forward catalog credentials to the schema URL. Failed imports
			// leave the last good entry untouched.
			result, err := h.openAPIImporter.Import(ctx, *entry.OpenAPIConfig)
			if err != nil {
				errs = append(errs, fmt.Errorf("failed to import OpenAPI schema for catalog entry %s: %w", entry.Name, err))
				continue
			}
			// Preview destination status is advisory. ValidateManifest below
			// rejects invalid destinations before the entry can be applied.
			entry.OpenAPIConfig.Schema = &types.OpenAPISchema{Raw: result.Schema}
		}
		if err := catalogvalidation.ValidateManifest(ctx, entry, catalogvalidation.ValidationOptions{
			MCP:        validationOptions,
			MCPBackend: h.mcpBackend,
			GitManaged: catalogEntry.IsGitManaged(),
		}); err != nil {
			errs = append(errs, fmt.Errorf("failed to validate catalog entry %s: %w", entry.Name, err))
			continue
		}
		catalogEntry.Spec.Manifest = entry

		objs = append(objs, &catalogEntry)
	}

	return objs, versionSkippedRefs, duplicateKeys, errors.Join(errs...)
}

// inObotVersionRange reports whether a catalog item applies to the running Obot version. Only the
// version bounds are decoded, so items for other Obot versions are excluded before validation that
// depends on this version's runtimes and configuration fields.
func inObotVersionRange(item json.RawMessage, kind string) (bool, error) {
	bounds, err := catalogvalidation.DecodeObotVersionBounds(item)
	if err != nil {
		return false, fmt.Errorf("invalid %s: %w", strings.TrimSpace(kind+" "+bounds.Name), err)
	}
	if !bounds.InCurrentRange() {
		slog.Info("Skipping "+kind+" outside supported Obot version range", "entry", bounds.Name, "minObotVersion", bounds.MinObotVersion, "maxObotVersion", bounds.MaxObotVersion, "obotVersion", version.Tag)
		return false, nil
	}
	return true, nil
}

func readCatalogManifests[T any](ctx context.Context, httpClient *http.Client, sourceURL, token string, maxRepoSizeMB int) ([]T, error) {
	if strings.HasPrefix(sourceURL, "http://") || strings.HasPrefix(sourceURL, "https://") {
		if git.IsGitRepoURL(sourceURL) {
			entries, err := readGitCatalogEntries[T](ctx, sourceURL, token, maxRepoSizeMB)
			if err != nil {
				return entries, fmt.Errorf("failed to read git catalog %s: %w", sourceURL, err)
			}
			return entries, nil
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, http.NoBody)
		if err != nil {
			return nil, fmt.Errorf("failed to create request for catalog %s: %w", sourceURL, err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("failed to read catalog %s: %w", sourceURL, err)
		}
		defer resp.Body.Close()

		contents, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, fmt.Errorf("failed to read catalog %s: %w", sourceURL, err)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("unexpected status when reading catalog %s: %s", sourceURL, string(contents))
		}

		entries, err := decodeCatalogManifestList[T](contents)
		if err != nil {
			return nil, fmt.Errorf("failed to decode catalog %s: %w", sourceURL, err)
		}
		return entries, nil
	}

	fileInfo, err := os.Stat(sourceURL)
	if err != nil {
		return nil, fmt.Errorf("failed to stat catalog %s: %w", sourceURL, err)
	}
	if fileInfo.IsDir() {
		entries, err := readCatalogDirectory[T](sourceURL)
		if err != nil {
			return entries, fmt.Errorf("failed to read catalog %s: %w", sourceURL, err)
		}
		return entries, nil
	}

	contents, err := os.ReadFile(sourceURL)
	if err != nil {
		return nil, fmt.Errorf("failed to read catalog %s: %w", sourceURL, err)
	}

	entries, err := decodeCatalogManifestList[T](contents)
	if err != nil {
		return nil, fmt.Errorf("failed to decode catalog %s: %w", sourceURL, err)
	}
	return entries, nil
}

func decodeCatalogManifestList[T any](contents []byte) ([]T, error) {
	// Strict decoding into any rejects duplicate keys without rejecting unknown fields.
	var shape any
	if err := yaml.UnmarshalStrict(contents, &shape); err != nil {
		return nil, err
	}

	// Decode through JSON tags and retain scalar-to-string conversions.
	var entries []T
	if err := yaml.Unmarshal(contents, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func readCatalogDirectory[T any](catalog string) ([]T, error) {
	files, err := catalogvalidation.WalkCatalogFiles(catalog)
	if err != nil {
		return nil, fmt.Errorf("failed to walk repository files: %w", err)
	}

	var entries []T
	var errs []error
	for path, walkErr := range files {
		if walkErr != nil {
			return nil, fmt.Errorf("failed to walk repository files: %w", walkErr)
		}
		fileEntries, _, err := catalogvalidation.DecodeCatalogFile[T](path)
		if err == nil {
			entries = append(entries, fileEntries...)
			continue
		}
		slog.Warn("Skipping invalid catalog file", "path", path, "error", err)
		errs = append(errs, fmt.Errorf("%s: %w", path, err))
	}
	// Preserve partial results and report the incomplete source so sync does not
	// mistake skipped files for upstream deletions.
	return entries, errors.Join(errs...)
}

func (h *Handler) SetUpDefaultMCPCatalog(ctx context.Context, c kclient.Client) error {
	var existing v1.MCPCatalog
	if err := c.Get(ctx, router.Key(system.DefaultNamespace, system.DefaultCatalog), &existing); err == nil {
		if i := slices.IndexFunc(existing.Spec.SourceURLs, func(url string) bool {
			return url == "https://github.com/obot-platform/mcp-catalog"
		}); i >= 0 {
			// Without a default path, as in air-gap mode, drop the old source rather than leave an empty one.
			if h.defaultCatalogPath == "" {
				existing.Spec.SourceURLs = slices.Delete(existing.Spec.SourceURLs, i, i+1)
			} else {
				existing.Spec.SourceURLs[i] = h.defaultCatalogPath
			}
			// Resync now so entries do not keep reporting the old source until the hourly sync.
			if existing.Annotations == nil {
				existing.Annotations = make(map[string]string, 1)
			}
			existing.Annotations[v1.MCPCatalogSyncAnnotation] = "true"
			if err := c.Update(ctx, &existing); err != nil {
				return fmt.Errorf("failed to migrate default catalog: %w", err)
			}
			slog.Info("Migrated default MCP catalog source URL", "catalog", existing.Name, "source", h.defaultCatalogPath)
		}

		return nil
	} else if !apierrors.IsNotFound(err) {
		return err
	}

	var sourceURLs []string
	if h.defaultCatalogPath != "" {
		sourceURLs = append(sourceURLs, h.defaultCatalogPath)
	}

	if err := c.Create(ctx, &v1.MCPCatalog{
		Name:      system.DefaultCatalog,
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPCatalogSpec{
			DisplayName: "Default",
			SourceURLs:  sourceURLs,
		},
	}); err != nil {
		return fmt.Errorf("failed to create default catalog: %w", err)
	}
	slog.Info("Created default MCP catalog", "catalog", system.DefaultCatalog, "sources", len(sourceURLs))

	return nil
}

func (h *Handler) SetUpDefaultSystemMCPCatalog(ctx context.Context, c kclient.Client) error {
	var existing v1.SystemMCPCatalog
	if err := c.Get(ctx, router.Key(system.DefaultNamespace, system.DefaultCatalog), &existing); err == nil {
		if i := slices.IndexFunc(existing.Spec.SourceURLs, func(url string) bool {
			return url == "https://github.com/obot-platform/system-mcp-catalog"
		}); i >= 0 {
			if h.defaultSystemCatalogPath == "" {
				existing.Spec.SourceURLs = slices.Delete(existing.Spec.SourceURLs, i, i+1)
			} else {
				existing.Spec.SourceURLs[i] = h.defaultSystemCatalogPath
			}
			// Resync now so entries do not keep reporting the old source until the hourly sync.
			if existing.Annotations == nil {
				existing.Annotations = make(map[string]string, 1)
			}
			existing.Annotations[v1.SystemMCPCatalogSyncAnnotation] = "true"
			if err := c.Update(ctx, &existing); err != nil {
				return fmt.Errorf("failed to migrate default system catalog: %w", err)
			}
			slog.Info("Migrated default system MCP catalog source URL", "catalog", existing.Name, "source", h.defaultSystemCatalogPath)
		}

		return nil
	} else if !apierrors.IsNotFound(err) {
		return err
	}

	var sourceURLs []string
	if h.defaultSystemCatalogPath != "" {
		sourceURLs = append(sourceURLs, h.defaultSystemCatalogPath)
	}

	if err := c.Create(ctx, &v1.SystemMCPCatalog{
		Name:      system.DefaultCatalog,
		Namespace: system.DefaultNamespace,
		Spec: v1.SystemMCPCatalogSpec{
			DisplayName: "Default",
			SourceURLs:  sourceURLs,
		},
	}); err != nil {
		return fmt.Errorf("failed to create default system MCP catalog: %w", err)
	}
	slog.Info("Created default system MCP catalog", "catalog", system.DefaultCatalog, "sources", len(sourceURLs))

	return nil
}

// DeleteUnauthorizedMCPServersForCatalog is a handler that deletes MCP servers that are no longer authorized to exist
// for the given catalog. This can happen whenever AccessControlRules change.
// It does not delete MCPServerInstances, since those have a delete ref to their MCPServer, and will be deleted automatically.
func (h *Handler) DeleteUnauthorizedMCPServersForCatalog(req router.Request, _ router.Response) error {
	// List AccessControlRules so that this handler gets triggered any time one of them changes.
	if err := req.List(&v1.AccessControlRuleList{}, &kclient.ListOptions{
		Namespace:     req.Object.GetNamespace(),
		FieldSelector: fields.OneTermEqualSelector("spec.mcpCatalogID", req.Object.GetName()),
	}); err != nil {
		return fmt.Errorf("failed to list access control rules: %w", err)
	}

	var mcpCatalogEntries v1.MCPServerCatalogEntryList
	if err := req.List(&mcpCatalogEntries, &kclient.ListOptions{
		Namespace:     req.Object.GetNamespace(),
		FieldSelector: fields.OneTermEqualSelector("spec.mcpCatalogName", req.Object.GetName()),
	}); err != nil {
		return fmt.Errorf("failed to list MCP catalog entries: %w", err)
	}

	usersCache := map[string]*userInfo{}
	for _, entry := range mcpCatalogEntries.Items {
		var mcpServers v1.MCPServerList
		err := req.List(&mcpServers, &kclient.ListOptions{
			Namespace:     req.Object.GetNamespace(),
			FieldSelector: fields.OneTermEqualSelector("spec.mcpServerCatalogEntryName", entry.Name),
		})
		if err != nil {
			return fmt.Errorf("failed to list MCP servers: %w", err)
		}
		// Iterate through each MCPServer and make sure it is still allowed to exist.
		for _, server := range mcpServers.Items {
			if !server.DeletionTimestamp.IsZero() || !server.Spec.IsSingleUser() || server.Spec.VMCPComponentID != "" {
				// We don't need to check multi-user servers nor servers associated to vMCPs.
				continue
			}
			if skipAgentOwner("MCPServer", server.Name, server.Spec.UserID) {
				continue
			}

			user := usersCache[server.Spec.UserID]
			if user == nil {
				user, err = h.getUserInfoForAccessControl(req.Ctx, server.Spec.UserID)
				if err != nil {
					return fmt.Errorf("failed to get user info for %s: %w", server.Spec.UserID, err)
				}

				usersCache[server.Spec.UserID] = user
			}

			hasAccess, err := h.accessControlRuleHelper.UserHasAccessToMCPServerCatalogEntryInCatalog(user, server.Spec.MCPServerCatalogEntryName, entry.Spec.MCPCatalogName)
			if err != nil {
				return fmt.Errorf("failed to check if user %s has access to catalog entry %s: %w", server.Spec.UserID, server.Spec.MCPServerCatalogEntryName, err)
			}

			if !hasAccess && server.Spec.CompositeName == "" {
				// The rule helper reads an index fed by a watch, which can lag behind a rule
				// created moments ago. Confirm against the stored rules before deleting, so a
				// server created right after its rule isn't deleted when another rule changes.
				if granted, err := storedRulesGrantCatalogEntry(req, user, server.Spec.MCPServerCatalogEntryName, entry.Spec.MCPCatalogName); err != nil {
					return fmt.Errorf("failed to confirm access for user %s to catalog entry %s: %w", server.Spec.UserID, server.Spec.MCPServerCatalogEntryName, err)
				} else if granted {
					continue
				}
				slog.Info("Deleting MCP server because it is no longer authorized to exist", "server", server.Name)
				if err := req.Delete(&server); err != nil {
					return fmt.Errorf("failed to delete MCP server %s: %w", server.Name, err)
				}
			}
		}
	}

	return nil
}

// storedRulesGrantCatalogEntry reports whether an access control rule read from storage, not
// from the rule helper's index, lets user use a catalog entry in a catalog.
func storedRulesGrantCatalogEntry(req router.Request, user kuser.Info, entryName, catalogID string) (bool, error) {
	var rules v1.AccessControlRuleList
	if err := req.List(untriggered.UncachedList(&rules), &kclient.ListOptions{
		Namespace:     req.Object.GetNamespace(),
		FieldSelector: fields.OneTermEqualSelector("spec.mcpCatalogID", catalogID),
	}); err != nil {
		return false, err
	}
	covering := slices.DeleteFunc(rules.Items, func(rule v1.AccessControlRule) bool {
		return !rule.DeletionTimestamp.IsZero() || rule.Spec.MCPCatalogID != catalogID ||
			!slices.ContainsFunc(rule.Spec.Manifest.Resources, func(r types.Resource) bool {
				return r.Type == types.ResourceTypeSelector && r.ID == "*" ||
					r.Type == types.ResourceTypeMCPServerCatalogEntry && r.ID == entryName
			})
	})
	// Subjects match as they do in accesscontrolrule.Helper, which agents never match.
	return accesscontrolrule.UserMatchesRules(user, covering), nil
}

// DeleteUnauthorizedMCPServersForWorkspace is a handler that deletes MCP servers that are no longer authorized to exist
// for the given workspace. This can happen whenever AccessControlRules change.
// It does not delete MCPServerInstances, since those have a delete ref to their MCPServer, and will be deleted automatically.
func (h *Handler) DeleteUnauthorizedMCPServersForWorkspace(req router.Request, _ router.Response) error {
	// List AccessControlRules so that this handler gets triggered any time one of them changes.
	if err := req.List(&v1.AccessControlRuleList{}, &kclient.ListOptions{
		Namespace:     req.Object.GetNamespace(),
		FieldSelector: fields.OneTermEqualSelector("spec.powerUserWorkspaceID", req.Object.GetName()),
	}); err != nil {
		return fmt.Errorf("failed to list access control rules: %w", err)
	}

	var mcpCatalogEntries v1.MCPServerCatalogEntryList
	if err := req.List(&mcpCatalogEntries, &kclient.ListOptions{
		Namespace:     req.Object.GetNamespace(),
		FieldSelector: fields.OneTermEqualSelector("spec.powerUserWorkspaceID", req.Object.GetName()),
	}); err != nil {
		return fmt.Errorf("failed to list MCP catalog entries: %w", err)
	}

	usersCache := map[string]*userInfo{}
	for _, entry := range mcpCatalogEntries.Items {
		var mcpServers v1.MCPServerList
		err := req.List(&mcpServers, &kclient.ListOptions{
			Namespace:     req.Object.GetNamespace(),
			FieldSelector: fields.OneTermEqualSelector("spec.mcpServerCatalogEntryName", entry.Name),
		})
		if err != nil {
			return fmt.Errorf("failed to list MCP servers: %w", err)
		}

		// Iterate through each MCPServer and make sure it is still allowed to exist.
		for _, server := range mcpServers.Items {
			if !server.DeletionTimestamp.IsZero() || server.Spec.VMCPComponentID != "" {
				// We don't need to check access for servers that are being deleted or have a VMCP component ID.
				continue
			}
			if skipAgentOwner("MCPServer", server.Name, server.Spec.UserID) {
				continue
			}

			user := usersCache[server.Spec.UserID]
			if user == nil {
				user, err = h.getUserInfoForAccessControl(req.Ctx, server.Spec.UserID)
				if err != nil {
					return fmt.Errorf("failed to get user info for %s: %w", server.Spec.UserID, err)
				}

				usersCache[server.Spec.UserID] = user
			}

			if server.Spec.PowerUserWorkspaceID != "" {
				// For multi-user servers in a PowerUserWorkspace, make sure that the user on that workspace is a PowerUserPlus, and not a normal PowerUser
				if !user.role.HasRole(types.RolePowerUserPlus) {
					slog.Info("Deleting multi-user MCP server because its owner is no longer a PowerUserPlus", "server", server.Name)
					if err := req.Delete(&server); err != nil {
						return fmt.Errorf("failed to delete MCP server %s: %w", server.Name, err)
					}
				}

				continue
			}

			hasAccess, err := h.accessControlRuleHelper.UserHasAccessToMCPServerCatalogEntryInWorkspace(req.Ctx, user, server.Spec.MCPServerCatalogEntryName, entry.Spec.PowerUserWorkspaceID)
			if err != nil {
				return fmt.Errorf("failed to check if user %s has access to catalog entry %s in workspace %s: %w", server.Spec.UserID, server.Spec.MCPServerCatalogEntryName, entry.Spec.PowerUserWorkspaceID, err)
			}

			if !hasAccess {
				slog.Info("Deleting MCP server because it is no longer authorized to exist", "server", server.Name)
				if err := req.Delete(&server); err != nil {
					return fmt.Errorf("failed to delete MCP server %s: %w", server.Name, err)
				}
			}
		}
	}

	return nil
}

// DeleteUnauthorizedMCPServerInstancesForCatalog is a handler that deletes MCPServerInstances that point to multi-user MCPServers created by the admin,
// where the user who owns the MCPServerInstance is no longer authorized to use the MCPServer.
// This can happen whenever AccessControlRules change.
func (h *Handler) DeleteUnauthorizedMCPServerInstancesForCatalog(req router.Request, _ router.Response) error {
	// List AccessControlRules so that this handler gets triggered any time one of them changes.
	if err := req.List(&v1.AccessControlRuleList{}, &kclient.ListOptions{
		Namespace:     req.Object.GetNamespace(),
		FieldSelector: fields.OneTermEqualSelector("spec.mcpCatalogID", req.Object.GetName()),
	}); err != nil {
		return fmt.Errorf("failed to list access control rules: %w", err)
	}

	var mcpServers v1.MCPServerList
	err := req.List(&mcpServers, &kclient.ListOptions{
		Namespace:     req.Object.GetNamespace(),
		FieldSelector: fields.OneTermEqualSelector("spec.mcpCatalogID", req.Object.GetName()),
	})
	if err != nil {
		return fmt.Errorf("failed to list MCP servers: %w", err)
	}

	userCache := map[string]*userInfo{}
	for _, server := range mcpServers.Items {
		var mcpServerInstances v1.MCPServerInstanceList
		err = req.List(&mcpServerInstances, &kclient.ListOptions{
			Namespace:     req.Object.GetNamespace(),
			FieldSelector: fields.OneTermEqualSelector("spec.mcpServerName", server.Name),
		})
		if err != nil {
			return fmt.Errorf("failed to list MCP server instances: %w", err)
		}

		// Iterate through each MCPServerInstance and make sure it is still allowed to exist.
		for _, instance := range mcpServerInstances.Items {
			if !instance.DeletionTimestamp.IsZero() || instance.Spec.VMCPComponentID != "" {
				// We don't need to check instances that are being deleted nor ones
				// associated to a vMCP.
				continue
			}
			if skipAgentOwner("MCPServerInstance", instance.Name, instance.Spec.UserID) {
				continue
			}

			user := userCache[instance.Spec.UserID]
			if user == nil {
				user, err = h.getUserInfoForAccessControl(req.Ctx, instance.Spec.UserID)
				if err != nil {
					return fmt.Errorf("failed to get user %s: %w", instance.Spec.UserID, err)
				}

				userCache[instance.Spec.UserID] = user
			}

			hasAccess, err := h.accessControlRuleHelper.UserHasAccessToMCPServerInCatalog(user, instance.Spec.MCPServerName, server.Spec.MCPCatalogID)
			if err != nil {
				return fmt.Errorf("failed to check if user %s has access to MCP server %s: %w", instance.Spec.UserID, instance.Spec.MCPServerName, err)
			}

			if !hasAccess && instance.Spec.CompositeName == "" {
				slog.Info("Deleting MCPServerInstance because it is no longer authorized to exist", "instance", instance.Name)
				if err := req.Delete(&instance); err != nil {
					return fmt.Errorf("failed to delete MCPServerInstance %s: %w", instance.Name, err)
				}
			}
		}
	}

	return nil
}

// DeleteUnauthorizedMCPServerInstancesForWorkspace is a handler that deletes MCPServerInstances that point to multi-user MCPServers created by the admin,
// where the user who owns the MCPServerInstance is no longer authorized to use the MCPServer.
// This can happen whenever AccessControlRules change.
func (h *Handler) DeleteUnauthorizedMCPServerInstancesForWorkspace(req router.Request, _ router.Response) error {
	// List AccessControlRules so that this handler gets triggered any time one of them changes.
	if err := req.List(&v1.AccessControlRuleList{}, &kclient.ListOptions{
		Namespace:     req.Object.GetNamespace(),
		FieldSelector: fields.OneTermEqualSelector("spec.powerUserWorkspaceID", req.Object.GetName()),
	}); err != nil {
		return fmt.Errorf("failed to list access control rules: %w", err)
	}

	var mcpServers v1.MCPServerList
	err := req.List(&mcpServers, &kclient.ListOptions{
		Namespace:     req.Object.GetNamespace(),
		FieldSelector: fields.OneTermEqualSelector("spec.powerUserWorkspaceID", req.Object.GetName()),
	})
	if err != nil {
		return fmt.Errorf("failed to list MCP servers: %w", err)
	}

	userCache := map[string]*userInfo{}
	for _, server := range mcpServers.Items {
		var mcpServerInstances v1.MCPServerInstanceList
		err = req.List(&mcpServerInstances, &kclient.ListOptions{
			Namespace:     req.Object.GetNamespace(),
			FieldSelector: fields.OneTermEqualSelector("spec.mcpServerName", server.Name),
		})
		if err != nil {
			return fmt.Errorf("failed to list MCP server instances: %w", err)
		}

		// Iterate through each MCPServerInstance and make sure it is still allowed to exist.
		for _, instance := range mcpServerInstances.Items {
			if !instance.DeletionTimestamp.IsZero() || instance.Spec.VMCPComponentID != "" {
				// We don't need to check instances that are being deleted
				// nor instances associated to a vMCP.
				continue
			}
			if skipAgentOwner("MCPServerInstance", instance.Name, instance.Spec.UserID) {
				continue
			}

			user := userCache[instance.Spec.UserID]
			if user == nil {
				user, err = h.getUserInfoForAccessControl(req.Ctx, instance.Spec.UserID)
				if err != nil {
					return fmt.Errorf("failed to get user %s: %w", instance.Spec.UserID, err)
				}

				userCache[instance.Spec.UserID] = user
			}

			hasAccess, err := h.accessControlRuleHelper.UserHasAccessToMCPServerInWorkspace(user, instance.Spec.MCPServerName, server.Spec.PowerUserWorkspaceID, server.Spec.UserID)
			if err != nil {
				return fmt.Errorf("failed to check if user %s has access to MCP server %s: %w", instance.Spec.UserID, instance.Spec.MCPServerName, err)
			}

			if !hasAccess && instance.Spec.CompositeName == "" {
				slog.Info("Deleting MCPServerInstance because it is no longer authorized to exist", "instance", instance.Name)
				if err := req.Delete(&instance); err != nil {
					return fmt.Errorf("failed to delete MCPServerInstance %s: %w", instance.Name, err)
				}
			}
		}
	}

	return nil
}

// skipAgentOwner reports whether an MCP server or connection is owned by an agent, and logs that it was skipped.
// Agents own only vMCP component servers and connections, which are skipped before this, so an agent owner here breaks
// that invariant; looking it up as a user would fail on every retry and leave the rest of the loop unchecked.
func skipAgentOwner(kind, name, owner string) bool {
	if _, ok := principal.ParseAgent(owner); !ok {
		return false
	}
	slog.Warn("Skipping access check of agent-owned MCP resource outside a vMCP", "kind", kind, "name", name, "owner", owner)
	return true
}

// getUserInfoForAccessControl gets user info needed for access control checks
func (h *Handler) getUserInfoForAccessControl(ctx context.Context, userID string) (*userInfo, error) {
	gatewayUser, err := h.gatewayClient.UserByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to get user %s: %w", userID, err)
	}

	// Get all provider auth groups for the user.
	groupIDs, err := h.gatewayClient.ListGroupIDsForUser(ctx, gatewayUser.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to list user group IDs: %w", err)
	}
	effectiveRole, err := h.gatewayClient.ResolveUserEffectiveRole(ctx, gatewayUser, groupIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve effective user role: %w", err)
	}

	extra := map[string][]string{
		// Omit the auth provider namespace and name since groupIDs may include groups from multiple auth providers.
		"auth_provider_groups": groupIDs,
		"obot_groups":          effectiveRole.Groups(),
	}
	// Record the kind, as the authenticators of users do, so that this principal is read as the user it is
	// (principal.FromUserInfo) wherever it is evaluated, rather than as no one.
	principal.RecordKind(extra, types.PrincipalKindUser)

	return &userInfo{
		Info: &kuser.DefaultInfo{
			Name:   gatewayUser.Username,
			UID:    fmt.Sprintf("%d", gatewayUser.ID),
			Groups: effectiveRole.Groups(),
			Extra:  extra,
		},
		role: effectiveRole,
	}, nil
}
