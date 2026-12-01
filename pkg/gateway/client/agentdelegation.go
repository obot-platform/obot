package client

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/agentdelegation"
	"github.com/obot-platform/obot/pkg/agentprofile"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/subjects"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// AgentDelegationRequestTTL is how long a user has to approve or cancel an agent's request.
	AgentDelegationRequestTTL = 10 * time.Minute
	// AgentDelegationCodeTTL is how long an agent has to redeem the code that a user's approval issued.
	AgentDelegationCodeTTL = 2 * time.Minute
	// MaxPendingAgentDelegationRequests is how many requests an agent can have waiting for approval at once.
	MaxPendingAgentDelegationRequests = 100

	// agentDelegationRequestCleanupInterval is how often the requests that can no longer be used are deleted.
	agentDelegationRequestCleanupInterval = 10 * time.Minute
	// agentDelegationCleanupTimeout is how long the removal of a pair's setup may run under a claim, from when the claim
	// was taken or last renewed (RunAgentDelegationCleanup). It is well below lifecycleClaimDuration so that the removal
	// ends while the claim is held: once it expires, an approval can take it over and let the user set up anew.
	agentDelegationCleanupTimeout = lifecycleClaimDuration / 2

	// AgentDelegationInvalidCode is the error of the 401 response to an agent whose token that acts on behalf of a
	// user is refused (AgentDelegationInvalidError). The agent mints a new token from the delegation, or asks the user
	// to approve it again.
	AgentDelegationInvalidCode = "agent_delegation_invalid"
)

var (
	// ErrInvalidAgentDelegationRequest reports that CreateAgentDelegationRequest was asked for a request it must not
	// create, such as one whose return URL is not on the agent's allowed hosts. Its message says why.
	ErrInvalidAgentDelegationRequest = errors.New("invalid agent delegation request")
	// ErrAgentDelegationRequestLimit reports that an agent has MaxPendingAgentDelegationRequests requests waiting.
	ErrAgentDelegationRequestLimit = fmt.Errorf("the agent has %d approval requests waiting; wait for some to be approved, cancelled or to expire", MaxPendingAgentDelegationRequests)
	// ErrAgentDelegationRequestNotFound reports a request that does not exist, or no longer does.
	ErrAgentDelegationRequestNotFound = errors.New("agent delegation request not found")
	// ErrAgentDelegationRequestUnusable reports a request that can no longer be approved or cancelled: it expired, or
	// it was approved, redeemed or cancelled already.
	ErrAgentDelegationRequestUnusable = errors.New("the approval request has expired or was already used")
	// ErrAgentDelegationReturnURLNotAllowed reports a request whose return URL is no longer on its agent's allowed
	// return hosts, which an administrator changed since it was created.
	ErrAgentDelegationReturnURLNotAllowed = errors.New("the return URL of the approval request is no longer allowed")
	// ErrAgentDelegationNoProfile reports a user that no profile of the agent matches, so the agent may
	// not act for them.
	ErrAgentDelegationNoProfile = errors.New("the agent may not act on behalf of this user")
	// ErrAgentDelegationOtherUser reports a user approving a request that asks to approve another user's delegation
	// again.
	ErrAgentDelegationOtherUser = errors.New("the approval request is for another user")
	// ErrAgentDelegationNotFound reports a delegation that does not exist, or that is not the caller's.
	ErrAgentDelegationNotFound = errors.New("agent delegation not found")
	// ErrInvalidAgentDelegationGrant reports a code that could not be redeemed. Its message says why.
	ErrInvalidAgentDelegationGrant = errors.New("invalid grant")
	// ErrAgentDelegationCleanupClaimed reports that the removal of what the pair set up is running
	// (ClaimAgentDelegationCleanups), or is due and was not run first (ApproveAgentDelegationRequest).
	ErrAgentDelegationCleanupClaimed = errors.New("the removal of what was set up through the agent is running")
	// ErrAgentDelegationCleanupClaimLost reports that the removal of what a pair set up no longer holds the claim it
	// runs under (agentdelegation.Scope.ClaimedUntil), which was taken over or completed. Its holder removes the setup.
	ErrAgentDelegationCleanupClaimLost = errors.New("the claim to remove what was set up through the agent was lost")
)

// AgentDelegationRequestInput is what an agent asks for when it requests a user's approval.
type AgentDelegationRequestInput struct {
	AgentID uint
	// APIKeyID is the agent's key that made the request.
	APIKeyID     uint
	ReturnURL    string
	SecretHash   string
	LoginHint    string
	DelegationID string
}

// AgentDelegationApproval is a request as the user who may approve it sees it.
type AgentDelegationApproval struct {
	Request *types.AgentDelegationRequest
	Agent   *types.Agent
	// Delegation is the user's delegation of the agent: after approval, the one it created or updated, and before it,
	// the one the user already has, if any.
	Delegation *types.AgentDelegation
}

// DelegationAuthentication is what a token with which an agent acts on behalf of a user authenticates against, as
// AuthenticateDelegation read it: the agent, the agent's key that minted the token, and the user with the auth
// provider groups they belong to and their effective role.
type DelegationAuthentication struct {
	Agent    *types.Agent
	Key      *types.APIKey
	User     *types.User
	GroupIDs []string
}

// delegationAuthenticationRow is the row AuthenticateDelegation reads: the agent, the key and the user, each with its
// columns prefixed by the name of its field.
type delegationAuthenticationRow struct {
	Agent types.Agent  `gorm:"embedded;embeddedPrefix:agent__"`
	Key   types.APIKey `gorm:"embedded;embeddedPrefix:key__"`
	User  types.User   `gorm:"embedded;embeddedPrefix:user__"`
}

// AgentDelegationInvalidError refuses a token with which an agent acts on behalf of a user that no longer acts for
// anyone: it is malformed or expired, its delegation was revoked, the agent or the user is disabled or deleted, no profile
// of the agent matches the user any more, or the key that minted it is revoked, expired or not the agent's.
// Reason says which, for logs; the response carries only AgentDelegationInvalidCode.
type AgentDelegationInvalidError struct {
	Reason string
}

// agentDelegationCleanupKey is what the cleanups delivered together share: one removal covers a pair's revocations.
type agentDelegationCleanupKey struct {
	agentID, userID uint
}

