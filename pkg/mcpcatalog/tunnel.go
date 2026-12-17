package mcpcatalog

import (
	"context"
	"fmt"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/tunnel"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// ManifestWithTunnel validates the approved URL and projects the tunnel ID
// onto a copy so the Git definition stays independent of the assignment.
func ManifestWithTunnel(ctx context.Context, client kclient.Client, manifest types.MCPServerCatalogEntryManifest, tunnelName, expectedURL string) (types.MCPServerCatalogEntryManifest, error) {
	if manifest.Runtime != types.RuntimeRemote || manifest.RemoteConfig == nil || manifest.RemoteConfig.FixedURL == "" {
		return manifest, tunnel.Invalid(fmt.Errorf("tunnel assignments require a synced remote entry with a literal fixed URL"))
	}
	if expectedURL != manifest.RemoteConfig.FixedURL {
		return manifest, tunnel.Invalid(fmt.Errorf("expectedURL must match the current Git catalog entry fixedURL"))
	}
	effective := manifest
	remote := *manifest.RemoteConfig
	remote.TunnelName = tunnelName
	effective.RemoteConfig = &remote
	if err := (mcp.RemoteValidator{}).ValidateCatalogConfig(ctx, effective); err != nil {
		// With a tunnel set the validator checks the entry's shape only, never the network.
		return manifest, tunnel.Invalid(err)
	}
	if err := tunnel.ValidateReference(ctx, client, tunnelName, expectedURL); err != nil {
		return manifest, err
	}
	return effective, nil
}

// EffectiveManifest applies only the approval for this Git entry. During
// sync, desired contains the incoming definition and saved holds admin state.
func EffectiveManifest(ctx context.Context, client kclient.Client, desired, saved *v1.MCPServerCatalogEntry) (types.MCPServerCatalogEntryManifest, error) {
	manifest := desired.Spec.Manifest
	assignment := saved.Spec.TunnelAssignment
	if assignment == nil || !desired.IsGitManaged() || !saved.IsGitManaged() ||
		desired.Spec.MCPCatalogName != saved.Spec.MCPCatalogName ||
		assignment.SourceURL != desired.Spec.SourceURL || assignment.EntryKey != manifest.EntryKey {
		return manifest, nil
	}
	var catalog v1.MCPCatalog
	if err := client.Get(ctx, kclient.ObjectKey{Namespace: saved.Namespace, Name: saved.Spec.MCPCatalogName}, &catalog); apierrors.IsNotFound(err) {
		return manifest, nil
	} else if err != nil {
		return manifest, err
	}
	if catalog.CurrentTunnelAssignment(saved) == nil {
		return manifest, nil
	}
	return ManifestWithTunnel(ctx, client, manifest, assignment.TunnelName, assignment.ExpectedURL)
}

// ComponentManifest returns the manifest that a vMCP component built from entry deploys, given the manifest deployed now
// (nil for a new component).
//
// The assignment is found by entry's source URL and entry key, the way catalog sync finds it for Git-managed vMCPs, not
// on entry itself: a manually managed vMCP keeps pointing at the object it was built from, and a Git rename moves the
// assignment to the replacement and detaches or deletes the old object. Following the key keeps the tunnel through the
// rename, and still drops it when an administrator clears the assignment.
//
// An entry Git removed is detached, and no object holds its key anymore, so nothing can assign it a tunnel. Its component
// keeps the tunnel it deploys, checked again so that a tunnel that no longer allows the URL is reported instead of kept.
// While Git still defines the key, the replacement's assignment, or its absence, decides, with one exception: a detached
// entry's URL is frozen, so a replacement assignment that approves a different URL, after Git also changed it, cannot
// apply to it. That component keeps the route it deploys, the same way, until it is pointed at the replacement.
func ComponentManifest(ctx context.Context, client kclient.Client, entry *v1.MCPServerCatalogEntry, deployed *types.MCPServerCatalogEntryManifest) (types.MCPServerCatalogEntryManifest, error) {
	manifest := entry.Spec.Manifest
	assignment, defined, err := assignmentForSourceEntry(ctx, client, entry)
	if err != nil {
		return manifest, err
	}
	frozenURLDiffers := entry.Spec.Detached && assignment != nil && manifest.RemoteConfig != nil && assignment.ExpectedURL != manifest.RemoteConfig.FixedURL
	if assignment != nil && !frozenURLDiffers {
		return ManifestWithTunnel(ctx, client, manifest, assignment.TunnelName, assignment.ExpectedURL)
	}
	if entry.Spec.Detached && (!defined || frozenURLDiffers) && deployed != nil && deployed.RemoteConfig != nil && deployed.RemoteConfig.TunnelName != "" {
		return ManifestWithTunnel(ctx, client, manifest, deployed.RemoteConfig.TunnelName, deployed.RemoteConfig.FixedURL)
	}
	return manifest, nil
}

// assignmentForSourceEntry returns the current tunnel assignment for entry's source URL and entry key, held by entry or
// by the object that replaced it, and whether a Git-managed object defines that key. An assignment entry holds itself is
// used without listing the catalog, as catalog sync prefers the component's own entry. Otherwise, two objects hold one
// only while sync moves it after a rename, and the replacement, created last, is the one the assignment API resolves to
// (ResolveSourceEntry).
func assignmentForSourceEntry(ctx context.Context, client kclient.Client, entry *v1.MCPServerCatalogEntry) (assignment *v1.CatalogEntryTunnelAssignment, defined bool, err error) {
	if entry.Spec.SourceURL == "" || entry.Spec.Manifest.EntryKey == "" || entry.Spec.MCPCatalogName == "" {
		return nil, false, nil
	}
	var catalog v1.MCPCatalog
	if err := client.Get(ctx, kclient.ObjectKey{Namespace: entry.Namespace, Name: entry.Spec.MCPCatalogName}, &catalog); apierrors.IsNotFound(err) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	if entry.IsGitManaged() {
		if own := catalog.CurrentTunnelAssignment(entry); own != nil {
			return own, true, nil
		}
	}
	var entries v1.MCPServerCatalogEntryList
	if err := client.List(ctx, &entries, kclient.InNamespace(catalog.Namespace), kclient.MatchingFields{"spec.mcpCatalogName": catalog.Name}); err != nil {
		return nil, false, err
	}
	var holder *v1.MCPServerCatalogEntry
	for i := range entries.Items {
		candidate := &entries.Items[i]
		if candidate.IsGitManaged() && candidate.Spec.SourceURL == entry.Spec.SourceURL && candidate.Spec.Manifest.EntryKey == entry.Spec.Manifest.EntryKey {
			defined = true
		}
		current := catalog.CurrentTunnelAssignment(candidate)
		if current == nil || current.SourceURL != entry.Spec.SourceURL || current.EntryKey != entry.Spec.Manifest.EntryKey {
			continue
		}
		if holder == nil || candidate.CreationTimestamp.After(holder.CreationTimestamp.Time) {
			holder, assignment = candidate, current
		}
	}
	return assignment, defined, nil
}
