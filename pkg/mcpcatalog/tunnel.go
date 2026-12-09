package mcpcatalog

import (
	"context"
	"fmt"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/tunnel"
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