// CreateAgentDelegationRequest records an agent's request for a user's approval, which expires after
// AgentDelegationRequestTTL. It refuses, as an *AgentAccessDeniedError, an agent that is not active, and, as
// ErrInvalidAgentDelegationRequest, a return URL that is not on the agent's allowed return hosts, a secret hash that
// is not one, and a delegation to approve again that is not the agent's. An agent with
// MaxPendingAgentDelegationRequests unexpired requests waiting is refused with ErrAgentDelegationRequestLimit. The
// agent is recorded as the actor in the admin audit.
func (c *Client) CreateAgentDelegationRequest(ctx context.Context, in AgentDelegationRequestInput) (*types.AgentDelegationRequest, error) {
	if err := agentdelegation.CheckSecretHash(in.SecretHash); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidAgentDelegationRequest, err)
	}
	if err := agentdelegation.CheckLoginHint(in.LoginHint); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidAgentDelegationRequest, err)
	}

	now := time.Now().UTC()
	request := &types.AgentDelegationRequest{
		ID:           newAgentDelegationID(types2.AgentDelegationRequestIDPrefix),
		AgentID:      in.AgentID,
		State:        types.AgentDelegationRequestPending,
		APIKeyID:     in.APIKeyID,
		ReturnURL:    in.ReturnURL,
		SecretHash:   in.SecretHash,
		LoginHint:    in.LoginHint,
		DelegationID: in.DelegationID,
		CreatedAt:    now,
		ExpiresAt:    now.Add(AgentDelegationRequestTTL),
	}
	if err := c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The agent's lock serializes its requests, so that the limit holds when they race.
		agent, err := activeAgent(tx, in.AgentID, true)
		if err != nil {
			return err
		}
		if err := agentdelegation.CheckReturnURL(in.ReturnURL, agent.AllowedReturnHosts); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidAgentDelegationRequest, err)
		}
		if in.DelegationID != "" {
			var count int64
			if err := tx.Model(&types.AgentDelegation{}).Where("id = ? AND agent_id = ?", in.DelegationID, in.AgentID).Count(&count).Error; err != nil {
				return fmt.Errorf("failed to read delegation %s: %w", in.DelegationID, err)
			}
			if count == 0 {
				return fmt.Errorf("%w: delegation %q is not a delegation of the agent", ErrInvalidAgentDelegationRequest, in.DelegationID)
			}
		}

		var pending int64
		if err := tx.Model(&types.AgentDelegationRequest{}).
			Where("agent_id = ? AND state = ? AND expires_at > ?", in.AgentID, types.AgentDelegationRequestPending, now).
			Count(&pending).Error; err != nil {
			return fmt.Errorf("failed to count the pending approval requests of agent %d: %w", in.AgentID, err)
		}
		if pending >= MaxPendingAgentDelegationRequests {
			return ErrAgentDelegationRequestLimit
		}

		if err := tx.Create(request).Error; err != nil {
			return fmt.Errorf("failed to create an approval request for agent %d: %w", in.AgentID, err)
		}
		// The return URL's host, never the URL: its path and query are the agent's, and could hold anything.
		returnHost := ""
		if host, err := agentdelegation.ReturnHost(in.ReturnURL); err == nil {
			returnHost = host
		}
		details := map[string]any{
			"apiKeyID":     in.APIKeyID,
			"returnHost":   returnHost,
			"hasLoginHint": in.LoginHint != "",
		}
		if in.DelegationID != "" {
			details["delegationID"] = in.DelegationID
		}
		return recordAdminAuditEventTx(tx, AdminAuditEventInput{
			Actor:        principal.Agent(in.AgentID).String(),
			Action:       types.AdminAuditActionAgentDelegationRequestCreate,
			ResourceKind: types.AdminAuditResourceAgentDelegationRequest,
			ResourceID:   request.ID,
			ParentID:     strconv.FormatUint(uint64(in.AgentID), 10),
			Details:      details,
		})
	}); err != nil {
		return nil, err
	}
	return request, nil
}

// GetAgentDelegationApproval returns a request as approver, the signed-in user with their groups, would approve it,
// once it checks that they may: the request is pending and unexpired (else ErrAgentDelegationRequestUnusable), its
// agent is active (else an *AgentAccessDeniedError), its return URL is still on the agent's allowed return hosts (else
// ErrAgentDelegationReturnURLNotAllowed), a profile of the agent matches the user (else
// ErrAgentDelegationNoProfile), and a request to approve a delegation again is for the user's own (else
// ErrAgentDelegationOtherUser). A request that does not exist is ErrAgentDelegationRequestNotFound.
func (c *Client) GetAgentDelegationApproval(ctx context.Context, requestID string, approver subjects.Caller) (*AgentDelegationApproval, error) {
	return checkAgentDelegationApproval(c.db.WithContext(ctx), requestID, approver, false, time.Now())
}

