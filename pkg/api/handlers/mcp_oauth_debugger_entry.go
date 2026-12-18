package handlers

import (
	"cmp"
	"context"
	"fmt"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/mcpcatalog"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/obot-platform/obot/pkg/utils"
)

// The entry-scoped OAuth debugger runs against a temporary instance of a catalog entry, like tool previews do, so
// troubleshooting never depends on someone's deployment. It stores nothing: every step carries the configuration
// and rebuilds the instance from it. The only state between steps is the debugger's pending OAuth state.

// DiscoverOAuthDebuggerEntryMetadata discovers the OAuth metadata of a temporary instance of a catalog entry.
func (m *MCPHandler) DiscoverOAuthDebuggerEntryMetadata(req api.Context) error {
	server, serverConfig, _, err := m.oauthDebuggerEntry(req)
	if err != nil {
		return err
	}

	metadata, err := m.discoverOAuthDebuggerMetadata(req.Context(), server, serverConfig)
	if err != nil {
		return err
	}
	return req.Write(convertOAuthMetadata(metadata))
}

// RegisterOAuthDebuggerEntryClient registers an OAuth client for a temporary instance of a catalog entry.
func (m *MCPHandler) RegisterOAuthDebuggerEntryClient(req api.Context) error {
	server, serverConfig, _, err := m.oauthDebuggerEntry(req)
	if err != nil {
		return err
	}

	// The endpoints that receive client credentials come from this discovery, never from the browser.
	if server.Status.OAuthMetadata, err = m.discoverOAuthDebuggerMetadata(req.Context(), server, serverConfig); err != nil {
		return err
	}
	return m.registerOAuthDebuggerClientFor(req, server, serverConfig, false)
}

// GetOAuthDebuggerEntryAuthorizationURL returns the remote authorization URL for a temporary instance of a catalog entry.
func (m *MCPHandler) GetOAuthDebuggerEntryAuthorizationURL(req api.Context) error {
	server, _, input, err := m.oauthDebuggerEntry(req)
	if err != nil {
		return err
	}
	return writeOAuthDebuggerAuthorizationURL(req, server, input.State)
}

// ExchangeOAuthDebuggerEntryToken exchanges the authorization code for a temporary instance of a catalog entry.
// The token is not stored: nothing would use it.
func (m *MCPHandler) ExchangeOAuthDebuggerEntryToken(req api.Context) error {
	server, serverConfig, input, err := m.oauthDebuggerEntry(req)
	if err != nil {
		return err
	}
	return m.exchangeOAuthDebuggerToken(req, server, serverConfig, input.State, input.Code, false)
}

// oauthDebuggerEntry builds the temporary instance of the route's catalog entry from the request's configuration.
func (m *MCPHandler) oauthDebuggerEntry(req api.Context) (v1.MCPServer, mcp.ServerConfig, types.OAuthDebuggerEntryRequest, error) {
	var input types.OAuthDebuggerEntryRequest
	if err := req.Read(&input); err != nil {
		return v1.MCPServer{}, mcp.ServerConfig{}, input, types.NewErrBadRequest("failed to read request body: %v", err)
	}

	var entry v1.MCPServerCatalogEntry
	if err := req.Get(&entry, req.PathValue("entry_id")); err != nil {
		return v1.MCPServer{}, mcp.ServerConfig{}, input, err
	}
	// Unlike other workspace entry routes, a workspace route does not reach the catalog's entries.
	if entry.Spec.MCPCatalogName != req.PathValue("catalog_id") || entry.Spec.PowerUserWorkspaceID != req.PathValue("workspace_id") {
		return v1.MCPServer{}, mcp.ServerConfig{}, input, types.NewErrNotFound("MCP server catalog entry not found")
	}
	if entry.Spec.Manifest.Runtime != types.RuntimeRemote {
		return v1.MCPServer{}, mcp.ServerConfig{}, input, types.NewErrBadRequest("OAuth debugger only supports remote MCP servers")
	}

	// Debug the route that tool previews and vMCPs deploy, which includes a Git entry's approved tunnel assignment.
	// An invalid assignment is the caller's to fix, so it is a 400. A failed check is ours.
	manifest, err := mcpcatalog.EffectiveManifest(req.Context(), req.Storage, &entry, &entry)
	if tunnel.IsInvalidReference(err) {
		return v1.MCPServer{}, mcp.ServerConfig{}, input, types.NewErrBadRequest("invalid tunnel assignment: %v", err)
	} else if err != nil {
		return v1.MCPServer{}, mcp.ServerConfig{}, input, fmt.Errorf("check the tunnel assignment: %w", err)
	}

	validationOptions, err := ValidationOptionsWithResourceMaximums(req, m.mcpSessionManager)
	if err != nil {
		return v1.MCPServer{}, mcp.ServerConfig{}, input, err
	}
	server, serverConfig, err := tempServerAndConfig(
		req.Context(),
		req.Storage,
		req.LocalK8sClient,
		req.GatewayClient,
		req.ObotNamespace,
		m.secretBindingAllowedLabel,
		req.User.GetUID(),
		entry.Name,
		cmp.Or(entry.Spec.MCPCatalogName, entry.Spec.PowerUserWorkspaceID),
		manifest,
		input.Config,
		input.URL,
		m.serverURL,
		validationOptions,
	)
	if err != nil {
		return v1.MCPServer{}, mcp.ServerConfig{}, input, types.NewErrBadRequest("failed to create temporary server and config: %v", err)
	}

	// Pending OAuth state is bound to this name, so a state from another user, entry or server cannot be used here.
	server.Name = "oauth-debugger-" + utils.Digest(struct {
		UserID    string
		EntryName string
	}{
		UserID:    req.User.GetUID(),
		EntryName: entry.Name,
	})[:16]
	return server, serverConfig, input, nil
}

// discoverOAuthDebuggerMetadata discovers OAuth metadata the way MCP server metadata sync does.
func (m *MCPHandler) discoverOAuthDebuggerMetadata(ctx context.Context, server v1.MCPServer, serverConfig mcp.ServerConfig) (*v1.OAuthMetadata, error) {
	metadata, err := m.mcpSessionManager.GetOAuthMetadata(ctx, serverConfig,
		"Obot Test MCP OAuth Client", system.MCPOAuthCallbackURL(m.serverURL), mcp.RequiresStaticOAuth(server))
	if err != nil {
		return nil, types.NewErrBadRequest("failed to discover OAuth metadata: %v", err)
	}
	return mcp.OAuthMetadataStatus(metadata), nil
}
