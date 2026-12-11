package vmcp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/nah/pkg/untriggered"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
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

	routes := componentOAuthRoutes(vmcp)
	for id, route := range routes {
		// A component without a recorded route predates the annotation or is new, so its grant is taken to match it.
		if previous, ok := recorded[id]; ok && previous != route {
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
	// the whole handler would delete again, including that authorization, so the routes are recorded on a fresh read
	// instead, as long as that read still has the routes the grants were cleared for. If it has others, the reconcile
	// for that change clears again.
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
		if !maps.Equal(componentOAuthRoutes(&latest), routes) {
			return nil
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