// ApproveAgentDelegationRequest approves a request as approver, the signed-in user with their groups, once it checks
// all that GetAgentDelegationApproval does. It creates the delegation of the agent and the user, or updates the one
// they have and keeps its ID, and issues a code for the agent to redeem within AgentDelegationCodeTTL, of which only a
// digest is stored. It returns the approval, with the delegation, and the code. The user is recorded as the actor in
// the admin audit. While a cleanup of the pair is still due, such as one a revocation recorded after the caller
// removed the earlier ones, it refuses with ErrAgentDelegationCleanupClaimed.
func (c *Client) ApproveAgentDelegationRequest(ctx context.Context, requestID string, approver subjects.Caller) (*AgentDelegationApproval, string, error) {
	code := newAgentDelegationCode()
	var approval *AgentDelegationApproval
	approve := func(tx *gorm.DB) error {
		now := time.Now().UTC()
		var err error
		if approval, err = checkAgentDelegationApproval(tx, requestID, approver, true, now); err != nil {
			return err
		}
		request, agent := approval.Request, approval.Agent
		userID, _ := approver.Principal.UserID()

		// The caller removed what a revocation left due before this (ClaimAgentDelegationCleanups). A revocation
		// since then records a cleanup that this approval would never remove, and whose removal could remove what
		// the user sets up after it. Revocation takes the agent's lock too, so under it, any cleanup still due is
		// one this approval did not see.
		var pending int64
		if err := tx.Model(new(types.AgentDelegationCleanup)).
			Where("agent_id = ? AND user_id = ? AND delivered_at IS NULL", agent.ID, userID).
			Count(&pending).Error; err != nil {
			return fmt.Errorf("failed to check the cleanups of agent %d for user %d: %w", agent.ID, userID, err)
		}
		if pending > 0 {
			return ErrAgentDelegationCleanupClaimed
		}

		created := approval.Delegation == nil
		if created {
			approval.Delegation = &types.AgentDelegation{
				ID:              newAgentDelegationID(types2.AgentDelegationIDPrefix),
				AgentID:         agent.ID,
				UserID:          userID,
				APIKeyID:        request.APIKeyID,
				FirstApprovedAt: now,
				LastApprovedAt:  now,
			}
			if err := tx.Create(approval.Delegation).Error; err != nil {
				return fmt.Errorf("failed to create the delegation of agent %d for user %d: %w", agent.ID, userID, err)
			}
		} else {
			approval.Delegation.APIKeyID = request.APIKeyID
			approval.Delegation.LastApprovedAt = now
			if err := tx.Model(approval.Delegation).UpdateColumns(map[string]any{
				"api_key_id":       request.APIKeyID,
				"last_approved_at": now,
			}).Error; err != nil {
				return fmt.Errorf("failed to update delegation %s: %w", approval.Delegation.ID, err)
			}
		}

		codeExpiresAt := now.Add(AgentDelegationCodeTTL)
		// The state is part of the condition, so that a request is approved once even where the row lock is not
		// taken.
		result := tx.Model(&types.AgentDelegationRequest{}).
			Where("id = ? AND state = ?", request.ID, types.AgentDelegationRequestPending).
			UpdateColumns(map[string]any{
				"state":            types.AgentDelegationRequestApproved,
				"approved_user_id": userID,
				"approved_at":      now,
				"delegation_id":    approval.Delegation.ID,
				"code_hash":        agentDelegationCodeHash(code),
				"code_expires_at":  codeExpiresAt,
			})
		if result.Error != nil {
			return fmt.Errorf("failed to approve request %s: %w", request.ID, result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrAgentDelegationRequestUnusable
		}
		request.State = types.AgentDelegationRequestApproved
		request.ApprovedUserID = userID
		request.ApprovedAt = &now
		request.DelegationID = approval.Delegation.ID
		request.CodeExpiresAt = &codeExpiresAt

		return recordAdminAuditEventTx(tx, AdminAuditEventInput{
			Actor:        approver.Principal.String(),
			Action:       types.AdminAuditActionAgentDelegationApprove,
			ResourceKind: types.AdminAuditResourceAgentDelegation,
			ResourceID:   approval.Delegation.ID,
			ParentID:     strconv.FormatUint(uint64(agent.ID), 10),
			Details: map[string]any{
				"requestID": request.ID,
				"userID":    strconv.FormatUint(uint64(userID), 10),
				"apiKeyID":  request.APIKeyID,
				"created":   created,
			},
		})
	}
	err := c.db.WithContext(ctx).Transaction(approve)
	if IsUniqueViolation(err) {
		// Two first approvals of the agent for the user at once, where the agent's row lock is not taken, such as on
		// SQLite: the delegation the other created is found and updated this time.
		err = c.db.WithContext(ctx).Transaction(approve)
	}
	if err != nil {
		return nil, "", err
	}
	return approval, code, nil
}

// CancelAgentDelegationRequest cancels a request as approver, once it checks all that GetAgentDelegationApproval
// does, so that only a user who could approve a request learns where it sends the browser back to. It returns the
// cancelled request.
func (c *Client) CancelAgentDelegationRequest(ctx context.Context, requestID string, approver subjects.Caller) (*types.AgentDelegationRequest, error) {
	var request *types.AgentDelegationRequest
	if err := c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		approval, err := checkAgentDelegationApproval(tx, requestID, approver, true, time.Now())
		if err != nil {
			return err
		}
		request = approval.Request
		result := tx.Model(&types.AgentDelegationRequest{}).
			Where("id = ? AND state = ?", request.ID, types.AgentDelegationRequestPending).
			UpdateColumn("state", types.AgentDelegationRequestCancelled)
		if result.Error != nil {
			return fmt.Errorf("failed to cancel request %s: %w", request.ID, result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrAgentDelegationRequestUnusable
		}
		request.State = types.AgentDelegationRequestCancelled
		return nil
	}); err != nil {
		return nil, err
	}
	return request, nil
}

// checkAgentDelegationApproval reads a request and its agent, and checks that approver may approve or cancel it now
// (GetAgentDelegationApproval). With lock, it locks the agent, then the request, then the user's delegation, the order
// in which every change to them takes their locks.
func checkAgentDelegationApproval(tx *gorm.DB, requestID string, approver subjects.Caller, lock bool, now time.Time) (*AgentDelegationApproval, error) {
	userID, ok := approver.Principal.UserID()
	if !ok || userID == 0 {
		return nil, ErrAgentDelegationNoProfile
	}

	request, err := getAgentDelegationRequest(tx, requestID, false)
	if err != nil {
		return nil, err
	}
	agent, err := activeAgent(tx, request.AgentID, lock)
	if err != nil {
		return nil, err
	}
	if lock {
		// Read again under the agent's lock, which every change to the request takes first.
		if request, err = getAgentDelegationRequest(tx, requestID, true); err != nil {
			return nil, err
		}
	}
	if request.State != types.AgentDelegationRequestPending || !now.Before(request.ExpiresAt) {
		return nil, ErrAgentDelegationRequestUnusable
	}
	// The browser is sent to the return URL, so it must still be allowed when it is.
	if err := agentdelegation.CheckReturnURL(request.ReturnURL, agent.AllowedReturnHosts); err != nil {
		return nil, ErrAgentDelegationReturnURLNotAllowed
	}

	if !agentprofile.Matches(agent.Profiles, approver) {
		return nil, ErrAgentDelegationNoProfile
	}

	delegation, err := findAgentDelegation(tx, "agent_id = ? AND user_id = ?", []any{agent.ID, userID}, lock)
	if err != nil {
		return nil, err
	}
	if request.DelegationID != "" && (delegation == nil || delegation.ID != request.DelegationID) {
		// The request asks to approve a delegation again, which is not this user's: another user's, or one that was
		// revoked since.
		named, err := findAgentDelegation(tx, "id = ?", []any{request.DelegationID}, false)
		if err != nil {
			return nil, err
		}
		if named == nil {
			return nil, ErrAgentDelegationRequestUnusable
		}
		return nil, ErrAgentDelegationOtherUser
	}

	return &AgentDelegationApproval{
		Request:    request,
		Agent:      agent,
		Delegation: delegation,
	}, nil
}

