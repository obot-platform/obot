package adminmcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/operations"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/version"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	EntryID = "builtin-obot-admin"
	// AccessRuleID names the default rule that grants the entry to Admins and Owners.
	AccessRuleID = system.AccessControlRulePrefix + "-builtin-obot-admin"
	displayName  = "Obot Admin"
	description  = "Administer this Obot instance from a coding agent."
)

var (
	// tools defines every Obot Admin tool once, so the server and the catalog entry's tool preview list the same tools.
	tools = []tool{
		{
			definition: &mcp.Tool{
				Name:        "search_mcp_catalog_entries",
				Description: "Search entries in the default MCP catalog by name, description, or entry key.",
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			},
			register: func(server *mcp.Server, definition *mcp.Tool, _ AuthProviderLocator) {
				mcp.AddTool(server, definition, searchCatalogEntries)
			},
		},
		{
			definition: &mcp.Tool{
				Name:        "get_mcp_catalog_entry",
				Description: "Get one default-catalog MCP entry by ID, with its manifest (secret values blanked), tools and status. If toolPreviewAvailable is false, the tool preview has not been generated yet.",
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			},
			register: func(server *mcp.Server, definition *mcp.Tool, _ AuthProviderLocator) {
				mcp.AddTool(server, definition, getCatalogEntry)
			},
		},
		{
			definition: &mcp.Tool{
				Name:        "search_users",
				Description: "Search users by display name, username, or email. Returns each user's effective role, including roles from groups.",
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			},
			register: func(server *mcp.Server, definition *mcp.Tool, _ AuthProviderLocator) {
				mcp.AddTool(server, definition, searchUsers)
			},
		},
		{
			definition: &mcp.Tool{
				Name:        "search_groups",
				Description: "Search the configured auth provider's groups by name. Returns at most 500; truncated is true when more matched.",
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			},
			register: func(server *mcp.Server, definition *mcp.Tool, providers AuthProviderLocator) {
				mcp.AddTool(server, definition, searchGroups(providers))
			},
		},
		{
			definition: &mcp.Tool{
				Name:        "search_vmcps",
				Description: "Search vMCPs by display name or description. Shows whether each is managed from Git and which components and profiles it has.",
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			},
			register: func(server *mcp.Server, definition *mcp.Tool, _ AuthProviderLocator) {
				mcp.AddTool(server, definition, searchVMCPs)
			},
		},
		{
			definition: &mcp.Tool{
				Name:        "get_vmcp",
				Description: "Get one vMCP by ID with its components, configuration policies (values are never shown) and profiles.",
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			},
			register: func(server *mcp.Server, definition *mcp.Tool, _ AuthProviderLocator) {
				mcp.AddTool(server, definition, getVMCP)
			},
		},
	}
)

type searchInput struct {
	Query string `json:"query,omitempty" jsonschema:"case-insensitive text to match; empty returns everything"`
}

type tool struct {
	definition *mcp.Tool
	// register adds the tool with its typed handler, which differs per tool and so cannot be stored as a plain field.
	// providers locates the configured auth provider for tools that need it.
	register func(*mcp.Server, *mcp.Tool, AuthProviderLocator)
}

type entry struct {
	ID          string        `json:"id"`
	CatalogID   string        `json:"catalogID"`
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Runtime     types.Runtime `json:"runtime"`
	SourceURL   string        `json:"sourceURL,omitempty"`
	EntryKey    string        `json:"entryKey,omitempty"`
	// CatalogReference is what an agent writes into Git; the raw source URL and entry key do not join into it.
	CatalogReference string `json:"catalogReference,omitempty" jsonschema:"value for a Git vMCP component's mcpServerCatalogEntryKey; sourceID::entryKey for an entry synced from Git, otherwise obot::<id>; absent for a detached or Power User workspace entry, which a Git vMCP cannot reference"`
}

type catalogEntries struct {
	Items []entry `json:"items"`
}

type requestAccessKey struct{}

type requestAccess struct {
	caller  kuser.Info
	storage kclient.Reader
	users   operations.UserDirectory
	groups  GroupDirectory
}

type getInput struct {
	ID string `json:"id" jsonschema:"catalog entry ID from search_mcp_catalog_entries"`
}

