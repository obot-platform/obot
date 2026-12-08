package vmcp

import (
	"cmp"
	"context"
	"slices"

	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// ResolveConnectID resolves both current IDs and migrated MCP aliases.
// A nil VMCP means the ID still belongs to the legacy resource model.
// Instance aliases always identify one connection, never another user's connection.
func ResolveConnectID(ctx context.Context, client kclient.Client, id, userID string) (*v1.VMCP, *v1.VMCPInstance, error) {
	vmcp, instance, err := ResolveID(ctx, client, id)
	if err != nil {
		return nil, nil, err
	}
	if instance != nil && (instance.Spec.UserID != userID || !instance.DeletionTimestamp.IsZero()) {
		return nil, nil, apierrors.NewNotFound(schema.GroupResource{Group: "obot.obot.ai", Resource: "vmcpinstance"}, id)
	}
	if vmcp != nil && !vmcp.DeletionTimestamp.IsZero() {
		return nil, nil, apierrors.NewNotFound(schema.GroupResource{Group: "obot.obot.ai", Resource: "vmcp"}, id)
	}
	return vmcp, instance, nil
}

// ResolveID looks up a vMCP or instance by its ID or migrated alias without
// checking ownership. OAuth uses it before the user has authenticated.
func ResolveID(ctx context.Context, client kclient.Client, id string) (*v1.VMCP, *v1.VMCPInstance, error) {
	if id == "" {
		return nil, nil, nil
	}
	key := kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: id}
	var (
		vmcp     v1.VMCP
		instance *v1.VMCPInstance
	)
	switch {
	case system.IsVMCPID(id):
		if err := client.Get(ctx, key, &vmcp); err != nil {
			return nil, nil, err
		}
	case system.IsVMCPInstanceID(id):
		instance = &v1.VMCPInstance{}
		if err := client.Get(ctx, key, instance); err != nil {
			return nil, nil, err
		}
	default:
		// Legacy server resources remain authoritative until migration removes them.
		// Catalog entries remain as templates, so they must not hide migrated aliases.
		var old kclient.Object
		if system.IsMCPServerID(id) {
			old = new(v1.MCPServer)
		} else if system.IsMCPServerInstanceID(id) {
			old = new(v1.MCPServerInstance)
		}
		if system.IsSystemMCPServerID(id) {
			return nil, nil, nil
		}
		if old != nil {
			if err := client.Get(ctx, key, old); err == nil {
				return nil, nil, nil
			} else if !apierrors.IsNotFound(err) {
				return nil, nil, err
			}
		}

		if system.IsMCPServerID(id) || system.IsMCPServerInstanceID(id) {
			var instances v1.VMCPInstanceList
			if err := client.List(ctx, &instances, kclient.InNamespace(key.Namespace), kclient.MatchingFields{"spec.legacySlug": id}); err != nil {
				return nil, nil, err
			}
			if len(instances.Items) > 0 {
				instance = &instances.Items[0]
			}
		}
		// A legacy multi-user server names a shared vMCP rather than one connection.
		if instance == nil {
			var vmcps v1.VMCPList
			if err := client.List(ctx, &vmcps, kclient.InNamespace(key.Namespace), kclient.MatchingFields{"spec.legacySlug": id}); err != nil {
				return nil, nil, err
			}
			if len(vmcps.Items) == 0 {
				return nil, nil, nil
			}
			vmcp = vmcps.Items[0]
		}
	}
	if instance != nil {
		if err := client.Get(ctx, kclient.ObjectKey{Namespace: instance.Namespace, Name: instance.Spec.Manifest.VMCPID}, &vmcp); err != nil {
			return nil, nil, err
		}
	}
	return &vmcp, instance, nil
}

// FindInstance chooses the oldest live connection for a canonical vMCP URL. Migrated
// users may have several connections; their legacy URLs still select each one.
func FindInstance(ctx context.Context, client kclient.Client, namespace, vmcpID, userID string) (*v1.VMCPInstance, error) {
	var instances v1.VMCPInstanceList
	if err := client.List(ctx, &instances, kclient.InNamespace(namespace), kclient.MatchingFields{"spec.manifest.vmcpID": vmcpID, "spec.userID": userID}); err != nil {
		return nil, err
	}
	return oldestInstance(instances.Items), nil
}

// FindInstances chooses the same connection as FindInstance for every vMCP the
// user has connected to, keyed by vMCP ID, using a single list.
func FindInstances(ctx context.Context, client kclient.Client, namespace, userID string) (map[string]*v1.VMCPInstance, error) {
	var instances v1.VMCPInstanceList
	if err := client.List(ctx, &instances, kclient.InNamespace(namespace), kclient.MatchingFields{"spec.userID": userID}); err != nil {
		return nil, err
	}
	byVMCP := map[string][]v1.VMCPInstance{}
	for _, instance := range instances.Items {
		byVMCP[instance.Spec.Manifest.VMCPID] = append(byVMCP[instance.Spec.Manifest.VMCPID], instance)
	}
	result := make(map[string]*v1.VMCPInstance, len(byVMCP))
	for vmcpID, items := range byVMCP {
		if instance := oldestInstance(items); instance != nil {
			result[vmcpID] = instance
		}
	}
	return result, nil
}

func oldestInstance(items []v1.VMCPInstance) *v1.VMCPInstance {
	items = slices.DeleteFunc(items, func(instance v1.VMCPInstance) bool {
		return !instance.DeletionTimestamp.IsZero()
	})
	if len(items) == 0 {
		return nil
	}
	slices.SortFunc(items, func(a, b v1.VMCPInstance) int {
		aTime, bTime := a.CreationTimestamp, b.CreationTimestamp
		if a.Spec.LegacyCreatedAt != nil {
			aTime = *a.Spec.LegacyCreatedAt
		}
		if b.Spec.LegacyCreatedAt != nil {
			bTime = *b.Spec.LegacyCreatedAt
		}
		if result := aTime.Compare(bTime.Time); result != 0 {
			return result
		}
		if result := cmp.Compare(a.Spec.LegacySlug, b.Spec.LegacySlug); result != 0 {
			return result
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return &items[0]
}
