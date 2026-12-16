//go:build integration

package adminmcp

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/tests/integration/harness"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

var (
	adminToolNames = []string{"search_mcp_catalog_entries", "get_mcp_catalog_entry", "search_users", "search_groups", "search_vmcps", "get_vmcp"}
)

func TestAdminMCPThroughVMCP(t *testing.T) {
	const (
		ownerEmail = "owner@integration.example.com"
		password   = "Admin-MCP-Integration-Passw0rd!"
		setupToken = "integration-setup-token-0123456789abcdef0123456789abcdef"
	)
	app, err := harness.StartApp(func(config *services.Config) {
		config.EnableAuthentication = true
		config.LocalAuthInitialOwnerEmail = ownerEmail
		config.LocalAuthInitialOwnerSetupToken = setupToken
		config.LocalAuthInitialOwnerSetupTokenExpirationHours = 1
		config.MCPAuditLogPersistIntervalSeconds = 1
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, app.Stop()) })
	require.NoError(t, harness.ActivateOwner(t.Context(), app.BaseURL, setupToken, password))

	owner := harness.NewSession(t)
	status, body := owner.SignIn(t, ownerEmail, password)
	require.Equal(t, http.StatusOK, status, body)
	require.Eventually(t, func() bool {
		status, _ := owner.Request(t, http.MethodGet, "/api/mcp-catalogs/"+system.DefaultCatalog, nil)
		return status == http.StatusOK
	}, 10*time.Second, 100*time.Millisecond)

	entry := owner.CreateMCPCatalogEntry(t, system.DefaultCatalog, types.MCPServerCatalogEntryManifest{
		Name:    "Admin MCP integration catalog entry",
		Runtime: types.RuntimeRemote,
		RemoteConfig: &types.RemoteCatalogConfig{
			FixedURL: "https://example.com/mcp",
		},
	})
	const defaultEntries = "/api/mcp-catalogs/" + system.DefaultCatalog + "/entries"
	var entries types.MCPServerCatalogEntryList
	var builtin types.MCPServerCatalogEntry
	require.Eventually(t, func() bool {
		owner.Get(t, defaultEntries+"?all=true", &entries)
		index := slices.IndexFunc(entries.Items, func(entry types.MCPServerCatalogEntry) bool {
			return entry.Manifest.Runtime == types.RuntimeBuiltin
		})
		if index == -1 {
			return false
		}
		builtin = entries.Items[index]
		return true
	}, 10*time.Second, 100*time.Millisecond)
	require.False(t, builtin.Editable)
	require.Empty(t, builtin.SourceURL)
	owner.Get(t, "/api/all-mcps/entries?minimal=true", &entries)
	require.Contains(t, entryIDs(entries), builtin.ID)
	entryPath := defaultEntries + "/" + builtin.ID
	var detail types.MCPServerCatalogEntry
	owner.Get(t, entryPath, &detail)
	require.Equal(t, builtin.ID, detail.ID)
	owner.Post(t, entryPath+"/generate-tool-previews?dryRun=true", nil, &detail)
	require.Equal(t, builtin.Manifest.ToolPreview, detail.Manifest.ToolPreview)
	status, body = owner.Request(t, http.MethodGet, entryPath+"/mcp-capacity", nil)
	require.Equal(t, http.StatusBadRequest, status, body)
	require.Contains(t, body, "capacity is only supported for hosted catalog entries")

	vmcp := owner.CreateSharedVMCP(t, types.VMCPManifest{
		DisplayName: "Admin MCP integration",
		Components: []types.VMCPComponent{{
			Name:                    builtin.Manifest.Name,
			MCPServerCatalogEntryID: builtin.ID,
		}},
		Profiles: []types.VMCPProfile{{
			Name: "Everyone",
			Subjects: []types.Subject{{
				Type: types.SubjectTypeSelector,
				ID:   "*",
			}},
			Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
		}},
	})

	previewPath := "/api/vmcps/" + vmcp.ID + "/components/" + vmcp.Components[0].ID + "/generate-tool-previews"
	owner.Post(t, previewPath, nil, &detail)
	require.Equal(t, builtin.Manifest.ToolPreview, detail.Manifest.ToolPreview)

	endpoint := app.BaseURL + "/mcp-connect/" + vmcp.ID
	anonymous := harness.New(t)
	status, _ = anonymous.Request(t, http.MethodGet, "/mcp-connect/"+vmcp.ID, nil)
	require.Equal(t, http.StatusUnauthorized, status)

	ownerClient := connect(t, owner, vmcp.ID, endpoint)
	tools, err := ownerClient.ListTools(t.Context(), nil)
	require.NoError(t, err)
	require.ElementsMatch(t, adminToolNames, toolNames(tools))
	i := slices.IndexFunc(tools.Tools, func(tool *mcp.Tool) bool { return tool.Name == "search_mcp_catalog_entries" })
	tool := tools.Tools[i]
	require.True(t, tool.Annotations.ReadOnlyHint)
	result, err := ownerClient.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Len(t, result.Content, 1)
	text, ok := result.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	require.Contains(t, text.Text, entry.ID)

	// Each lookup reaches its data through the gateway wiring, not only the catalog listing.
	require.Contains(t, callTool(t, ownerClient, "get_mcp_catalog_entry", map[string]any{"id": entry.ID}), entry.ID)
	require.Contains(t, callTool(t, ownerClient, "search_users", map[string]any{"query": ownerEmail}), ownerEmail)
	// Local auth does not list groups, so the configured provider yields none, but the search must succeed.
	require.Contains(t, callTool(t, ownerClient, "search_groups", nil), `"degraded":false`)
	require.Contains(t, callTool(t, ownerClient, "search_vmcps", nil), vmcp.ID)
	vmcpDetails := callTool(t, ownerClient, "get_vmcp", map[string]any{"id": vmcp.ID})
	require.Contains(t, vmcpDetails, vmcp.ID)
	require.Contains(t, vmcpDetails, builtin.ID)

	var logs types.AuditLogEventResponse
	require.Eventually(t, func() bool {
		owner.Get(t, "/api/mcp-audit-logs?event_type=mcp_call&mcp_id="+vmcp.ID+"&call_identifier="+tool.Name, &logs)
		// The row is persisted with the request before the response's status is merged in, and reads as unknown until then.
		return len(logs.Items) == 1 && logs.Items[0].Outcome.Status != types.AuditLogOutcomeStatusUnknown
	}, 10*time.Second, 200*time.Millisecond)
	var ownerUser types.User
	owner.Get(t, "/api/me", &ownerUser)
	event := logs.Items[0]
	require.Equal(t, ownerUser.ID, event.Actor.ID)
	require.Equal(t, "tools/call", event.Action.Operation)
	require.Equal(t, tool.Name, event.Action.Name)
	require.Equal(t, types.AuditLogTargetTypeMCPTool, event.Target.TargetType)
	require.NotNil(t, event.Target.Parent)
	require.Equal(t, vmcp.ID, event.Target.Parent.ID)
	require.Equal(t, types.AuditLogOutcomeStatusSuccess, event.Outcome.Status)

	var servers types.MCPServerList
	owner.Get(t, entryPath+"/servers", &servers)
	require.Len(t, servers.Items, 1)
	status, body = owner.Request(t, http.MethodPost, "/mcp-connect/"+servers.Items[0].ID, nil)
	require.Equal(t, http.StatusForbidden, status, body)

	var key struct {
		Key string `json:"key"`
	}
	owner.Post(t, "/api/api-keys", map[string]any{
		"name":         "Obot Admin MCP key test",
		"mcpServerIds": []string{vmcp.ID},
	}, &key)
	require.NotEmpty(t, key.Key)
	// A key reaches Obot Admin as it reaches any vMCP component, without API scope, and keeps its owner's role.
	keyClient := connectMCP(t, endpoint, oauth2.NewClient(t.Context(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: key.Key})))
	requireCatalogListing(t, keyClient, tool.Name, entry.ID, builtin.ID)

	const memberEmail = "member@integration.example.com"
	owner.Post(t, "/api/local-auth/users", map[string]any{
		"email":                 memberEmail,
		"password":              password,
		"requirePasswordChange": false,
	}, nil)
	member := harness.NewSession(t)
	status, body = member.SignIn(t, memberEmail, password)
	require.Equal(t, http.StatusOK, status, body)
	member.Get(t, "/api/all-mcps/entries", &entries)
	require.NotContains(t, entryIDs(entries), builtin.ID)
	status, _ = member.Request(t, http.MethodPost, "/api/vmcps?scope=personal", types.VMCPManifest{
		DisplayName: "Unauthorized Obot Admin vMCP",
		Components: []types.VMCPComponent{{
			Name:                    builtin.Manifest.Name,
			MCPServerCatalogEntryID: builtin.ID,
		}},
	})
	require.Equal(t, http.StatusForbidden, status)
	memberClient := connect(t, member, vmcp.ID, endpoint)
	tools, err = memberClient.ListTools(t.Context(), nil)
	require.NoError(t, err)
	require.ElementsMatch(t, adminToolNames, toolNames(tools))
	requireCatalogListingDenied(t, memberClient, tool.Name)
	result, err = memberClient.CallTool(t.Context(), &mcp.CallToolParams{Name: "search_users", Arguments: map[string]any{}})
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Equal(t, "administrative read access is required to search users", result.Content[0].(*mcp.TextContent).Text)
	// A Basic member's key cannot reach past the member's role.
	member.Post(t, "/api/api-keys", map[string]any{
		"name":         "Obot Admin MCP member key test",
		"mcpServerIds": []string{vmcp.ID},
	}, &key)
	require.NotEmpty(t, key.Key)
	memberKeyClient := connectMCP(t, endpoint, oauth2.NewClient(t.Context(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: key.Key})))
	requireCatalogListingDenied(t, memberKeyClient, tool.Name)

	var user types.User
	member.Get(t, "/api/me", &user)
	rolePath := "/api/users/" + user.ID
	status, body = owner.Request(t, http.MethodPatch, rolePath, types.User{Role: types.RoleAdmin})
	require.Equal(t, http.StatusOK, status, body)
	adminClient := connect(t, member, vmcp.ID, endpoint)
	result, err = adminClient.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name})
	require.NoError(t, err)
	require.False(t, result.IsError)
	builtinManifest := types.VMCPManifest{
		DisplayName: "Personal Obot Admin vMCP",
		Components: []types.VMCPComponent{{
			Name:                    builtin.Manifest.Name,
			MCPServerCatalogEntryID: builtin.ID,
		}},
	}
	var personal types.VMCP
	member.Post(t, "/api/vmcps?scope=personal", builtinManifest, &personal)
	personalPath := "/api/vmcps/" + personal.ID
	// Refreshing snapshots follows the same access rule as adding the component.
	member.Post(t, personalPath+"/trigger-update", nil, &personal)

	status, body = owner.Request(t, http.MethodPatch, rolePath, types.User{Role: types.RoleBasic | types.RoleAdminReadonly})
	require.Equal(t, http.StatusOK, status, body)
	// The open session now uses Read-Only Admin visibility, which includes Obot Admin.
	requireCatalogListing(t, adminClient, tool.Name, entry.ID, builtin.ID)
	for _, allEntries := range []string{defaultEntries, "/api/all-mcps/entries"} {
		member.Get(t, allEntries+"?all=true", &entries)
		require.Contains(t, entryIDs(entries), builtin.ID)
	}
	member.Get(t, entryPath, &detail)
	require.Equal(t, builtin.ID, detail.ID)
	// The default access rule names only Admins and Owners, so pruning removes Obot Admin from a Read-Only
	// Admin's personal vMCP, deleting a vMCP with no other components.
	require.Eventually(t, func() bool {
		// The owner checks, since authorization hides a missing vMCP from its former owner behind 403.
		status, _ := owner.Request(t, http.MethodGet, personalPath, nil)
		return status == http.StatusNotFound
	}, 10*time.Second, 200*time.Millisecond)
	status, body = member.Request(t, http.MethodPost, "/api/vmcps?scope=personal", builtinManifest)
	require.Equal(t, http.StatusForbidden, status, body)
	// Read-only roles cannot generate previews for the catalog entry or another user's vMCP.
	for _, preview := range []string{entryPath + "/generate-tool-previews?dryRun=true", previewPath} {
		status, body = member.Request(t, http.MethodPost, preview, nil)
		require.Equal(t, http.StatusForbidden, status, body)
	}

	status, body = owner.Request(t, http.MethodPatch, rolePath, types.User{Role: types.RoleBasic | types.RoleAuditor})
	require.Equal(t, http.StatusOK, status, body)
	// An auditor may still call the tool through a vMCP that grants it.
	requireCatalogListing(t, adminClient, tool.Name, entry.ID, builtin.ID)

	status, body = owner.Request(t, http.MethodPatch, rolePath, types.User{Role: types.RoleBasic})
	require.Equal(t, http.StatusOK, status, body)
	// The same OAuth session loses catalog access when administrative read access is removed.
	requireCatalogListingDenied(t, adminClient, tool.Name)
}