type getVMCPInput struct {
	ID string `json:"id" jsonschema:"vMCP ID from search_vmcps"`
}

type toolSummary struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type catalogEntryDetails struct {
	entry
	Manifest                  types.MCPServerCatalogEntryManifest `json:"manifest"`
	UnsupportedTools          []string                            `json:"unsupportedTools,omitempty"`
	OAuthCredentialConfigured bool                                `json:"oauthCredentialConfigured"`
	ToolPreviewAvailable      bool                                `json:"toolPreviewAvailable"`
	Tools                     []toolSummary                       `json:"tools"`
}

type userItem struct {
	ID          string   `json:"id"`
	SubjectType string   `json:"subjectType"`
	Disabled    bool     `json:"disabled"`
	DisplayName string   `json:"displayName,omitempty"`
	Username    string   `json:"username,omitempty"`
	Email       string   `json:"email,omitempty"`
	Roles       []string `json:"roles" jsonschema:"role names, including roles implied by a higher role; also usable as obotGroup subject IDs"`
}

type userList struct {
	Items []userItem `json:"items"`
}

type groupItem struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	SubjectType string `json:"subjectType"`
}

type groupList struct {
	Items     []groupItem `json:"items"`
	Truncated bool        `json:"truncated"`
	Degraded  bool        `json:"degraded" jsonschema:"true when the auth provider could not be listed, so only groups seen at past sign-ins are included"`
}

type vmcpItem struct {
	ID             string   `json:"id"`
	DisplayName    string   `json:"displayName"`
	Description    string   `json:"description,omitempty"`
	GitManaged     bool     `json:"gitManaged"`
	SourceURL      string   `json:"sourceURL,omitempty"`
	Personal       bool     `json:"personal"`
	ComponentNames []string `json:"componentNames"`
	ProfileNames   []string `json:"profileNames"`
}

type vmcpList struct {
	Items []vmcpItem `json:"items"`
}

// policyItem deliberately has no value field: fixed values live in credentials and must never be shown.
type policyItem struct {
	Key                    string                            `json:"key"`
	Policy                 types.VMCPConfigurationPolicyType `json:"policy,omitempty"`
	SecretBinding          *types.MCPSecretBinding           `json:"secretBinding,omitempty"`
	ValueSuppliedOutOfBand bool                              `json:"valueSuppliedOutOfBand"`
}

// vmcpComponent omits the stored catalog-entry snapshot, which can hold config values.
type vmcpComponent struct {
	ID                      string               `json:"id,omitempty"`
	Name                    string               `json:"name"`
	MCPCatalogID            string               `json:"mcpCatalogID"`
	MCPServerCatalogEntryID string               `json:"mcpServerCatalogEntryID"`
	CatalogReference        string               `json:"catalogReference,omitempty" jsonschema:"value for a Git vMCP component's mcpServerCatalogEntryKey; sourceID::entryKey for an entry synced from Git, otherwise obot::<id>; absent for a detached or Power User workspace entry, which a Git vMCP cannot reference"`
	Configuration           []policyItem         `json:"configuration"`
	ForceSingleUser         bool                 `json:"forceSingleUser,omitempty"`
	ToolPrefix              string               `json:"toolPrefix,omitempty"`
	ToolOverrides           []types.ToolOverride `json:"toolOverrides,omitempty"`
}

type vmcpDetails struct {
	ID          string              `json:"id"`
	DisplayName string              `json:"displayName"`
	Description string              `json:"description,omitempty"`
	Icon        string              `json:"icon,omitempty"`
	ToolSearch  bool                `json:"toolSearch"`
	SourceURL   string              `json:"sourceURL,omitempty"`
	Personal    bool                `json:"personal"`
	Components  []vmcpComponent     `json:"components"`
	Profiles    []types.VMCPProfile `json:"profiles"`
}

