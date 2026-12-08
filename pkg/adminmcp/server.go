package adminmcp

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/operations"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/version"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	EntryID = "builtin-obot-admin"
	// AccessRuleID names the default rule that grants the entry to administrative readers.
	AccessRuleID = system.AccessControlRulePrefix + "-builtin-obot-admin"
	displayName  = "Obot Admin"
)

var (
	listTool = mcp.Tool{
		Name:        "list_mcp_catalog_entries",
		Description: "List entries in the default MCP catalog.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}
)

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

type requestAccessKey struct{}

type requestAccess struct {
	caller  kuser.Info
	storage kclient.Reader
}

// EnsureCatalogEntry seeds the Obot-owned definition and its default access rule without rewriting either.
// Admins may edit the rule like any other; a deleted rule is recreated on the next startup.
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
	if err := kclient.IgnoreAlreadyExists(err); err != nil {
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
				Subjects:    []types.Subject{{Type: types.SubjectTypeObotGroup, ID: types.GroupAdminReadonly}},
				Resources:   []types.Resource{{Type: types.ResourceTypeMCPServerCatalogEntry, ID: EntryID}},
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

func NewHandler() http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: displayName, Version: version.Get().String()}, nil)
	mcp.AddTool(server, &listTool, listCatalogEntries)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The gateway dispatches directly after authenticating the scoped component request.
		DisableLocalhostProtection: true,
	})
}

// WithRequestAccess carries the authenticated loopback caller to the tool's authorization check.
func WithRequestAccess(r *http.Request, caller kuser.Info, storage kclient.Reader) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), requestAccessKey{}, requestAccess{
		caller:  caller,
		storage: storage,
	}))
}

func listCatalogEntries(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, catalogEntries, error) {
	access, _ := ctx.Value(requestAccessKey{}).(requestAccess)
	entries, err := operations.ListDefaultCatalogEntriesForAdmin(ctx, access.storage, access.caller)
	if err != nil {
		if status, ok := errors.AsType[*types.ErrHTTP](err); ok && status.Code == http.StatusForbidden {
			return nil, catalogEntries{}, errors.New(status.Message)
		}
		slog.Error("failed to list MCP catalog entries", "error", err)
		return nil, catalogEntries{}, errors.New("failed to list MCP catalog entries")
	}

	result := catalogEntries{Items: make([]entry, 0, len(entries))}
	for _, item := range entries {
		if !item.DeletionTimestamp.IsZero() {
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