// RedeemAgentDelegationCode redeems the code that a user's approval of a request issued, for the agent with agentID,
// with its key apiKeyID, and returns the delegation the approval created or updated. The request must be the agent's
// and approved, the code its own and unexpired, and secret the one whose hash the request was created with. A code is
// redeemed once: a wrong secret uses it up too, so a code that came back to a browser session without the secret, as
// one does when an approval link is forwarded to someone else, can never be redeemed. A code that is wrong, expired or
// presented by another agent is refused without using it up. Every refusal is ErrInvalidAgentDelegationGrant, with a
// message that says why. The agent is recorded as the actor in the admin audit, of a refused redemption that used up
// the code as well.
func (c *Client) RedeemAgentDelegationCode(ctx context.Context, agentID, apiKeyID uint, requestID, code, secret string) (*types.AgentDelegation, error) {
	// A request of another agent is reported as one that does not exist, so that an agent learns nothing of another's
	// requests, and its code is not used up.
	unknown := fmt.Errorf("%w: unknown request", ErrInvalidAgentDelegationGrant)
	if requestID == "" || code == "" {
		return nil, fmt.Errorf("%w: requestID and code are required", ErrInvalidAgentDelegationGrant)
	}

	var (
		delegation *types.AgentDelegation
		refusal    error
	)
	if err := c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		request, err := getAgentDelegationRequest(tx, requestID, false)
		if errors.Is(err, ErrAgentDelegationRequestNotFound) {
			return unknown
		} else if err != nil {
			return err
		}
		if request.AgentID != agentID {
			return unknown
		}
		// The agent's lock first, as every change to its requests and delegations takes it.
		if _, err := activeAgent(tx, agentID, true); err != nil {
			return err
		}
		if request, err = getAgentDelegationRequest(tx, requestID, true); errors.Is(err, ErrAgentDelegationRequestNotFound) {
			return unknown
		} else if err != nil {
			return err
		}

		switch request.State {
		case types.AgentDelegationRequestApproved:
		case types.AgentDelegationRequestPending:
			return fmt.Errorf("%w: the request has not been approved", ErrInvalidAgentDelegationGrant)
		case types.AgentDelegationRequestCancelled:
			return fmt.Errorf("%w: the user cancelled the request", ErrInvalidAgentDelegationGrant)
		default:
			return fmt.Errorf("%w: the code was already used", ErrInvalidAgentDelegationGrant)
		}
		if request.CodeExpiresAt == nil || !now.Before(*request.CodeExpiresAt) {
			return fmt.Errorf("%w: the code has expired", ErrInvalidAgentDelegationGrant)
		}
		if request.CodeHash == "" || subtle.ConstantTimeCompare([]byte(agentDelegationCodeHash(code)), []byte(request.CodeHash)) != 1 {
			return fmt.Errorf("%w: the code is not the request's", ErrInvalidAgentDelegationGrant)
		}

		// From here on, the code is used up whatever happens. It is used only if this update is what used it: on a
		// database without row locks, such as SQLite, two redemptions can both read the request as approved, and only
		// the one whose update changed it may go on.
		used := tx.Model(&types.AgentDelegationRequest{}).
			Where("id = ? AND state = ? AND code_hash = ?", request.ID, types.AgentDelegationRequestApproved, request.CodeHash).
			UpdateColumns(map[string]any{
				"state":     types.AgentDelegationRequestRedeemed,
				"code_hash": "",
			})
		if used.Error != nil {
			return fmt.Errorf("failed to redeem request %s: %w", request.ID, used.Error)
		}
		if used.RowsAffected == 0 {
			return fmt.Errorf("%w: the code was already used", ErrInvalidAgentDelegationGrant)
		}

		details := map[string]any{
			"apiKeyID":     apiKeyID,
			"delegationID": request.DelegationID,
			"userID":       strconv.FormatUint(uint64(request.ApprovedUserID), 10),
			"redeemed":     false,
		}
		audit := AdminAuditEventInput{
			Actor:        principal.Agent(agentID).String(),
			Action:       types.AdminAuditActionAgentDelegationRequestRedeem,
			ResourceKind: types.AdminAuditResourceAgentDelegationRequest,
			ResourceID:   request.ID,
			ParentID:     strconv.FormatUint(uint64(agentID), 10),
			Details:      details,
		}

		if !agentdelegation.SecretMatches(secret, request.SecretHash) {
			details["refusal"] = "secret_mismatch"
			refusal = fmt.Errorf("%w: the secret does not match the request; the code is used up, and the user must approve again", ErrInvalidAgentDelegationGrant)
			return recordAdminAuditEventTx(tx, audit)
		}

		if delegation, err = findAgentDelegation(tx, "id = ? AND agent_id = ? AND user_id = ?", []any{request.DelegationID, agentID, request.ApprovedUserID}, true); err != nil {
			return err
		}
		if delegation == nil {
			details["refusal"] = "delegation_revoked"
			refusal = fmt.Errorf("%w: the delegation was revoked; the user must approve again", ErrInvalidAgentDelegationGrant)
			return recordAdminAuditEventTx(tx, audit)
		}
		delegation.LastUsedAt = &now
		if err := tx.Model(delegation).UpdateColumn("last_used_at", now).Error; err != nil {
			return fmt.Errorf("failed to update delegation %s: %w", delegation.ID, err)
		}
		details["redeemed"] = true
		return recordAdminAuditEventTx(tx, audit)
	}); err != nil {
		return nil, err
	}
	if refusal != nil {
		return nil, refusal
	}
	return delegation, nil
}

// GetAgentDelegation returns the delegation with id, or ErrAgentDelegationNotFound.
func (c *Client) GetAgentDelegation(ctx context.Context, id string) (*types.AgentDelegation, error) {
	return c.getAgentDelegation(ctx, "id = ?", id)
}

// GetAgentDelegationOfAgent returns the delegation with id if it is a delegation of the agent with agentID, and
// ErrAgentDelegationNotFound otherwise, so that a delegation is never found through another agent.
func (c *Client) GetAgentDelegationOfAgent(ctx context.Context, id string, agentID uint) (*types.AgentDelegation, error) {
	return c.getAgentDelegation(ctx, "id = ? AND agent_id = ?", id, agentID)
}

// getAgentDelegation returns the delegation that query, with args, selects, or ErrAgentDelegationNotFound.
func (c *Client) getAgentDelegation(ctx context.Context, query string, args ...any) (*types.AgentDelegation, error) {
	delegation, err := findAgentDelegation(c.db.WithContext(ctx), query, args, false)
	if err != nil {
		return nil, err
	}
	if delegation == nil {
		return nil, ErrAgentDelegationNotFound
	}
	return delegation, nil
}

// TouchAgentDelegation records that the agent got a token from the delegation with id at now.
func (c *Client) TouchAgentDelegation(ctx context.Context, id string, now time.Time) error {
	if err := c.db.WithContext(ctx).Model(&types.AgentDelegation{}).Where("id = ?", id).UpdateColumn("last_used_at", now.UTC()).Error; err != nil {
		return fmt.Errorf("failed to update delegation %s: %w", id, err)
	}
	return nil
}

// ListAgentDelegations returns the delegations of the agent with agentID, in the order they were first approved,
// leaving out those of deleted users, which their cleanup removes.
func (c *Client) ListAgentDelegations(ctx context.Context, agentID uint) ([]types.AgentDelegation, error) {
	var delegations []types.AgentDelegation
	if err := c.db.WithContext(ctx).
		Joins("JOIN users ON users.id = agent_delegations.user_id AND users.deleted_at IS NULL").
		Where("agent_delegations.agent_id = ?", agentID).
		Order("agent_delegations.first_approved_at").Order("agent_delegations.id").
		Find(&delegations).Error; err != nil {
		return nil, fmt.Errorf("failed to list the delegations of agent %d: %w", agentID, err)
	}
	return delegations, nil
}