// EnsureCatalogEntry creates the Obot-owned entry, or updates its stored manifest to match this release. The default
// access rule is seeded only with a new entry, so admins own it afterwards and deleting it revokes access.
func EnsureCatalogEntry(ctx context.Context, client kclient.Client) error {
	manifest := types.MCPServerCatalogEntryManifest{
		Name:             displayName,
		ShortDescription: description,
		Icon:             "/user/images/obot-icon-blue.svg",
		Runtime:          types.RuntimeBuiltin,
		ToolPreview:      ToolPreview(),
	}
	entry := &v1.MCPServerCatalogEntry{
		Name:      EntryID,
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: system.DefaultCatalog,
			Manifest:       manifest,
		},
	}
	err := client.Create(ctx, entry)
	if apierrors.IsAlreadyExists(err) {
		return updateCatalogEntry(ctx, client, entry, manifest)
	} else if err != nil {
		return err
	}
	err = client.Create(ctx, &v1.AccessControlRule{
		Name:       AccessRuleID,
		Namespace:  system.DefaultNamespace,
		Finalizers: []string{v1.AccessControlRuleFinalizer},
		Spec: v1.AccessControlRuleSpec{
			MCPCatalogID: system.DefaultCatalog,
			Generated:    true,
			Manifest: types.AccessControlRuleManifest{
				DisplayName: displayName,
				Subjects:    []types.Subject{{Type: types.SubjectTypeObotGroup, ID: types.GroupAdmin}},
				Resources:   []types.Resource{{Type: types.ResourceTypeMCPServerCatalogEntry, ID: EntryID}},
			},
		},
	})
	if err := kclient.IgnoreAlreadyExists(err); err != nil {
		// Remove the new entry so the next startup seeds the entry and its rule together.
		return errors.Join(err, client.Delete(ctx, entry))
	}
	return nil
}

// updateCatalogEntry rewrites the stored manifest when this release defines it differently. The entry cannot be edited
// through the API, so its manifest holds only what Obot wrote.
func updateCatalogEntry(ctx context.Context, client kclient.Client, entry *v1.MCPServerCatalogEntry, manifest types.MCPServerCatalogEntryManifest) error {
	if err := client.Get(ctx, kclient.ObjectKeyFromObject(entry), entry); err != nil {
		return err
	}
	if entry.Spec.Manifest.Runtime != types.RuntimeBuiltin {
		return fmt.Errorf("catalog entry %q exists with runtime %q, not %q", EntryID, entry.Spec.Manifest.Runtime, types.RuntimeBuiltin)
	}
	if equality.Semantic.DeepEqual(entry.Spec.Manifest, manifest) {
		return nil
	}
	entry.Spec.Manifest = manifest
	return client.Update(ctx, entry)
}

func ToolPreview() []types.MCPServerTool {
	preview := make([]types.MCPServerTool, 0, len(tools))
	for _, tool := range tools {
		preview = append(preview, types.MCPServerTool{
			ID:          tool.definition.Name,
			Name:        tool.definition.Name,
			Description: tool.definition.Description,
		})
	}
	return preview
}

func NewHandler(providers AuthProviderLocator) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: displayName, Version: version.Get().String()}, nil)
	for _, tool := range tools {
		tool.register(server, tool.definition, providers)
	}
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The gateway dispatches directly after authenticating the scoped component request.
		DisableLocalhostProtection: true,
	})
}

// WithRequestAccess carries the authenticated loopback caller to the tool's authorization check.
func WithRequestAccess(r *http.Request, caller kuser.Info, storage kclient.Reader, users operations.UserDirectory, groups GroupDirectory) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), requestAccessKey{}, requestAccess{
		caller:  caller,
		storage: storage,
		users:   users,
		groups:  groups,
	}))
}

func callerAccess(ctx context.Context) requestAccess {
	access, _ := ctx.Value(requestAccessKey{}).(requestAccess)
	return access
}

// toolError exposes the message of a client error (4xx), which tells the caller what to change, and hides anything else
// behind fallback.
func toolError(err error, fallback string) error {
	if status, ok := errors.AsType[*types.ErrHTTP](err); ok && status.Code >= http.StatusBadRequest && status.Code < http.StatusInternalServerError {
		return errors.New(status.Message)
	}
	slog.Error(fallback, "error", err)
	return errors.New(fallback)
}

func matches(query string, fields ...string) bool {
	query = strings.ToLower(query)
	return slices.ContainsFunc(fields, func(f string) bool { return strings.Contains(strings.ToLower(f), query) })
}

