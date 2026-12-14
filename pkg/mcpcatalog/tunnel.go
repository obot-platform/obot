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

// StoredEntryRoute returns the route ("direct" or a tunnel name) that the stored catalog entry named name defines
// itself, before any tunnel assignment is projected onto it, and whether there is such an entry with a remote config.
// A Git-managed entry can never name a tunnel, so for one with an assignment this is "direct" even while vMCP
// snapshots use the assigned tunnel.
func StoredEntryRoute(ctx context.Context, client kclient.Client, namespace, name string) (string, bool, error) {
	if name == "" {
		return "", false, nil
	}
	var entry v1.MCPServerCatalogEntry
	if err := client.Get(ctx, kclient.ObjectKey{Namespace: namespace, Name: name}, &entry); apierrors.IsNotFound(err) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	remote := entry.Spec.Manifest.RemoteConfig
	if remote == nil {
		return "", false, nil
	}
	if remote.TunnelName == "" {
		return "direct", true, nil
	}
	return remote.TunnelName, true, nil
}