// UserAgentDelegationAgents returns, by ID, the agents that the delegations of the user with userID are of, in one
// query, leaving out deleted agents.
func (c *Client) UserAgentDelegationAgents(ctx context.Context, userID uint) (map[uint]types.Agent, error) {
	var agents []types.Agent
	if err := c.db.WithContext(ctx).
		Joins("JOIN agent_delegations ON agent_delegations.agent_id = agents.id").
		Where("agent_delegations.user_id = ?", userID).
		Find(&agents).Error; err != nil {
		return nil, fmt.Errorf("failed to get the agents of the delegations of user %d: %w", userID, err)
	}
	byID := make(map[uint]types.Agent, len(agents))
	for _, agent := range agents {
		byID[agent.ID] = agent
	}
	return byID, nil
}

// AgentDelegationUsers returns, by ID, the users that the delegations of the agent with agentID are for, in one query,
// leaving out deleted users. An agent that an "All Obot Users" profile names can have a delegation for every user, so
// they are neither looked up one by one nor named in the query.
func (c *Client) AgentDelegationUsers(ctx context.Context, agentID uint) (map[uint]types.User, error) {
	var users []types.User
	if err := c.db.WithContext(ctx).
		Joins("JOIN agent_delegations ON agent_delegations.user_id = users.id").
		Where("agent_delegations.agent_id = ? AND users.deleted_at IS NULL", agentID).
		Find(&users).Error; err != nil {
		return nil, fmt.Errorf("failed to get the users of the delegations of agent %d: %w", agentID, err)
	}
	byID := make(map[uint]types.User, len(users))
	for i := range users {
		if err := c.decryptUser(ctx, &users[i]); err != nil {
			return nil, err
		}
		byID[users[i].ID] = users[i]
	}
	return byID, nil
}

// ListUserAgentDelegations returns the delegations of the user with userID, in the order they were first approved,
// leaving out those of deleted agents, which their cleanup removes.
func (c *Client) ListUserAgentDelegations(ctx context.Context, userID uint) ([]types.AgentDelegation, error) {
	var delegations []types.AgentDelegation
	if err := c.db.WithContext(ctx).
		Joins("JOIN agents ON agents.id = agent_delegations.agent_id AND agents.deleted_at IS NULL").
		Where("agent_delegations.user_id = ?", userID).
		Order("agent_delegations.first_approved_at").Order("agent_delegations.id").
		Find(&delegations).Error; err != nil {
		return nil, fmt.Errorf("failed to list the delegations of user %d: %w", userID, err)
	}
	return delegations, nil
}

// RevokeAgentDelegation deletes the delegation with id, and the requests that would approve it again or redeem a code
// for it, and returns it. actor, the user or administrator who revoked it, is recorded in the admin audit. Tokens
// minted from it are refused from their next use, on every replica (AuthenticateDelegation). What the user set up
// through the agent is the caller's to remove (agentdelegation.Cleanup): the cleanup it records as due, and the pair's
// unheld earlier ones, are claimed for the caller, and the claim is returned for the caller to complete or release
// (CompleteAgentDelegationCleanups, ReleaseAgentDelegationCleanups). Until then an approval of the pair is refused. A
// delegation that does not exist is ErrAgentDelegationNotFound.
func (c *Client) RevokeAgentDelegation(ctx context.Context, id, actor string) (*types.AgentDelegation, time.Time, error) {
	var (
		delegation *types.AgentDelegation
		claim      time.Time
	)
	if err := c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if delegation, err = findAgentDelegation(tx, "id = ?", []any{id}, false); err != nil {
			return err
		}
		if delegation == nil {
			return ErrAgentDelegationNotFound
		}
		// The agent's lock first, as every change to its requests and delegations takes it. The agent may be deleted
		// already, and its row is kept.
		if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", delegation.AgentID).Take(&types.Agent{}).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("failed to lock agent %d: %w", delegation.AgentID, err)
		}
		requests := tx.Where("delegation_id = ? OR (agent_id = ? AND approved_user_id = ?)", delegation.ID, delegation.AgentID, delegation.UserID).
			Delete(&types.AgentDelegationRequest{})
		if requests.Error != nil {
			return fmt.Errorf("failed to delete the requests of delegation %s: %w", delegation.ID, requests.Error)
		}
		result := tx.Where("id = ?", delegation.ID).Delete(&types.AgentDelegation{})
		if result.Error != nil {
			return fmt.Errorf("failed to delete delegation %s: %w", delegation.ID, result.Error)
		}
		if result.RowsAffected == 0 {
			// Revoked at the same time by someone else, who recorded it.
			return ErrAgentDelegationNotFound
		}
		// The cleanup is recorded durably, in case removing it now fails, and claimed from the start, so that neither
		// delivery nor an approval takes it while the caller's removal runs, which covers the earlier unheld ones too.
		now := time.Now().UTC().Truncate(time.Microsecond)
		claim = now.Add(lifecycleClaimDuration)
		if err := tx.Model(new(types.AgentDelegationCleanup)).
			Where("agent_id = ? AND user_id = ? AND delivered_at IS NULL AND (claimed_until IS NULL OR claimed_until < ?)", delegation.AgentID, delegation.UserID, now).
			UpdateColumn("claimed_until", claim).Error; err != nil {
			return fmt.Errorf("failed to claim the earlier cleanups of delegation %s: %w", delegation.ID, err)
		}
		if err := tx.Create(&types.AgentDelegationCleanup{AgentID: delegation.AgentID, UserID: delegation.UserID, ClaimedUntil: &claim}).Error; err != nil {
			return fmt.Errorf("failed to record the cleanup of delegation %s: %w", delegation.ID, err)
		}
		return recordAdminAuditEventTx(tx, AdminAuditEventInput{
			Actor:        actor,
			Action:       types.AdminAuditActionAgentDelegationRevoke,
			ResourceKind: types.AdminAuditResourceAgentDelegation,
			ResourceID:   delegation.ID,
			ParentID:     strconv.FormatUint(uint64(delegation.AgentID), 10),
			Details: map[string]any{
				"userID":           strconv.FormatUint(uint64(delegation.UserID), 10),
				"requestsDeleted":  requests.RowsAffected,
				"revokedByTheUser": actor == principal.User(delegation.UserID).String(),
			},
		})
	}); err != nil {
		return nil, time.Time{}, err
	}
	return delegation, claim, nil
}