func searchCatalogEntries(ctx context.Context, _ *mcp.CallToolRequest, in searchInput) (*mcp.CallToolResult, catalogEntries, error) {
	access := callerAccess(ctx)
	entries, err := operations.ListDefaultCatalogEntriesForAdmin(ctx, access.storage, access.caller)
	if err != nil {
		return nil, catalogEntries{}, toolError(err, "failed to list MCP catalog entries")
	}

	result := catalogEntries{Items: make([]entry, 0, len(entries))}
	for _, item := range entries {
		m := item.Spec.Manifest
		if !item.DeletionTimestamp.IsZero() || !matches(in.Query, m.Name, m.ShortDescription, m.EntryKey) {
			continue
		}
		result.Items = append(result.Items, entry{
			ID:               item.Name,
			CatalogID:        item.Spec.MCPCatalogName,
			Name:             m.Name,
			Description:      m.ShortDescription,
			Runtime:          m.Runtime,
			SourceURL:        item.Spec.SourceURL,
			EntryKey:         m.EntryKey,
			CatalogReference: catalogReference(item),
		})
	}
	return nil, result, nil
}

func getCatalogEntry(ctx context.Context, _ *mcp.CallToolRequest, in getInput) (*mcp.CallToolResult, catalogEntryDetails, error) {
	access := callerAccess(ctx)
	item, err := readCatalogEntry(ctx, access.storage, access.caller, in.ID)
	if err != nil {
		return nil, catalogEntryDetails{}, toolError(err, "failed to get MCP catalog entry")
	}

	// Match the REST single-entry view: show deploy inputs referenced only as ${VAR}, and drop the schema snapshot.
	// Clone first so the added items do not alias the stored object.
	m := item.Spec.Manifest
	m.Config = slices.Clone(m.Config)
	operations.AddExtractedEnvVarsToCatalogEntryManifest(&m)
	m.OpenAPIConfig = operations.WithoutOpenAPISchema(m.OpenAPIConfig)
	m.ToolPreview = item.EffectiveToolPreview()
	details := catalogEntryDetails{
		ID:                        item.Name,
		CatalogID:                 item.Spec.MCPCatalogName,
		Name:                      m.Name,
		Description:               m.ShortDescription,
		Runtime:                   m.Runtime,
		SourceURL:                 item.Spec.SourceURL,
		EntryKey:                  m.EntryKey,
		CatalogReference:          catalogReference(item),
		UnsupportedTools:          item.Spec.UnsupportedTools,
		OAuthCredentialConfigured: item.Status.OAuthCredentialConfigured,
		ToolPreviewAvailable:      m.ToolPreview != nil,
		Tools:                     []toolSummary{},
	}
	for _, t := range m.ToolPreview {
		details.Tools = append(details.Tools, toolSummary{Name: t.Name, Description: t.Description})
	}
	// Clone before masking so the stored object is untouched.
	m.ToolPreview = nil
	for i := range m.Config {
		if m.Config[i].Sensitive {
			m.Config[i].Value = ""
		}
	}
	details.Manifest = m
	return nil, details, nil
}

func searchUsers(ctx context.Context, _ *mcp.CallToolRequest, in searchInput) (*mcp.CallToolResult, userList, error) {
	access := callerAccess(ctx)
	if access.users == nil {
		return nil, userList{}, errors.New("failed to search users")
	}
	users, err := findUsers(ctx, access.users, access.caller, in.Query)
	if err != nil {
		return nil, userList{}, toolError(err, "failed to search users")
	}
	result := userList{Items: make([]userItem, 0, len(users))}
	for _, u := range users {
		result.Items = append(result.Items, userItem{ID: u.ID, SubjectType: string(types.SubjectTypeUser), Disabled: u.Status == types.UserStatusDisabled, DisplayName: u.DisplayName, Username: u.Username, Email: u.Email, Roles: u.EffectiveRole.RoleGroups()})
	}
	return nil, result, nil
}

