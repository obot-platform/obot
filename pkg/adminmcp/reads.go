package adminmcp

import (
	"context"
	"slices"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/operations"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// listVMCPs returns every vMCP that is not being deleted, shared and personal alike.
func listVMCPs(ctx context.Context, storage kclient.Reader, caller kuser.Info) ([]v1.VMCP, error) {
	if err := operations.RequireAdminRead(caller, "list vMCPs"); err != nil {
		return nil, err
	}
	var found v1.VMCPList
	if err := storage.List(ctx, &found, kclient.InNamespace(system.DefaultNamespace)); err != nil {
		return nil, err
	}
	vmcps := make([]v1.VMCP, 0, len(found.Items))
	for _, vmcp := range found.Items {
		if vmcp.DeletionTimestamp.IsZero() {
			vmcps = append(vmcps, vmcp)
		}
	}
	return vmcps, nil
}

// readVMCP returns one vMCP; a missing or deleting one reads as not found.
func readVMCP(ctx context.Context, storage kclient.Reader, caller kuser.Info, id string) (v1.VMCP, error) {
	if err := operations.RequireAdminRead(caller, "read vMCPs"); err != nil {
		return v1.VMCP{}, err
	}
	var vmcp v1.VMCP
	if err := storage.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: id}, &vmcp); err != nil {
		if apierrors.IsNotFound(err) {
			return vmcp, types.NewErrNotFound("vMCP %s not found", id)
		}
		return vmcp, err
	}
	if !vmcp.DeletionTimestamp.IsZero() {
		return v1.VMCP{}, types.NewErrNotFound("vMCP %s not found", id)
	}
	return vmcp, nil
}

// readCatalogEntry returns one entry of the default catalog; anything else reads as not found.
func readCatalogEntry(ctx context.Context, storage kclient.Reader, caller kuser.Info, id string) (v1.MCPServerCatalogEntry, error) {
	if err := operations.RequireAdminRead(caller, "read MCP catalog entries"); err != nil {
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

// findUsers returns the admin view of users whose display name, username or email contains query.
func findUsers(ctx context.Context, users operations.UserDirectory, caller kuser.Info, query string) ([]types.User, error) {
	if err := operations.RequireAdminRead(caller, "search users"); err != nil {
		return nil, err
	}
	all, err := operations.AdminUserView(ctx, users, gatewaytypes.UserQuery{})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(u types.User) bool { return !matches(query, u.DisplayName, u.Username, u.Email) }), nil
}
