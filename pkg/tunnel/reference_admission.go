package tunnel

import (
	"context"

	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

type ReferenceAdmitter struct {
	storage  kclient.Client
	withLock func(context.Context, func() error) error
	next     func(context.Context, kclient.Object, func() error) error
}

// NewReferenceAdmitter uses uncached storage so checks see the writes made by
// the previous lock holder. next can enforce other admission policies.
func NewReferenceAdmitter(storage kclient.Client, withLock func(context.Context, func() error) error, next func(context.Context, kclient.Object, func() error) error) *ReferenceAdmitter {
	return &ReferenceAdmitter{storage: storage, withLock: withLock, next: next}
}

func (a *ReferenceAdmitter) Admit(ctx context.Context, obj kclient.Object, write func() error) error {
	publish := func() error {
		if a.next != nil {
			return a.next(ctx, obj, write)
		}
		return write()
	}
	var (
		old kclient.Object
		// A vMCP's routes include those of its connections' retained snapshots that match its current components, so
		// they depend on the stored connections and are read again under the lock.
		dependent bool
	)
	switch obj := obj.(type) {
	case *v1.MCPServer:
		old = &v1.MCPServer{}
		if runtimeRoute(obj.Spec.Manifest).tunnel == "" {
			return publish()
		}
	case *v1.MCPServerCatalogEntry:
		old = &v1.MCPServerCatalogEntry{}
		if catalogRoute(obj.Spec.Manifest).tunnel == "" && obj.Spec.TunnelAssignment == nil {
			return publish()
		}
	case *v1.VMCPInstance:
		old = &v1.VMCPInstance{}
		if len(obj.Spec.LegacyComponents) == 0 {
			return publish()
		}
	case *v1.VMCP:
		old = &v1.VMCP{}
		// An update can reactivate a connection's retained snapshot even if the vMCP's own components name no tunnel.
		// A vMCP that names none, and none of whose connections retain a snapshot that does, cannot publish a tunnel
		// route, so it needs no lock. A retained route a connection gains concurrently was checked by that connection's
		// write, which validates every retained route it adds whether or not it is active yet.
		// shortcut: if that connection write and a narrowing of the same tunnel both land between this check and this
		// vMCP's write, which must also reactivate the snapshot, the reactivated route is not checked again. Connections
		// gain retained snapshots only in composite migration, so take the lock here if they ever gain them otherwise.
		if possible, err := a.vmcpMayRouteThroughTunnel(ctx, obj); err != nil {
			return err
		} else if !possible {
			return publish()
		}
		dependent = true
	default:
		return publish()
	}

	// A server, catalog entry or connection's routes come from the object alone (with a catalog entry's catalog), so
	// one that publishes none needs neither the policy lock nor its round trip. The references are read again under the lock for the writes that do, so a
	// concurrent change is not missed.
	if !dependent {
		if wanted, err := a.references(ctx, obj); err != nil {
			return err
		} else if len(wanted) == 0 {
			return publish()
		}
	}

	return a.withLock(ctx, func() error {
		wanted, err := a.references(ctx, obj)
		if err != nil {
			return err
		}
		if len(wanted) == 0 {
			return publish()
		}

		var previous map[routeReference]struct{}
		if obj.GetName() != "" {
			if err := a.storage.Get(ctx, kclient.ObjectKeyFromObject(obj), old); err == nil {
				previous, err = a.references(ctx, old)
				if err != nil {
					return err
				}
			} else if !apierrors.IsNotFound(err) {
				return err
			}
		}

		// An unrelated edit can leave an existing route in place even if it
		// was already invalid. Every newly published target must be allowed.
		for route := range wanted {
			if _, unchanged := previous[route]; unchanged {
				continue
			}
			if err := ValidateReference(ctx, a.storage, route.tunnel, route.target); IsInvalidReference(err) {
				return apierrors.NewBadRequest(err.Error())
			} else if err != nil {
				return err
			}
		}
		return publish()
	})
}

func (a *ReferenceAdmitter) references(ctx context.Context, obj kclient.Object) (map[routeReference]struct{}, error) {
	refs := make(map[routeReference]struct{})
	add := func(ref routeReference) {
		if ref.tunnel != "" {
			refs[ref] = struct{}{}
		}
	}
	switch obj := obj.(type) {
	case *v1.MCPServer:
		add(runtimeRoute(obj.Spec.Manifest))
	case *v1.MCPServerCatalogEntry:
		add(catalogRoute(obj.Spec.Manifest))
		if obj.Spec.TunnelAssignment != nil {
			var catalog v1.MCPCatalog
			if err := a.storage.Get(ctx, kclient.ObjectKey{Namespace: obj.Namespace, Name: obj.Spec.MCPCatalogName}, &catalog); err != nil && !apierrors.IsNotFound(err) {
				return nil, err
			}
			add(assignmentRoute(catalog.CurrentTunnelAssignment(obj)))
		}
	case *v1.VMCP:
		for _, component := range obj.Spec.Manifest.Components {
			add(catalogRoute(component.CatalogEntry.Manifest))
		}
		if obj.Name != "" {
			var instances v1.VMCPInstanceList
			if err := a.storage.List(ctx, &instances, kclient.InNamespace(obj.Namespace), kclient.MatchingFields{"spec.manifest.vmcpID": obj.Name}); err != nil {
				return nil, err
			}
			for _, instance := range instances.Items {
				for _, component := range retainedComponents(obj, &instance) {
					add(catalogRoute(component.CatalogEntry.Manifest))
				}
			}
		}
	case *v1.VMCPInstance:
		// Every retained snapshot counts, not only those matching the vMCP's current components. A vMCP update that
		// makes one match again takes no lock when it sees no retained tunnel route, so a route must be valid from the
		// moment a connection retains it.
		for _, component := range obj.Spec.LegacyComponents {
			add(catalogRoute(component.CatalogEntry.Manifest))
		}
	}
	return refs, nil
}

// vmcpMayRouteThroughTunnel reports whether the vMCP names a tunnel in its components, or any of its connections
// retains a snapshot that does, whether or not that snapshot matches a current component.
func (a *ReferenceAdmitter) vmcpMayRouteThroughTunnel(ctx context.Context, vmcp *v1.VMCP) (bool, error) {
	for _, component := range vmcp.Spec.Manifest.Components {
		if catalogRoute(component.CatalogEntry.Manifest).tunnel != "" {
			return true, nil
		}
	}
	if vmcp.Name == "" {
		return false, nil
	}
	var instances v1.VMCPInstanceList
	if err := a.storage.List(ctx, &instances, kclient.InNamespace(vmcp.Namespace), kclient.MatchingFields{"spec.manifest.vmcpID": vmcp.Name}); err != nil {
		return false, err
	}
	for _, instance := range instances.Items {
		for _, component := range instance.Spec.LegacyComponents {
			if catalogRoute(component.CatalogEntry.Manifest).tunnel != "" {
				return true, nil
			}
		}
	}
	return false, nil
}
