// Package operations contains Obot operations shared by the HTTP API and MCP tools.
package operations

import (
	"context"
	"fmt"
	"slices"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/accesscontrolrule"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// CanReadCatalogEntry checks entry access using its stored catalog or workspace scope.
func CanReadCatalogEntry(ctx context.Context, caller kuser.Info, entry *v1.MCPServerCatalogEntry, rules *accesscontrolrule.Helper) (bool, error) {
	if entry.Spec.MCPCatalogName != "" {
		return rules.UserHasAccessToMCPServerCatalogEntryInCatalog(caller, entry.Name, entry.Spec.MCPCatalogName)
	}
	if entry.Spec.PowerUserWorkspaceID != "" {
		return rules.UserHasAccessToMCPServerCatalogEntryInWorkspace(ctx, caller, entry.Name, entry.Spec.PowerUserWorkspaceID)
	}
	return false, nil
}

// CatalogEntryRequiresStaticOAuthCredentials uses cached status to identify entries awaiting admin configuration.
func CatalogEntryRequiresStaticOAuthCredentials(entry v1.MCPServerCatalogEntry) bool {
	remote := entry.Spec.Manifest.RemoteConfig
	return remote != nil && remote.StaticOAuthRequired && !entry.Status.OAuthCredentialConfigured
}

// ListCatalogEntries returns visible entries and, for a workspace, its owner's ID.
func ListCatalogEntries(ctx context.Context, storage kclient.Reader, caller kuser.Info, catalogName, workspaceID string, all bool, rules *accesscontrolrule.Helper) ([]v1.MCPServerCatalogEntry, string, error) {
	return listCatalogEntries(ctx, storage, caller, catalogName, workspaceID, all && principal.CanViewAdmin(caller.GetGroups()), rules)
}

// RequireAdminRead checks the caller's stored role, which an API key's scopes never change.
func RequireAdminRead(caller kuser.Info, action string) error {
	if !principal.CanViewAdmin(principal.EffectiveRoleGroups(caller)) {
		return types.NewErrForbidden("administrative read access is required to %s", action)
	}
	return nil
}

// ListDefaultCatalogEntriesForAdmin returns the admin view of the default catalog using the caller's effective role.
// It reads the user's stored role (obot_groups), not the credential's groups that ListCatalogEntries reads: the vMCP
// component token carries no role groups, and like any vMCP component, Obot Admin ignores an API key's scopes.
func ListDefaultCatalogEntriesForAdmin(ctx context.Context, storage kclient.Reader, caller kuser.Info) ([]v1.MCPServerCatalogEntry, error) {
	if err := RequireAdminRead(caller, "list MCP catalog entries"); err != nil {
		return nil, err
	}
	entries, _, err := listCatalogEntries(ctx, storage, caller, system.DefaultCatalog, "", true, nil)
	return entries, err
}

// GetDefaultCatalogEntryForAdmin returns one entry of the default catalog; anything else reads as not found.
func GetDefaultCatalogEntryForAdmin(ctx context.Context, storage kclient.Reader, caller kuser.Info, id string) (v1.MCPServerCatalogEntry, error) {
	if err := RequireAdminRead(caller, "read MCP catalog entries"); err != nil {
		return v1.MCPServerCatalogEntry{}, err
	}
	var entry v1.MCPServerCatalogEntry
	if err := storage.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: id}, &entry); err != nil {
		if apierrors.IsNotFound(err) {
			return entry, types.NewErrNotFound("MCP catalog entry %s not found", id)
		}
		return entry, err
	}
	if !entry.DeletionTimestamp.IsZero() || entry.Spec.MCPCatalogName != system.DefaultCatalog {
		return v1.MCPServerCatalogEntry{}, types.NewErrNotFound("MCP catalog entry %s not found", id)
	}
	return entry, nil
}

func listCatalogEntries(ctx context.Context, storage kclient.Reader, caller kuser.Info, catalogName, workspaceID string, bypassAccessRules bool, rules *accesscontrolrule.Helper) ([]v1.MCPServerCatalogEntry, string, error) {
	var (
		fieldSelector kclient.MatchingFields
		powerUserID   string
	)
	switch {
	case catalogName != "":
		if err := storage.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: catalogName}, &v1.MCPCatalog{}); err != nil {
			return nil, "", fmt.Errorf("failed to get catalog: %w", err)
		}
		fieldSelector = kclient.MatchingFields{"spec.mcpCatalogName": catalogName}
	case workspaceID != "":
		var workspace v1.PowerUserWorkspace
		if err := storage.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: workspaceID}, &workspace); err != nil {
			return nil, "", fmt.Errorf("failed to get workspace: %w", err)
		}
		powerUserID = workspace.Spec.UserID
		fieldSelector = kclient.MatchingFields{"spec.powerUserWorkspaceID": workspaceID}
	default:
		return nil, "", types.NewErrBadRequest("either catalog_id or workspace_id is required")
	}

	var found v1.MCPServerCatalogEntryList
	if err := storage.List(ctx, &found, kclient.InNamespace(system.DefaultNamespace), fieldSelector); err != nil {
		return nil, "", fmt.Errorf("failed to list entries: %w", err)
	}

	entries := make([]v1.MCPServerCatalogEntry, 0, len(found.Items))
	for _, entry := range found.Items {
		if bypassAccessRules {
			entries = append(entries, entry)
			continue
		}

		hasAccess, err := CanReadCatalogEntry(ctx, caller, &entry, rules)
		if err != nil {
			return nil, "", err
		}
		// Unconfigured OAuth entries stay hidden from ordinary callers even with catalog access.
		if hasAccess && (slices.Contains(caller.GetGroups(), types.GroupAdmin) || !CatalogEntryRequiresStaticOAuthCredentials(entry)) {
			entries = append(entries, entry)
		}
	}
	return entries, powerUserID, nil
}
