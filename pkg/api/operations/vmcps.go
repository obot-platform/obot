package operations

import (
	"context"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// ListVMCPsForAdmin returns every vMCP that is not being deleted, shared and personal alike.
func ListVMCPsForAdmin(ctx context.Context, storage kclient.Reader, caller kuser.Info) ([]v1.VMCP, error) {
	if err := RequireAdminRead(caller, "list vMCPs"); err != nil {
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

// GetVMCPForAdmin returns one vMCP; a missing or deleting one reads as not found.
func GetVMCPForAdmin(ctx context.Context, storage kclient.Reader, caller kuser.Info, id string) (v1.VMCP, error) {
	if err := RequireAdminRead(caller, "read vMCPs"); err != nil {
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
