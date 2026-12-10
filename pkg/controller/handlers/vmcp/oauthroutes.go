package vmcp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/obot-platform/nah/pkg/router"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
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

	routes := map[string]string{}
	// Every component of a shared vMCP is recorded, not only those that can hold a grant. A component that stops being
	// remote keeps its grant, and if it later becomes remote through another tunnel, a missing record would be taken
	// for an upgrade and the old grant reused. Recording it as "none" makes each of those transitions a route change.
	if vmcp.Spec.UserID == "" {
		for _, component := range vmcpconfig.ComponentsForInstance(*vmcp, v1.VMCPInstance{}) {
			route := "none"
			if vmcpconfig.ComponentUsesOAuth(component) {
				route = "direct"
				if remote := component.CatalogEntry.Manifest.RemoteConfig; remote != nil {
					route = cmp.Or(remote.TunnelName, "direct")
				}
			}
			routes[component.ID] = route

			// A component without a recorded route predates the annotation or is new, so its grant is taken to match it.
			if previous, ok := recorded[component.ID]; ok && previous != route {
				if err := h.oauthTokens.DeleteMCPOAuthTokenForAllUsers(req.Ctx, vmcpconfig.PreconfiguredOAuthMCPID(vmcp.Name, component.ID)); err != nil {
					return fmt.Errorf("failed to delete the preconfigured OAuth grant for component %q: %w", component.ID, err)
				}
			}
		}
	}

	if annotated && maps.Equal(recorded, routes) {
		return nil
	}

	// Recorded only after the deletes succeed, so a failed delete is retried on the next reconcile.
	data, err := json.Marshal(routes)
	if err != nil {
		return err
	}
	if vmcp.Annotations == nil {
		vmcp.Annotations = map[string]string{}
	}
	vmcp.Annotations[v1.VMCPOAuthRoutesAnnotation] = string(data)
	return req.Client.Update(req.Ctx, vmcp)
}
