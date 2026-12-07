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
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// CatalogEntryVisibleTo applies the entry restriction that also holds in the admin catalog view.
func CatalogEntryVisibleTo(caller kuser.Info, runtime types.Runtime) bool {
	return runtime != types.RuntimeBuiltin || principal.CanViewAdmin(principal.EffectiveRoleGroups(caller))
}

// CanConfigureCatalogEntry checks whether the caller may add the entry to a vMCP or generate its tool previews.
func CanConfigureCatalogEntry(caller kuser.Info, runtime types.Runtime) bool {
	if runtime != types.RuntimeBuiltin {
		return true
	}
	groups := principal.EffectiveRoleGroups(caller)
	return slices.Contains(groups, types.GroupAdmin) || slices.Contains(groups, types.GroupOwner)
}

// CanReadCatalogEntry checks entry access using its stored catalog or workspace scope.
func CanReadCatalogEntry(ctx context.Context, caller kuser.Info, entry *v1.MCPServerCatalogEntry, rules *accesscontrolrule.Helper) (bool, error) {
	if entry.Spec.Manifest.Runtime == types.RuntimeBuiltin {
		// Obot owns the built-in entry, so administrative read access governs it instead of access rules.
		return CatalogEntryVisibleTo(caller, entry.Spec.Manifest.Runtime), nil
	}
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

// ListDefaultCatalogEntriesForAdmin returns the admin view of the default catalog using the caller's effective role.
func ListDefaultCatalogEntriesForAdmin(ctx context.Context, storage kclient.Reader, caller kuser.Info) ([]v1.MCPServerCatalogEntry, error) {
	if !principal.CanViewAdmin(principal.EffectiveRoleGroups(caller)) {
		return nil, types.NewErrForbidden("administrative read access is required to list MCP catalog entries")
	}
	entries, _, err := listCatalogEntries(ctx, storage, caller, system.DefaultCatalog, "", true, nil)
	return entries, err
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
			if CatalogEntryVisibleTo(caller, entry.Spec.Manifest.Runtime) {
				entries = append(entries, entry)
			}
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