// CompleteAgentDelegationCleanups marks the pending cleanups of the agent with agentID and the user with userID that
// the claim claimedUntil holds (ClaimAgentDelegationCleanups, RevokeAgentDelegation) done, once what the user set up
// through the agent was removed: the removal covers what every revocation of theirs left before the claim. Marking
// them done also keeps a cleanup delivered later from removing what the user sets up for a new approval. A cleanup
// the claim does not hold, such as one a later revocation is still removing, stays due.
func (c *Client) CompleteAgentDelegationCleanups(ctx context.Context, agentID, userID uint, claimedUntil time.Time) error {
	if err := heldCleanups(c.db.WithContext(ctx), agentID, userID, claimedUntil).
		UpdateColumns(map[string]any{"delivered_at": time.Now().UTC(), "claimed_until": nil}).Error; err != nil {
		return fmt.Errorf("failed to complete the cleanups of agent %d for user %d: %w", agentID, userID, err)
	}
	return nil
}

// ClaimAgentDelegationCleanups claims the pending cleanups of the agent with agentID and the user with userID, as
// their delivery does, so that the caller can run the removal itself before anything new is set up for the pair. It
// returns when the claim expires, which names it, or nil when none was pending. It refuses with
// ErrAgentDelegationCleanupClaimed while someone else holds a claim to one, whose removal could remove what is set up
// after it. The rows are locked while they are checked and claimed. A claim that is neither completed
// (CompleteAgentDelegationCleanups) nor released (ReleaseAgentDelegationCleanups) expires, and delivery retries it.
func (c *Client) ClaimAgentDelegationCleanups(ctx context.Context, agentID, userID uint) (*time.Time, error) {
	var claimed *time.Time
	err := c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC().Truncate(time.Microsecond)
		pending, err := lockPendingCleanups(tx, agentID, userID)
		if err != nil {
			return err
		}
		ids := make([]uint, 0, len(pending))
		for _, cleanup := range pending {
			if cleanup.ClaimedUntil != nil && !cleanup.ClaimedUntil.Before(now) {
				return ErrAgentDelegationCleanupClaimed
			}
			ids = append(ids, cleanup.ID)
		}
		if len(ids) == 0 {
			return nil
		}
		until := now.Add(lifecycleClaimDuration)
		if err := tx.Model(new(types.AgentDelegationCleanup)).Where("id IN ?", ids).
			UpdateColumn("claimed_until", until).Error; err != nil {
			return err
		}
		claimed = &until
		return nil
	})
	if err != nil && !errors.Is(err, ErrAgentDelegationCleanupClaimed) {
		return nil, fmt.Errorf("failed to claim the cleanups of agent %d for user %d: %w", agentID, userID, err)
	}
	return claimed, err
}

// ReleaseAgentDelegationCleanups releases the claim that ClaimAgentDelegationCleanups returned as claimedUntil, after
// the removal failed, so that the next attempt, or delivery, can run it without waiting for the claim to expire. A
// claim that has since expired and been taken by a delivery is left alone.
func (c *Client) ReleaseAgentDelegationCleanups(ctx context.Context, agentID, userID uint, claimedUntil time.Time) error {
	if err := heldCleanups(c.db.WithContext(ctx), agentID, userID, claimedUntil).
		UpdateColumn("claimed_until", nil).Error; err != nil {
		return fmt.Errorf("failed to release the cleanups of agent %d for user %d: %w", agentID, userID, err)
	}
	return nil
}

// agentDelegationCleanupOutbox returns the outbox of the cleanups of revoked delegations, whose delivery removes what
// the users set up through the agents with cleanup.
func (c *Client) agentDelegationCleanupOutbox(cleanup agentdelegation.Cleanup) lifecycleOutbox[types.AgentDelegationCleanup, agentDelegationCleanupKey] {
	return lifecycleOutbox[types.AgentDelegationCleanup, agentDelegationCleanupKey]{
		db:   c.db,
		name: "agent delegation cleanup",
		id: func(event types.AgentDelegationCleanup) uint {
			return event.ID
		},
		key: func(event types.AgentDelegationCleanup) agentDelegationCleanupKey {
			return agentDelegationCleanupKey{agentID: event.AgentID, userID: event.UserID}
		},
		deliverer: func(context.Context) func(context.Context, types.AgentDelegationCleanup) error {
			return func(ctx context.Context, event types.AgentDelegationCleanup) error {
				// A batch is claimed at once, and the removals before this one may outlast the claim, which an approval
				// may then have taken over. So the claim is renewed right before the removal, and the pair is skipped
				// if this delivery no longer holds it.
				claim, err := c.renewAgentDelegationCleanupClaim(ctx, event)
				if err != nil {
					return err
				} else if claim == nil {
					return errLifecycleEventSkipped
				}
				if err := RunAgentDelegationCleanup(ctx, cleanup, event.AgentID, event.UserID, *claim); errors.Is(err, ErrAgentDelegationCleanupClaimLost) {
					return errLifecycleEventSkipped
				} else if err != nil {
					return err
				}
				return nil
			}
		},
		logAttrs: func(event types.AgentDelegationCleanup) []any {
			return []any{"agentID", event.AgentID, "userID", event.UserID}
		},
	}
}

// renewAgentDelegationCleanupClaim extends, for another lifecycleClaimDuration, the claim that the delivery of event
// took to the pair's pending cleanups, and returns the renewed claim, or nil if the delivery no longer held it. A
// claim that expired and was taken over, or whose cleanups were completed meanwhile, is not this delivery's any more.
// One that expired but that no one took is still this delivery's: the update is a single statement, so no one takes
// it while it is renewed.
func (c *Client) renewAgentDelegationCleanupClaim(ctx context.Context, event types.AgentDelegationCleanup) (*time.Time, error) {
	if event.ClaimedUntil == nil {
		return nil, nil
	}
	renewed := time.Now().UTC().Truncate(time.Microsecond).Add(lifecycleClaimDuration)
	result := heldCleanups(c.db.WithContext(ctx), event.AgentID, event.UserID, *event.ClaimedUntil).
		UpdateColumn("claimed_until", renewed)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to renew the claim to the cleanups of agent %d for user %d: %w", event.AgentID, event.UserID, result.Error)
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return &renewed, nil
}

// RunAgentDelegationCleanup removes, with cleanup, what the user with userID set up through the agent with agentID,
// under the claim claimedUntil to the pair's pending cleanups: one that RevokeAgentDelegation or
// ClaimAgentDelegationCleanups returned, or that their delivery renewed. The removal must end before the claim expires
// and can be taken over, so it runs for at most agentDelegationCleanupTimeout from when the claim was taken or
// renewed, and its deletion of the pair's upstream OAuth tokens is refused with ErrAgentDelegationCleanupClaimLost
// once the claim is no longer held.
func RunAgentDelegationCleanup(ctx context.Context, cleanup agentdelegation.Cleanup, agentID, userID uint, claimedUntil time.Time) error {
	ctx, cancel := context.WithDeadline(ctx, claimedUntil.Add(agentDelegationCleanupTimeout-lifecycleClaimDuration))
	defer cancel()
	return cleanup.CleanupDelegations(ctx, agentdelegation.Scope{AgentID: agentID, UserID: userID, ClaimedUntil: claimedUntil})
}