func requireCatalogListing(t *testing.T, session *mcp.ClientSession, toolName string, ids ...string) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: toolName})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Len(t, result.Content, 1)
	message, ok := result.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	for _, id := range ids {
		require.Contains(t, message.Text, id)
	}
}

func requireCatalogListingDenied(t *testing.T, session *mcp.ClientSession, name string) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name})
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Nil(t, result.StructuredContent)
	require.Len(t, result.Content, 1)
	message, ok := result.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	require.Equal(t, "administrative read access is required to list MCP catalog entries", message.Text)
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	require.Len(t, result.Content, 1)
	text, ok := result.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	require.False(t, result.IsError, text.Text)
	return text.Text
}

func toolNames(result *mcp.ListToolsResult) []string {
	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func entryIDs(list types.MCPServerCatalogEntryList) []string {
	ids := make([]string, 0, len(list.Items))
	for _, entry := range list.Items {
		ids = append(ids, entry.ID)
	}
	return ids
}

func connect(t *testing.T, browser *harness.Harness, vmcpID, endpoint string) *mcp.ClientSession {
	t.Helper()
	const redirectURI = "http://127.0.0.1:43210/callback"
	var registration struct {
		ClientID string `json:"client_id"`
	}
	browser.Post(t, "/oauth/register/"+vmcpID, map[string]any{
		"client_name":                "Admin MCP integration client",
		"redirect_uris":              []string{redirectURI},
		"token_endpoint_auth_method": "none",
	}, &registration)
	config := oauth2.Config{
		ClientID:    registration.ClientID,
		RedirectURL: redirectURI,
		Endpoint: oauth2.Endpoint{
			AuthURL:   browser.BaseURL + "/oauth/authorize/" + vmcpID,
			TokenURL:  browser.BaseURL + "/oauth/token/" + vmcpID,
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
	verifier := oauth2.GenerateVerifier()
	location := redirect(t, browser.HTTP, http.MethodGet, config.AuthCodeURL("state", oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("resource", endpoint)))
	callback := location.Query().Get("rd")
	require.True(t, strings.HasPrefix(callback, "/oauth/callback/"), location.String())
	location = redirect(t, browser.HTTP, http.MethodGet, browser.BaseURL+callback)
	require.True(t, strings.HasPrefix(location.Path, "/auth/oauth/consent/"), location.String())
	var consent struct {
		ContinueURL string `json:"continueURL"`
	}
	browser.Get(t, strings.TrimPrefix(location.Path, "/auth"), &consent)
	location = redirect(t, browser.HTTP, http.MethodPost, browser.BaseURL+consent.ContinueURL)
	require.True(t, strings.HasPrefix(location.Path, "/auth/oauth/complete/"), location.String())
	location = redirect(t, browser.HTTP, http.MethodGet, browser.BaseURL+strings.TrimPrefix(location.Path, "/auth"))
	code := location.Query().Get("code")
	require.NotEmpty(t, code, location.String())
	token, err := config.Exchange(t.Context(), code, oauth2.VerifierOption(verifier), oauth2.SetAuthURLParam("resource", endpoint))
	require.NoError(t, err)

	return connectMCP(t, endpoint, config.Client(t.Context(), token))
}

func connectMCP(t *testing.T, endpoint string, httpClient *http.Client) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "Admin MCP integration client", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: httpClient,
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func redirect(t *testing.T, client *http.Client, method, address string) *url.URL {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, address, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode, address)
	location, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	return location
}
