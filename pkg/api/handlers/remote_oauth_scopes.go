package handlers

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcp"
)

func (h *MCPCatalogHandler) QueryOAuthScopes(req api.Context) error {
	var input struct {
		URL        string `json:"url"`
		TunnelName string `json:"tunnelName"`
	}
	if err := req.Read(&input); err != nil {
		return err
	}
	u, err := url.Parse(strings.TrimSpace(input.URL))
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Fragment != "" {
		return types.NewErrBadRequest("enter a complete HTTP or HTTPS MCP server URL")
	}
	ctx, cancel := context.WithTimeout(req.Context(), 15*time.Second)
	defer cancel()
	server := mcp.ServerConfig{URL: u.String(), TunnelName: input.TunnelName}
	if server.TunnelName == "" {
		if err := mcp.ValidateRemoteMCPURL(ctx, server.URL, h.sessionManager.RemoteMCPURLValidationConfig()); err != nil {
			return types.NewErrBadRequest("invalid MCP server URL: %v", err)
		}
	}
	client, err := h.sessionManager.OAuthClientForServer(server)
	if err != nil {
		return err
	}
	scopes, err := mcp.QueryOAuthScopes(ctx, client, server)
	if err != nil {
		return types.NewErrBadRequest("could not discover OAuth scopes: %v", err)
	}
	return req.Write(map[string][]string{"scopes": scopes})
}
