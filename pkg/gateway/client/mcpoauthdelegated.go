package client

import (
	"context"
	"fmt"

	"github.com/obot-platform/obot/pkg/agentdelegation"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/principal"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

// The upstream OAuth tokens of what a user sets up through an agent are MCP OAuth tokens whose owner (UserID) is a
// principal.DelegatedOwner, keyed by the connection of the pair's instance as a user's are keyed by the user's
// connection. They are read, refreshed and replaced as a user's are. These methods add what only they need: a pending
// authorization bound to the user who started it and to the page it returns to, and their deletion by pair when a
// delegation is revoked or an agent or a user is deleted.

// CreateMCPOAuthDelegatedSetupPendingState stores the pending authorization of an upstream account for the pair owner,
// a principal.DelegatedOwner, and its connection mcpID, started by the user with the encoded principal initiatorUserID,
// who must be the pair's user, from the Obot page at returnPath. Only that user can complete it, and the callback sends
// them back to returnPath (MCPOAuthPendingState.ReturnPath).
func (c *Client) CreateMCPOAuthDelegatedSetupPendingState(ctx context.Context, owner, mcpID, mcpURL, tunnelName, initiatorUserID, returnPath, state, verifier, resourceURL string, oauthConf *oauth2.Config) error {
	return c.CreateMCPOAuthDelegatedSetupPendingStateForRoute(ctx, owner, mcpID, mcpURL, tunnelName, "", initiatorUserID, returnPath, state, verifier, resourceURL, oauthConf)
}

// CreateMCPOAuthDelegatedSetupPendingStateForRoute is CreateMCPOAuthDelegatedSetupPendingState for a component whose route changed at least once: the pending
// authorization is bound to routeRevision.
func (c *Client) CreateMCPOAuthDelegatedSetupPendingStateForRoute(ctx context.Context, owner, mcpID, mcpURL, tunnelName, routeRevision, initiatorUserID, returnPath, state, verifier, resourceURL string, oauthConf *oauth2.Config) error {
	pair, ok := principal.ParseDelegatedOwner(owner)
	if !ok {
		return fmt.Errorf("owner %q is not a user's setup through an agent", owner)
	}
	if initiatorUserID != principal.User(pair.UserID).String() {
		return fmt.Errorf("a user's setup through an agent is authorized only by that user")
	}
	if !agentdelegation.LocalReturnPath(returnPath) {
		return fmt.Errorf("the pending authorization of a user's setup through an agent must return to an Obot page")
	}
	ps := newBoundMCPOAuthPendingState(owner, mcpID, mcpURL, tunnelName, initiatorUserID, state, verifier, resourceURL, oauthConf)
	ps.ReturnPath = returnPath
	ps.RouteRevision = routeRevision
	return c.createBoundMCPOAuthPendingState(ctx, ps)
}

// DeleteDelegatedOwnerMCPOAuthState deletes the upstream OAuth tokens, and the pending authorizations, of the pairs
// (principal.DelegatedOwner) that scope names: one pair, or every pair of an agent or of a user. No other owner's are
// ever deleted. Deleting what is already gone succeeds.
//
// One pair's are found by its owner, which the tables index. An agent's or a user's are found by a pattern of their
// owners, which names only that agent's or user's, and every owner it finds is parsed again before anything is
// deleted.
//
// A scope with a claim (agentdelegation.Scope.ClaimedUntil), which names one pair, deletes them only if the claim still
// holds the pair's pending cleanups, checked in the same transaction (checkAgentDelegationCleanupClaimTx); otherwise
// it deletes nothing and returns ErrAgentDelegationCleanupClaimLost. A removal that ran past its claim would otherwise
// delete what the user connected after an approval took the claim over.
func (c *Client) DeleteDelegatedOwnerMCPOAuthState(ctx context.Context, scope agentdelegation.Scope) error {
	if scope.AgentID == 0 && scope.UserID == 0 {
		return fmt.Errorf("a cleanup of what users set up through agents must name an agent, a user or both")
	}
	if !scope.ClaimedUntil.IsZero() && (scope.AgentID == 0 || scope.UserID == 0) {
		return fmt.Errorf("only the cleanup of one user's setup through one agent runs under a claim")
	}
	match := func(pair principal.DelegatedOwner) bool {
		return (scope.AgentID == 0 || pair.AgentID == scope.AgentID) && (scope.UserID == 0 || pair.UserID == scope.UserID)
	}
	return c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !scope.ClaimedUntil.IsZero() {
			if err := checkAgentDelegationCleanupClaimTx(tx, scope.AgentID, scope.UserID, scope.ClaimedUntil); err != nil {
				return err
			}
		}
		for _, model := range []any{&types.MCPOAuthToken{}, &types.MCPOAuthPendingState{}} {
			if scope.AgentID != 0 && scope.UserID != 0 {
				if err := tx.Delete(model, "user_id = ?", principal.DelegatedOwner{AgentID: scope.AgentID, UserID: scope.UserID}.String()).Error; err != nil {
					return err
				}
				continue
			}
			pattern := fmt.Sprintf("agent:%%/user:%d", scope.UserID)
			if scope.AgentID != 0 {
				pattern = fmt.Sprintf("agent:%d/user:%%", scope.AgentID)
			}
			var owners []string
			if err := tx.Model(model).Distinct("user_id").Where("user_id LIKE ?", pattern).Pluck("user_id", &owners).Error; err != nil {
				return err
			}
			var matching []string
			for _, owner := range owners {
				if pair, ok := principal.ParseDelegatedOwner(owner); ok && match(pair) {
					matching = append(matching, owner)
				}
			}
			if len(matching) == 0 {
				continue
			}
			if err := tx.Delete(model, "user_id IN ?", matching).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