// checkAgentDelegationCleanupClaimTx returns ErrAgentDelegationCleanupClaimLost unless claimedUntil still holds a
// pending cleanup of the agent with agentID and the user with userID. The pair's pending cleanups are locked until tx
// ends, so that no one takes the claim over before what tx deletes under it is committed: an approval that would take
// it (ClaimAgentDelegationCleanups) locks the same rows, and waits. A claim that expired but that no one took is still
// held, as its delivery's renewal finds it: nothing can be set up for the pair until someone takes it.
func checkAgentDelegationCleanupClaimTx(tx *gorm.DB, agentID, userID uint, claimedUntil time.Time) error {
	pending, err := lockPendingCleanups(tx, agentID, userID)
	if err != nil {
		return fmt.Errorf("failed to check the claim to the cleanups of agent %d for user %d: %w", agentID, userID, err)
	}
	for _, cleanup := range pending {
		// Compared as instants, so that the zone a database returns a time in does not matter.
		if cleanup.ClaimedUntil != nil && cleanup.ClaimedUntil.Equal(claimedUntil) {
			return nil
		}
	}
	return ErrAgentDelegationCleanupClaimLost
}

// lockPendingCleanups reads and locks the IDs and claims of the pending cleanups of the agent with agentID and the user
// with userID.
func lockPendingCleanups(tx *gorm.DB, agentID, userID uint) ([]types.AgentDelegationCleanup, error) {
	var pending []types.AgentDelegationCleanup
	return pending, tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id", "claimed_until").
		Where("agent_id = ? AND user_id = ? AND delivered_at IS NULL", agentID, userID).
		Find(&pending).Error
}

// heldCleanups narrows db to the pending cleanups of the agent with agentID and the user with userID that the claim
// claimedUntil holds.
func heldCleanups(db *gorm.DB, agentID, userID uint, claimedUntil time.Time) *gorm.DB {
	return db.Model(new(types.AgentDelegationCleanup)).
		Where("agent_id = ? AND user_id = ? AND delivered_at IS NULL AND claimed_until = ?", agentID, userID, claimedUntil)
}

// deliverAgentDelegationCleanups removes, with cleanup, what users set up through agents whose delegations were
// revoked, when removing it at revocation failed, and prunes old delivered cleanups.
func (c *Client) deliverAgentDelegationCleanups(ctx context.Context, cleanup agentdelegation.Cleanup) error {
	return c.agentDelegationCleanupOutbox(cleanup).deliver(ctx)
}

// runAgentDelegationCleanups, until ctx is done, deletes expired requests every agentDelegationRequestCleanupInterval,
// and delivers the due cleanups of revoked delegations with cleanup every lifecycleDeliveryInterval.
func (c *Client) runAgentDelegationCleanups(ctx context.Context, cleanup agentdelegation.Cleanup) {
	requests := time.NewTicker(agentDelegationRequestCleanupInterval)
	defer requests.Stop()
	cleanups := time.NewTicker(lifecycleDeliveryInterval)
	defer cleanups.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-requests.C:
			if deleted, err := c.DeleteExpiredAgentDelegationRequests(ctx, now); err != nil {
				slog.Error("Failed to delete expired agent delegation requests", "error", err)
			} else if deleted > 0 {
				slog.Debug("Deleted expired agent delegation requests", "count", deleted)
			}
		case <-cleanups.C:
			if err := c.deliverAgentDelegationCleanups(ctx, cleanup); err != nil && ctx.Err() == nil {
				slog.Error("Failed to remove what users set up through agents whose delegations were revoked", "error", err)
			}
		}
	}
}

// DeleteAgentDelegationsOfAgent deletes every delegation and request of the agent with agentID, which was deleted. It
// is idempotent.
func (c *Client) DeleteAgentDelegationsOfAgent(ctx context.Context, agentID uint) (int64, error) {
	var deleted int64
	if err := c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("agent_id = ?", agentID).Delete(&types.AgentDelegationRequest{}).Error; err != nil {
			return fmt.Errorf("failed to delete the approval requests of agent %d: %w", agentID, err)
		}
		result := tx.Where("agent_id = ?", agentID).Delete(&types.AgentDelegation{})
		if result.Error != nil {
			return fmt.Errorf("failed to delete the delegations of agent %d: %w", agentID, result.Error)
		}
		deleted = result.RowsAffected
		return nil
	}); err != nil {
		return 0, err
	}
	return deleted, nil
}