// searchGroups reads the provider locator from the handler, since the caller's auth provider may not survive the vMCP hop.
func searchGroups(providers AuthProviderLocator) mcp.ToolHandlerFor[searchInput, groupList] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in searchInput) (*mcp.CallToolResult, groupList, error) {
		access := callerAccess(ctx)
		if access.groups == nil || providers == nil {
			return nil, groupList{}, errors.New("failed to search groups")
		}
		search, err := findGroups(ctx, access.groups, providers, access.caller, in.Query)
		if err != nil {
			return nil, groupList{}, toolError(err, "failed to search groups")
		}
		result := groupList{Items: make([]groupItem, 0, len(search.Groups)), Truncated: search.Truncated, Degraded: search.Degraded}
		for _, g := range search.Groups {
			result.Items = append(result.Items, groupItem{ID: g.ID, Name: g.Name, SubjectType: string(types.SubjectTypeGroup)})
		}
		return nil, result, nil
	}
}

func searchVMCPs(ctx context.Context, _ *mcp.CallToolRequest, in searchInput) (*mcp.CallToolResult, vmcpList, error) {
	access := callerAccess(ctx)
	vmcps, err := listVMCPs(ctx, access.storage, access.caller)
	if err != nil {
		return nil, vmcpList{}, toolError(err, "failed to list vMCPs")
	}
	result := vmcpList{Items: make([]vmcpItem, 0, len(vmcps))}
	for _, v := range vmcps {
		m := v.Spec.Manifest
		if !matches(in.Query, m.DisplayName, m.Description) {
			continue
		}
		item := vmcpItem{
			ID:             v.Name,
			DisplayName:    m.DisplayName,
			Description:    m.Description,
			GitManaged:     v.Spec.SourceURL != "",
			SourceURL:      v.Spec.SourceURL,
			Personal:       v.Spec.UserID != "",
			ComponentNames: []string{},
			ProfileNames:   []string{},
		}
		for _, c := range m.Components {
			item.ComponentNames = append(item.ComponentNames, c.Name)
		}
		for _, p := range m.Profiles {
			item.ProfileNames = append(item.ProfileNames, p.Name)
		}
		result.Items = append(result.Items, item)
	}
	return nil, result, nil
}

func getVMCP(ctx context.Context, _ *mcp.CallToolRequest, in getVMCPInput) (*mcp.CallToolResult, vmcpDetails, error) {
	access := callerAccess(ctx)
	v, err := readVMCP(ctx, access.storage, access.caller, in.ID)
	if err != nil {
		return nil, vmcpDetails{}, toolError(err, "failed to get vMCP")
	}
	m := v.Spec.Manifest
	details := vmcpDetails{
		ID:          v.Name,
		DisplayName: m.DisplayName,
		Description: m.Description,
		Icon:        m.Icon,
		ToolSearch:  m.ToolSearch,
		SourceURL:   v.Spec.SourceURL,
		Personal:    v.Spec.UserID != "",
		Components:  make([]vmcpComponent, 0, len(m.Components)),
		Profiles:    m.Profiles,
	}
	if details.Profiles == nil {
		details.Profiles = []types.VMCPProfile{}
	}
	for _, c := range m.Components {
		reference, err := componentCatalogReference(ctx, access.storage, v, c)
		if err != nil {
			return nil, vmcpDetails{}, toolError(err, "failed to get vMCP")
		}
		out := vmcpComponent{
			ID:                      c.ID,
			Name:                    c.Name,
			MCPCatalogID:            c.MCPCatalogID,
			MCPServerCatalogEntryID: c.MCPServerCatalogEntryID,
			CatalogReference:        reference,
			Configuration:           make([]policyItem, 0, len(c.Configuration)),
			ForceSingleUser:         c.ForceSingleUser,
			ToolPrefix:              c.ToolPrefix,
			ToolOverrides:           c.ToolOverrides,
		}
		for _, p := range c.Configuration {
			out.Configuration = append(out.Configuration, policyItem{
				Key:           p.Key,
				Policy:        p.Policy,
				SecretBinding: p.SecretBinding,
				// A secret-bound fixed policy copies into Git as is; only a plain fixed one needs its value supplied separately.
				ValueSuppliedOutOfBand: p.Policy == types.VMCPConfigurationPolicyFixed && p.SecretBinding == nil,
			})
		}
		details.Components = append(details.Components, out)
	}
	return nil, details, nil
}
