package vmcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/obot-platform/obot/pkg/agentdelegation"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/fields"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// DelegatedSetupGateway is the storage of the upstream OAuth tokens and pending authorizations of what users set up
// through agents. The gateway client implements it, and deletes those of a scope with a claim
// (agentdelegation.Scope.ClaimedUntil) only while the claim is still held.
type DelegatedSetupGateway interface {
	DeleteDelegatedOwnerMCPOAuthState(ctx context.Context, scope agentdelegation.Scope) error
}

// DelegatedSetupCleanup removes what users set up through agents (agentdelegation.Cleanup): the pairs' instances, and
// with them, through the instances' finalizers and DeleteRefs, their configuration credentials and their component
// servers and connections, whose finalizers delete the credentials and upstream OAuth tokens keyed by them. The pairs'
// upstream OAuth tokens and pending authorizations are also deleted at once, by owner, so that none outlives a revoked
// delegation, even one stored for a connection already gone.
type DelegatedSetupCleanup struct {
	storage kclient.Client
	gateway DelegatedSetupGateway
}

func NewDelegatedSetupCleanup(storage kclient.Client, gateway DelegatedSetupGateway) *DelegatedSetupCleanup {
	return &DelegatedSetupCleanup{
		storage: storage,
		gateway: gateway,
	}
}

// CleanupDelegations removes the setup of the pairs that scope names. It is idempotent, and removes setup whether or
// not a delegation exists for it. The pair's upstream OAuth tokens, deleted last, are deleted only while the claim of
// a scope that has one is still held (DelegatedSetupGateway); the instances are deleted by UID, so a removal that runs
// late never deletes one created after it.
func (c *DelegatedSetupCleanup) CleanupDelegations(ctx context.Context, scope agentdelegation.Scope) error {
	if scope.AgentID == 0 && scope.UserID == 0 {
		return fmt.Errorf("a cleanup of what users set up through agents must name an agent, a user or both")
	}
	match := func(pair principal.DelegatedOwner) bool {
		return (scope.AgentID == 0 || pair.AgentID == scope.AgentID) && (scope.UserID == 0 || pair.UserID == scope.UserID)
	}

	// The pairs' instances are found by selector: one pair's by owner, and an agent's or a user's by the pair's agent or
	// user (v1.VMCPInstance.Get).
	var selector fields.Selector
	switch {
	case scope.AgentID != 0 && scope.UserID != 0:
		selector = fields.OneTermEqualSelector("spec.userID", principal.DelegatedOwner{AgentID: scope.AgentID, UserID: scope.UserID}.String())
	case scope.AgentID != 0:
		selector = fields.OneTermEqualSelector("spec.pairAgentID", strconv.FormatUint(uint64(scope.AgentID), 10))
	default:
		selector = fields.OneTermEqualSelector("spec.pairUserID", strconv.FormatUint(uint64(scope.UserID), 10))
	}
	var instances v1.VMCPInstanceList
	listOptions := []kclient.ListOption{kclient.InNamespace(system.DefaultNamespace), kclient.MatchingFieldsSelector{Selector: selector}}
	if err := c.storage.List(ctx, &instances, listOptions...); err != nil {
		return fmt.Errorf("list vMCP instances: %w", err)
	}
	var deleted int
	for i := range instances.Items {
		if pair, ok := PairOwner(instances.Items[i]); !ok || !match(pair) {
			continue
		}
		// A pair's instance has the same name every time it is created (PairInstanceName), so the one listed is
		// deleted by its UID. A removal that runs late, after the user set up the pair again, then leaves the new
		// instance alone. Obot's storage reports a precondition that fails as an internal error, not a conflict, so
		// after any error the instance is read again: one that is gone, or that has another UID, was deleted or
		// created again meanwhile, and is skipped.
		if err := c.storage.Delete(ctx, &instances.Items[i], kclient.Preconditions{UID: &instances.Items[i].UID}); err != nil {
			if gone, getErr := c.instanceReplaced(ctx, instances.Items[i]); getErr != nil {
				return fmt.Errorf("delete vMCP instance %q: %w", instances.Items[i].Name, errors.Join(err, getErr))
			} else if gone {
				continue
			}
			return fmt.Errorf("delete vMCP instance %q: %w", instances.Items[i].Name, err)
		}
		deleted++
	}

	if err := c.gateway.DeleteDelegatedOwnerMCPOAuthState(ctx, scope); err != nil {
		return fmt.Errorf("delete upstream OAuth tokens set up through agents: %w", err)
	}
	slog.Info("Removed what users set up through agents", "agentID", scope.AgentID, "userID", scope.UserID, "vmcpInstances", deleted)
	return nil
}

// instanceReplaced reports whether the vMCP instance listed is gone from storage, or was replaced by one with the same
// name and another UID.
func (c *DelegatedSetupCleanup) instanceReplaced(ctx context.Context, listed v1.VMCPInstance) (bool, error) {
	var current v1.VMCPInstance
	if err := c.storage.Get(ctx, kclient.ObjectKeyFromObject(&listed), &current); apierrors.IsNotFound(err) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	return current.UID != listed.UID, nil
}