// DeleteAgentDelegationsOfUser deletes every delegation of the user with userID, which was deleted, and every request
// the user approved. It is idempotent.
func (c *Client) DeleteAgentDelegationsOfUser(ctx context.Context, userID uint) (int64, error) {
	var deleted int64
	if err := c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("approved_user_id = ?", userID).Delete(&types.AgentDelegationRequest{}).Error; err != nil {
			return fmt.Errorf("failed to delete the approval requests of user %d: %w", userID, err)
		}
		var delegations []types.AgentDelegation
		if err := tx.Where("user_id = ?", userID).Find(&delegations).Error; err != nil {
			return fmt.Errorf("failed to list the delegations of user %d: %w", userID, err)
		}
		result := tx.Where("user_id = ?", userID).Delete(&types.AgentDelegation{})
		if result.Error != nil {
			return fmt.Errorf("failed to delete the delegations of user %d: %w", userID, result.Error)
		}
		deleted = result.RowsAffected
		// A user has a delegation per agent at most, so each is recorded, as a revocation by Obot. An agent's deletion
		// instead counts its delegations in the agent's own event.
		for _, delegation := range delegations {
			if err := recordAdminAuditEventTx(tx, AdminAuditEventInput{
				Actor:        types.AdminAuditActorSystem,
				Action:       types.AdminAuditActionAgentDelegationRevoke,
				ResourceKind: types.AdminAuditResourceAgentDelegation,
				ResourceID:   delegation.ID,
				ParentID:     strconv.FormatUint(uint64(delegation.AgentID), 10),
				Details:      map[string]any{"userID": strconv.FormatUint(uint64(userID), 10), "reason": "the user was deleted"},
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	return deleted, nil
}

// AuthenticateDelegation returns what a token with which an agent acts on behalf of a user authenticates against: the
// delegation with delegationID, of the agent with agentID and the user with userID, must exist, both the agent and the
// user must be active, and the key with apiKeyID that minted the token must be the agent's and neither revoked nor
// expired. Anything else is an *AgentDelegationInvalidError.
//
// It reads all of that in one query, and the user's groups and role in one more, on every request: nothing is cached,
// so a revocation, or a change to the agent, the user or the key, applies to the next request on every replica.
func (c *Client) AuthenticateDelegation(ctx context.Context, delegationID string, agentID, userID, apiKeyID uint) (*DelegationAuthentication, error) {
	if delegationID == "" || agentID == 0 || userID == 0 || apiKeyID == 0 {
		return nil, &AgentDelegationInvalidError{Reason: "the token names no delegation, agent, user or key"}
	}
	db := c.db.WithContext(ctx)
	columns := make([]string, 0, 64)
	for _, model := range []struct {
		value         any
		table, prefix string
	}{
		{value: &types.Agent{}, table: "agents", prefix: "agent__"},
		{value: &types.APIKey{}, table: "api_keys", prefix: "key__"},
		{value: &types.User{}, table: "users", prefix: "user__"},
	} {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(model.value); err != nil {
			return nil, fmt.Errorf("failed to read the schema of %s: %w", model.table, err)
		}
		for _, name := range stmt.Schema.DBNames {
			columns = append(columns, model.table+"."+name+" AS "+model.prefix+name)
		}
	}

	var rows []delegationAuthenticationRow
	if err := db.Model(&types.AgentDelegation{}).
		Select(strings.Join(columns, ", ")).
		Joins("JOIN agents ON agents.id = agent_delegations.agent_id AND agents.deleted_at IS NULL AND agents.disabled_at IS NULL").
		Joins("JOIN users ON users.id = agent_delegations.user_id AND users.deleted_at IS NULL AND users.disabled_at IS NULL").
		Joins("JOIN api_keys ON api_keys.id = ? AND api_keys.agent_id = agent_delegations.agent_id AND api_keys.revoked_at IS NULL AND (api_keys.expires_at IS NULL OR api_keys.expires_at > ?)", apiKeyID, time.Now().UTC()).
		Where("agent_delegations.id = ? AND agent_delegations.agent_id = ? AND agent_delegations.user_id = ?", delegationID, agentID, userID).
		Limit(1).
		Scan(&rows).Error; err != nil {
		return nil, &AgentAccessLookupError{AgentID: agentID, Err: fmt.Errorf("failed to check delegation %s: %w", delegationID, err)}
	}
	if len(rows) == 0 {
		return nil, &AgentDelegationInvalidError{Reason: "the delegation was revoked, its agent or user is not active, or the key that minted the token is no longer valid"}
	}
	row := rows[0]

	var groupIDs []string
	if err := db.Table("groups").
		Joins("JOIN group_memberships ON groups.id = group_memberships.group_id").
		Where("group_memberships.user_id = ?", userID).
		Pluck("groups.id", &groupIDs).Error; err != nil {
		return nil, &UserAccessLookupError{UserID: userID, Err: fmt.Errorf("failed to list auth provider groups for user: %w", err)}
	}
	if err := c.decryptUser(ctx, &row.User); err != nil {
		return nil, &UserAccessLookupError{UserID: userID, Err: err}
	}
	role, err := c.ResolveUserEffectiveRole(ctx, &row.User, groupIDs)
	if err != nil {
		return nil, &UserAccessLookupError{UserID: userID, Err: fmt.Errorf("failed to resolve effective role: %w", err)}
	}
	row.User.Role = role

	return &DelegationAuthentication{Agent: &row.Agent, Key: &row.Key, User: &row.User, GroupIDs: groupIDs}, nil
}

// DeleteExpiredAgentDelegationRequests deletes the requests that can no longer be used at now: those that expired
// longer ago than a code issued just before their expiry lasts. It returns how many it deleted.
func (c *Client) DeleteExpiredAgentDelegationRequests(ctx context.Context, now time.Time) (int64, error) {
	result := c.db.WithContext(ctx).Where("expires_at < ?", now.UTC().Add(-AgentDelegationCodeTTL)).Delete(&types.AgentDelegationRequest{})
	if result.Error != nil {
		return 0, fmt.Errorf("failed to delete expired agent delegation requests: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// getAgentDelegationRequest reads the request with id, locking it with lock. One that does not exist is
// ErrAgentDelegationRequestNotFound.
func getAgentDelegationRequest(tx *gorm.DB, id string, lock bool) (*types.AgentDelegationRequest, error) {
	if lock {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	request := new(types.AgentDelegationRequest)
	if err := tx.Where("id = ?", id).Take(request).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAgentDelegationRequestNotFound
	} else if err != nil {
		return nil, fmt.Errorf("failed to read agent delegation request %s: %w", id, err)
	}
	return request, nil
}

// findAgentDelegation returns the delegation that query, with args, selects, locking it with lock, or nil if there is
// none.
func findAgentDelegation(tx *gorm.DB, query string, args []any, lock bool) (*types.AgentDelegation, error) {
	if lock {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	delegation := new(types.AgentDelegation)
	if err := tx.Where(query, args...).Take(delegation).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("failed to read agent delegation: %w", err)
	}
	return delegation, nil
}

// activeAgent reads the agent with id, locking it with lock. It must be active: a disabled, deleted or missing one is
// an *AgentAccessDeniedError, and one that cannot be read an *AgentAccessLookupError.
func activeAgent(tx *gorm.DB, id uint, lock bool) (*types.Agent, error) {
	if lock {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	agent := new(types.Agent)
	if err := tx.Where("id = ?", id).Take(agent).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, &AgentAccessDeniedError{AgentID: id, Status: types2.UserStatusDeleted}
	} else if err != nil {
		return nil, &AgentAccessLookupError{AgentID: id, Err: err}
	}
	if status := agent.Status(); status != types2.UserStatusActive {
		return nil, &AgentAccessDeniedError{AgentID: id, Status: status}
	}
	return agent, nil
}

// newAgentDelegationID returns a random ID with prefix, unguessable since a request's ID is all its approval link
// carries.
func newAgentDelegationID(prefix string) string {
	id := make([]byte, 16)
	// crypto/rand.Read never fails; it crashes the program instead.
	_, _ = rand.Read(id)
	return prefix + hex.EncodeToString(id)
}

// newAgentDelegationCode returns a random code, of which only agentDelegationCodeHash is stored.
func newAgentDelegationCode() string {
	code := make([]byte, 32)
	_, _ = rand.Read(code)
	return base64.RawURLEncoding.EncodeToString(code)
}

// agentDelegationCodeHash returns the digest of a code that is stored in its place.
func agentDelegationCodeHash(code string) string {
	digest := sha256.Sum256([]byte(code))
	return hex.EncodeToString(digest[:])
}

func (e *AgentDelegationInvalidError) Error() string {
	return AgentDelegationInvalidCode + ": " + e.Reason
}
