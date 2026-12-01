package authz

import (
	"errors"
	"net/http"
	"slices"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/subjects"
	"github.com/obot-platform/obot/pkg/system"
	"k8s.io/apiserver/pkg/authentication/user"
)

var (
	// agentDelegationApprovalRoutes are the routes on which a signed-in user reads, approves or cancels an agent's
	// request to act on their behalf (authorizeAgentDelegationApproval).
	agentDelegationApprovalRoutes = newPathMatcher(
		"GET  /api/agent-delegation-requests/{request_id}",
		"POST /api/agent-delegation-requests/{request_id}/approve",
		"POST /api/agent-delegation-requests/{request_id}/cancel",
	)

	// agentDelegationRequestSetupRoutes are the routes on which a signed-in user sets up the vMCPs of a request they are
	// approving, through the agent that made it (authorizeAgentDelegationRequestSetup). The vMCP's path value is not
	// vmcp_id, as on the delegation's own setup routes.
	agentDelegationRequestSetupRoutes = newPathMatcher(
		"GET    /api/agent-delegation-requests/{request_id}/setup",
		"PUT    /api/agent-delegation-requests/{request_id}/setup/vmcps/{setup_vmcp_id}/configuration",
		"POST   /api/agent-delegation-requests/{request_id}/setup/vmcps/{setup_vmcp_id}/components/{component_id}/oauth",
		"DELETE /api/agent-delegation-requests/{request_id}/setup/vmcps/{setup_vmcp_id}/components/{component_id}/oauth",
	)
)

// authorizeAgentDelegationApproval authorizes the routes of agentDelegationApprovalRoutes: they are reached only by a
// user's browser session (agentDelegationApprover), and their POSTs only from Obot's own pages. Approving and
// cancelling change the request, so they are authorized only for a request the user may approve now
// (mayApproveAgentDelegationRequest). Reading it is authorized for any such session: the approval page shows the user
// why they may not approve a request, which the handler explains (it reads the request with the same check), and a
// refusal here would only say forbidden.
func (a *Authorizer) authorizeAgentDelegationApproval(req *http.Request, u User) bool {
	vars, ok := agentDelegationApprovalRoutes.Match(req)
	if !ok || !a.agentDelegationSession(req, u) {
		return false
	}
	return req.Method == http.MethodGet || a.mayApproveAgentDelegationRequest(req, u, vars("request_id"))
}

// authorizeAgentDelegationRequestSetup authorizes the routes of agentDelegationRequestSetupRoutes as
// authorizeAgentDelegationApproval does the approval routes, a user's browser session from Obot's own pages, and only
// for a request that the user may approve now (mayApproveAgentDelegationRequest). What the user sets up there is the
// pair's of the request's agent and the user, so another user's request, or one that expired or was used, is refused
// before anything is read or written.
func (a *Authorizer) authorizeAgentDelegationRequestSetup(req *http.Request, u User) bool {
	vars, ok := agentDelegationRequestSetupRoutes.Match(req)
	return ok && a.agentDelegationSession(req, u) && a.mayApproveAgentDelegationRequest(req, u, vars("request_id"))
}

// mayApproveAgentDelegationRequest reports whether u may approve the request with requestID now: it is pending and
// unexpired, its agent is active, a profile of the agent matches the user, and a request to approve a delegation
// again is for the user's own (client.GetAgentDelegationApproval).
func (a *Authorizer) mayApproveAgentDelegationRequest(req *http.Request, u User, requestID string) bool {
	approver, ok := subjects.CallerFromUserInfo(u.Info)
	if !ok || approver.Principal.Kind != types.PrincipalKindUser {
		return false
	}
	_, err := a.gatewayClient.GetAgentDelegationApproval(req.Context(), requestID, approver)
	return err == nil
}

// agentDelegationSession reports whether req is from a user's browser session that may approve an agent's request
// (agentDelegationApprover), and, if it is unsafe, from Obot's own pages (Authorizer.delegationCrossOrigin). The
// session cookie is SameSite=Lax, so a browser does not send it with another site's POST, as for the MCP OAuth
// consent approval; this also refuses one where the user needs no cookie, such as with authentication off.
func (a *Authorizer) agentDelegationSession(req *http.Request, u User) bool {
	return slices.Contains(u.GetGroups(), types.GroupAPI) &&
		agentDelegationApprover(u.Info) &&
		a.delegationCrossOrigin.Check(req) == nil
}

// agentDelegationApprover reports whether a caller may approve an agent's request in their browser: a signed-in user,
// and not the bootstrap login or an API key. Approval is consent, shown to a person in Obot's own page.
//
// The bootstrap login is recognized by its auth provider, as api.Context.UserIsBootstrap does, and never by the
// username, which an identity provider supplies and which may be "bootstrap" for a real user.
func agentDelegationApprover(u user.Info) bool {
	if !slices.Contains(u.GetGroups(), types.GroupAuthenticated) {
		return false
	}
	extra := u.GetExtra()
	if slices.Contains(extra["auth_provider_name"], system.BootstrapName) || slices.Contains(extra["auth_provider_namespace"], system.BootstrapName) {
		return false
	}
	if _, ok := principal.APIKeyAttributionFromUser(u); ok {
		return false
	}
	// A caller that is not a well-formed principal is the zero Principal, which is no user.
	p, _ := principal.FromUserInfo(u)
	userID, ok := p.UserID()
	return ok && userID != 0
}

// checkAgentDelegation lets a user reach a delegation ({delegation_id}) only if it is theirs: a user's approval for an
// agent to act on their behalf is the user's to manage. Administrators manage an agent's delegations through the
// agent's own routes.
func (a *Authorizer) checkAgentDelegation(req *http.Request, resources *Resources, u User) (bool, error) {
	if resources.AgentDelegationID == "" {
		return true, nil
	}
	p, _ := principal.FromUserInfo(u.Info)
	userID, ok := p.UserID()
	if !ok {
		return false, nil
	}
	delegation, err := a.gatewayClient.GetAgentDelegation(req.Context(), resources.AgentDelegationID)
	if errors.Is(err, client.ErrAgentDelegationNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return delegation.UserID == userID, nil
}
