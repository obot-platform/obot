package adminmcp

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/version"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const EntryID = "builtin-obot-admin"

const displayName = "Obot Admin"

var listTool = mcp.Tool{
	Name:        "list_mcp_catalog_entries",
	Description: "List the MCP catalog entries configured in Obot.",
	Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
}

// EnsureCatalogEntry seeds the Obot-owned definition without rewriting existing metadata.
func EnsureCatalogEntry(ctx context.Context, client kclient.Client) error {
	err := client.Create(ctx, &v1.MCPServerCatalogEntry{
		Name:      EntryID,
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: system.DefaultCatalog,
			Manifest: types.MCPServerCatalogEntryManifest{
				Name:             displayName,
				ShortDescription: listTool.Description,
				Icon:             "/user/images/obot-icon-blue.svg",
				Runtime:          types.RuntimeBuiltin,
				ToolPreview:      ToolPreview(),
			},
		},
	})
	return kclient.IgnoreAlreadyExists(err)
}

func ToolPreview() []types.MCPServerTool {
	return []types.MCPServerTool{{
		ID:          listTool.Name,
		Name:        listTool.Name,
		Description: listTool.Description,
	}}
}

// HasAdminRole checks the effective role supplied by authentication, including on scoped loopback tokens.
func HasAdminRole(user kuser.Info) bool {
	if user == nil {
		return false
	}
	groups, ok := user.GetExtra()["obot_groups"]
	if !ok {
		groups = user.GetGroups()
	}
	return slices.Contains(groups, types.GroupAdmin) || slices.Contains(groups, types.GroupOwner)
}

type entry struct {
	ID          string        `json:"id"`
	CatalogID   string        `json:"catalogID"`
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Runtime     types.Runtime `json:"runtime"`
}

type catalogEntries struct {
	Items []entry `json:"items"`
}

type storageKey struct{}

func NewHandler() http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: displayName, Version: version.Get().String()}, nil)
	tool := listTool
	mcp.AddTool(server, &tool, listCatalogEntries)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The gateway dispatches directly after authenticating the scoped component request.
		DisableLocalhostProtection: true,
	})
}

func WithStorage(r *http.Request, storage kclient.Client) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), storageKey{}, storage))
}

func listCatalogEntries(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, catalogEntries, error) {
	storage := ctx.Value(storageKey{}).(kclient.Client)
	var entries v1.MCPServerCatalogEntryList
	if err := storage.List(ctx, &entries, kclient.InNamespace(system.DefaultNamespace)); err != nil {
		return nil, catalogEntries{}, errors.New("failed to list MCP catalog entries")
	}

	result := catalogEntries{Items: make([]entry, 0, len(entries.Items))}
	for _, item := range entries.Items {
		if item.Spec.MCPCatalogName == "" || !item.DeletionTimestamp.IsZero() {
			continue
		}
		result.Items = append(result.Items, entry{
			ID:          item.Name,
			CatalogID:   item.Spec.MCPCatalogName,
			Name:        item.Spec.Manifest.Name,
			Description: item.Spec.Manifest.ShortDescription,
			Runtime:     item.Spec.Manifest.Runtime,
		})
	}
	return nil, result, nil
}
