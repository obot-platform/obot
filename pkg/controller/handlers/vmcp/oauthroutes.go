package vmcp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/nah/pkg/untriggered"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/tunnel"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/retry"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

type oauthTokenDeleter interface {
	DeleteMCPOAuthTokenForAllUsers(ctx context.Context, mcpID string) error
}

// ClearPreconfiguredOAuthOnRouteChange deletes a shared vMCP's preconfigured grant for a remote component when the
// component's tunnel changes, since the grant was obtained through the previous route. It covers every preconfigurable
// component, including single-user ones, whose per-user servers never name the vMCP's grant.
func (h *Handler) ClearPreconfiguredOAuthOnRouteChange(req router.Request, _ router.Response) error {
	vmcp := req.Object.(*v1.VMCP)

	var recorded map[string]string
	raw, annotated := vmcp.Annotations[v1.VMCPOAuthRoutesAnnotation]
	if annotated {
		if err := json.Unmarshal([]byte(raw), &recorded); err != nil {
			return fmt.Errorf("failed to parse %s annotation: %w", v1.VMCPOAuthRoutesAnnotation, err)
		}
	}

	entryIDs := make(map[string]string, len(vmcp.Spec.Manifest.Components))
	for _, component := range vmcp.Spec.Manifest.Components {
		entryIDs[component.ID] = component.MCPServerCatalogEntryID
	}
	routes := componentOAuthRoutes(vmcp)
	// A vMCP with nothing recorded whose components cannot hold a grant, such as a new one with only local components
	// or a personal one, has nothing to protect. Recording that would be one more write right after it is created,
	// which an API update racing it gets as a conflict. A component that becomes remote later has no record and is
	// compared with its catalog entry's route below, and it holds no grant from before.
	if !annotated && !slices.ContainsFunc(slices.Collect(maps.Values(routes)), func(route string) bool { return route != "none" }) {
		return nil
	}
	for id, route := range routes {
		previous, ok := recorded[id]
		// A component without a recorded route predates the annotation or is new. Its grant is taken to have been
		// obtained on the route its catalog entry defines, not its current one: on upgrade, catalog sync can adopt a
		// tunnel assignment saved earlier into the snapshot before this first runs, and taking the adopted tunnel as the
		// grant's route would leave a grant obtained directly usable through it. A Git-managed entry never names a
		// tunnel itself, so that adoption counts as a change; an entry that names its own tunnel keeps its grant.
		// Without an entry, or for a component that cannot hold a grant, the current route is taken.
		if !ok && route != "none" {
			var err error
			if previous, ok, err = tunnel.StoredEntryRoute(req.Ctx, req.Client, vmcp.Namespace, entryIDs[id]); err != nil {
				return fmt.Errorf("failed to read the catalog entry of component %q: %w", id, err)
			}
		}
		if ok && previous != route {
			if err := h.oauthTokens.DeleteMCPOAuthTokenForAllUsers(req.Ctx, vmcpconfig.PreconfiguredOAuthMCPID(vmcp.Name, id)); err != nil {
				return fmt.Errorf("failed to delete the preconfigured OAuth grant for component %q: %w", id, err)
			}
		}
	}

	if annotated && maps.Equal(recorded, routes) {
		return nil
	}

	// Recorded only after the deletes succeed, so a failed delete is retried on the next reconcile. Another write to the
	// vMCP in between, such as the status update that records a new authorization, makes this write conflict. Retrying
	// the whole handler would delete again, including that authorization, so the routes the grants were cleared for are
	// recorded on a fresh read instead. If that read has other routes, even those recorded before, the next reconcile
	// sees them differ from the recorded ones and clears again.
	data, err := json.Marshal(routes)
	if err != nil {
		return err
	}
	key := kclient.ObjectKeyFromObject(vmcp)
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if vmcp.Annotations == nil {
			vmcp.Annotations = map[string]string{}
		}
		vmcp.Annotations[v1.VMCPOAuthRoutesAnnotation] = string(data)
		err := req.Client.Update(req.Ctx, vmcp)
		if !apierrors.IsConflict(err) {
			return err
		}
		var latest v1.VMCP
		if err := req.Client.Get(req.Ctx, key, untriggered.UncachedGet(&latest)); err != nil {
			return err
		}
		vmcp = &latest
		return err
	})
}

// componentOAuthRoutes returns the route of each component of a shared vMCP, by component ID. Every component is
// included, not only those that can hold a grant. A component that stops being remote keeps its grant, and if it later
// becomes remote through another tunnel, a missing record would be taken for an upgrade and the old grant reused.
// Recording it as "none" makes each of those transitions a route change.
func componentOAuthRoutes(vmcp *v1.VMCP) map[string]string {
	routes := map[string]string{}
	if vmcp.Spec.UserID != "" {
		return routes
	}
	for _, component := range vmcpconfig.ComponentsForInstance(*vmcp, v1.VMCPInstance{}) {
		route := "none"
		if vmcpconfig.ComponentUsesOAuth(component) {
			route = "direct"
			if remote := component.CatalogEntry.Manifest.RemoteConfig; remote != nil {
				route = cmp.Or(remote.TunnelName, "direct")
			}
		}
		routes[component.ID] = route
	}
	return routes
}
