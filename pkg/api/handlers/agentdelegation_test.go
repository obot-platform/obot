package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/agentdelegation"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	gclient "github.com/obot-platform/obot/pkg/gateway/client"
	gserver "github.com/obot-platform/obot/pkg/gateway/server"
	gt "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/hash"
	"github.com/obot-platform/obot/pkg/jwt/persistent"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	delegationTestServerURL = "http://obot.test"
	delegationTestReturnURL = "https://agent.example.com/callback?session=s1"
	delegationTestVMCP      = "vmcp1delegated"
	delegationTestProfile   = "vp1delegated"
	delegationTestPolicy    = "map1delegated"
	delegationTestSkillRule = "sar1delegated"
)

var (
	// The secrets of two browser sessions with the agent.
	delegationSecretA = strings.Repeat("A", 43)
	delegationSecretB = strings.Repeat("B", 43)
)

// recordingCleanup records the scopes it is asked to clean up, and fails with err if it is set.
type recordingCleanup struct {
	lock   sync.Mutex
	scopes []agentdelegation.Scope
	// claims and deadlines are the claim each removal in scopes ran under, and its context's deadline.
	claims    []time.Time
	deadlines []time.Time
	err       error
	// during, when set, runs at the start of each removal, while it is running.
	during func(agentdelegation.Scope)
}

// delegationFixture serves the agent admin API and the delegation routes from a real gateway database and token
// service, behind the server's authorizer, as the server does. Its agent has a key, a profile for every user, the
// return host agent.example.com, and a vMCP profile, model access policy and skill access rule that name it. Alice and
// Bob are basic users.
type delegationFixture struct {
	*agentIdentityFixture
	tokens      *persistent.TokenService
	cleanup     *recordingCleanup
	authorizer  *authz.Authorizer
	delegations http.Handler
	routes      []string

	agent types.AgentIdentity
	key   types.AgentAPIKeyCreateResponse
	alice user.Info
	bob   user.Info
	admin user.Info
}

func (r *recordingCleanup) CleanupDelegations(ctx context.Context, scope agentdelegation.Scope) error {
	if r.during != nil {
		r.during(scope)
	}
	r.lock.Lock()
	defer r.lock.Unlock()
	deadline, _ := ctx.Deadline()
	r.scopes = append(r.scopes, agentdelegation.Scope{AgentID: scope.AgentID, UserID: scope.UserID})
	r.claims = append(r.claims, scope.ClaimedUntil)
	r.deadlines = append(r.deadlines, deadline)
	return r.err
}

func newDelegationFixture(t *testing.T) *delegationFixture {
	t.Helper()

	f := &delegationFixture{
		agentIdentityFixture: newAgentIdentityFixture(t),
		cleanup:              &recordingCleanup{},
	}
	f.admin = f.caller
	tokens, err := persistent.NewTokenService(delegationTestServerURL, f.gateway)
	require.NoError(t, err)
	require.NoError(t, tokens.EnsureJWK(t.Context()))
	f.tokens = tokens
	f.authorizer = authz.NewAuthorizer(f.gateway, f.storage, f.storage, false, nil, nil, nil)

	mux := http.NewServeMux()
	NewAgentDelegationHandler(tokens, f.cleanup, delegationTestServerURL+"/").RegisterRoutes(func(pattern string, handle api.HandlerFunc) {
		f.routes = append(f.routes, pattern)
		f.handle(mux, pattern, handle)
	})
	f.delegations = mux

	f.alice = f.createUser("alice", types.RoleBasic)
	f.bob = f.createUser("bob", types.RoleBasic)

	f.agent = f.createAgent(types.AgentIdentityManifest{
		DisplayName:        "assistant",
		Description:        "answers questions",
		Profiles:           []types.AgentProfile{{Name: "everyone", Subjects: everyUser()}},
		AllowedReturnHosts: []string{"Agent.Example.com", "localhost:3000"},
	})
	f.key = f.createKey(f.agent.ID, types.AgentAPIKeyCreateRequest{Name: "web", CanAccessLLMProxy: true})
	named := []types.Subject{{Type: types.SubjectTypeAgent, ID: f.agent.ID}}
	for _, obj := range []kclient.Object{
		&v1.VMCP{
			Name: delegationTestVMCP, Namespace: system.DefaultNamespace,
			Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
				DisplayName: "Docs",
				Profiles:    []types.VMCPProfile{{ID: delegationTestProfile, Name: "read only", Subjects: named}},
			}},
		},
		&v1.ModelAccessPolicy{
			Name: delegationTestPolicy, Namespace: system.DefaultNamespace,
			Spec: v1.ModelAccessPolicySpec{Manifest: types.ModelAccessPolicyManifest{DisplayName: "Models", Subjects: named}},
		},
		&v1.SkillAccessRule{
			Name: delegationTestSkillRule, Namespace: system.DefaultNamespace,
			Spec: v1.SkillAccessRuleSpec{Manifest: types.SkillAccessRuleManifest{DisplayName: "Skills", Subjects: named}},
		},
	} {
		require.NoError(t, f.storage.Create(t.Context(), obj))
	}
	return f
}

// handle serves pattern on mux with handle as f.caller, behind the authorizer, as the server does.
func (f *delegationFixture) handle(mux *http.ServeMux, pattern string, handle api.HandlerFunc) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		// The server authorizes a request before its handler runs, and answers a refusal like this.
		if !f.authorizer.Authorize(r, f.caller) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		err := handle(api.Context{ResponseWriter: w, Request: r, GatewayClient: f.gateway, Storage: f.storage, User: f.caller})
		if httpErr, ok := errors.AsType[*types.ErrHTTP](err); ok {
			http.Error(w, httpErr.Message, httpErr.Code)
		} else if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
}

// createUser creates a user with role, and returns them as their browser session authenticates them.
func (f *delegationFixture) createUser(name string, role types.Role) user.Info {
	f.t.Helper()
	email := name + "@example.com"
	u := &gt.User{
		Username:       name,
		HashedUsername: hash.String(name),
		Email:          email,
		HashedEmail:    hash.String(email),
		DisplayName:    strings.ToUpper(name[:1]) + name[1:],
		Role:           role,
	}
	require.NoError(f.t, f.db.Create(u).Error)
	info, err := f.gateway.UserInfoByID(f.t.Context(), u.ID)
	require.NoError(f.t, err)
	return info
}

// serve makes a request of the delegation routes as caller.
func (f *delegationFixture) serve(caller user.Info, req *http.Request) *httptest.ResponseRecorder {
	f.t.Helper()
	f.caller = caller
	defer func() { f.caller = f.admin }()
	rec := httptest.NewRecorder()
	f.delegations.ServeHTTP(rec, req)
	return rec
}

func newJSONRequest(t *testing.T, method, path string, body any) *http.Request {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		require.NoError(t, err)
	}
	return httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(data))
}

// asAgent makes a request as an agent with key, authenticated as the server's API key authenticator does.
func (f *delegationFixture) asAgent(key, method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	req := newJSONRequest(f.t, method, path, body)
	return f.serve(f.keyPrincipal(req, key), req)
}

// keyPrincipal sets key as req's credential, and returns the principal the server's API key authenticator builds.
func (f *delegationFixture) keyPrincipal(req *http.Request, key string) user.Info {
	f.t.Helper()
	req.Header.Set("Authorization", "Bearer "+key)
	response, ok, err := gserver.NewAPIKeyAuthenticator(f.gateway).AuthenticateRequest(req)
	require.NoError(f.t, err)
	require.True(f.t, ok, "the agent's key authenticates")
	return response.User
}

// setProfiles replaces the profiles of the fixture's agent.
func (f *delegationFixture) setProfiles(profiles ...types.AgentProfile) {
	f.t.Helper()
	f.call(http.StatusOK, http.MethodPut, "/api/agents/"+f.agent.ID, types.AgentIdentityManifest{
		DisplayName:        "assistant",
		Profiles:           profiles,
		AllowedReturnHosts: f.agent.AllowedReturnHosts,
	}, nil)
}

// requireRefusedOnceDisabled requires that a request with the agent's key, authenticated before the agent is disabled,
// is refused once it is.
func (f *delegationFixture) requireRefusedOnceDisabled(path string, body any) {
	f.t.Helper()
	req := newJSONRequest(f.t, http.MethodPost, path, body)
	caller := f.keyPrincipal(req, f.key.Key)
	f.call(http.StatusOK, http.MethodPost, "/api/agents/"+f.agent.ID+"/disable", nil, nil)
	requireStatus(f.t, f.serve(caller, req), http.StatusForbidden, "")
}

// asUser makes a request as a signed-in user's browser on Obot's own pages.
func (f *delegationFixture) asUser(caller user.Info, method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	req := newJSONRequest(f.t, method, path, body)
	if method != http.MethodGet {
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	return f.serve(caller, req)
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	require.Equal(t, status, rec.Code, rec.Body.String())
	var out T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return out
}

func s256(secret string) string {
	digest := sha256.Sum256([]byte(secret))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// requestApproval asks for approval as the fixture's agent, from the browser session with secret.
func (f *delegationFixture) requestApproval(secret string) types.AgentDelegationRequestCreated {
	f.t.Helper()
	return decode[types.AgentDelegationRequestCreated](f.t, f.asAgent(f.key.Key, http.MethodPost, "/api/agent-delegations", types.AgentDelegationRequestCreate{
		ReturnURL:  delegationTestReturnURL,
		SecretHash: s256(secret),
	}), http.StatusCreated)
}

// approve approves a request as approver, and returns the code from the URL their browser is sent to.
func (f *delegationFixture) approve(approver user.Info, requestID string) string {
	f.t.Helper()
	redirect := decode[types.AgentDelegationRedirect](f.t, f.asUser(approver, http.MethodPost, "/api/agent-delegation-requests/"+requestID+"/approve", nil), http.StatusOK)
	u, err := url.Parse(redirect.RedirectURL)
	require.NoError(f.t, err)
	require.Equal(f.t, "agent.example.com", u.Host)
	require.Equal(f.t, "/callback", u.Path)
	require.Equal(f.t, "s1", u.Query().Get("session"))
	require.Equal(f.t, requestID, u.Query().Get("requestID"))
	require.NotEmpty(f.t, u.Query().Get("code"))
	return u.Query().Get("code")
}

func (f *delegationFixture) redeem(key, requestID, code, secret string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.asAgent(key, http.MethodPost, "/api/agent-delegations/token", types.AgentDelegationTokenRequest{
		GrantType: types.AgentDelegationGrantCode,
		RequestID: requestID,
		Code:      code,
		Secret:    secret,
	})
}

func (f *delegationFixture) mint(key, delegationID string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.asAgent(key, http.MethodPost, "/api/agent-delegations/token", types.AgentDelegationTokenRequest{
		GrantType:    types.AgentDelegationGrantDelegation,
		DelegationID: delegationID,
	})
}

// delegate runs the whole approval for u in the session that asked, and returns the token the agent gets.
func (f *delegationFixture) delegate(u user.Info) types.AgentDelegationToken {
	f.t.Helper()
	request := f.requestApproval(delegationSecretA)
	code := f.approve(u, request.RequestID)
	return decode[types.AgentDelegationToken](f.t, f.redeem(f.key.Key, request.RequestID, code, delegationSecretA), http.StatusOK)
}

func requireStatus(t *testing.T, rec *httptest.ResponseRecorder, status int, contains string) {
	t.Helper()
	require.Equal(t, status, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), contains)
}

func TestAgentDelegationOverHTTP(t *testing.T) {
	f := newDelegationFixture(t)

	// The agent's allowed return hosts are part of the agent.
	require.Equal(t, []string{"agent.example.com", "localhost:3000"}, f.agent.AllowedReturnHosts)

	// The agent asks for approval, with a login hint for sign-in.
	before := time.Now()
	created := decode[types.AgentDelegationRequestCreated](t, f.asAgent(f.key.Key, http.MethodPost, "/api/agent-delegations", types.AgentDelegationRequestCreate{
		ReturnURL:  delegationTestReturnURL,
		SecretHash: s256(delegationSecretA),
		LoginHint:  "alice@example.com",
	}), http.StatusCreated)
	require.True(t, strings.HasPrefix(created.RequestID, types.AgentDelegationRequestIDPrefix))
	require.Equal(t, delegationTestServerURL+"/agents/approve/"+created.RequestID+"?login_hint=alice%40example.com", created.ApprovalURL)
	require.WithinDuration(t, before.Add(gclient.AgentDelegationRequestTTL), created.ExpiresAt.Time, 5*time.Second)

	// Alice opens the link, and sees the agent and what it may do for her.
	request := decode[types.AgentDelegationApprovalRequest](t, f.asUser(f.alice, http.MethodGet, "/api/agent-delegation-requests/"+created.RequestID, nil), http.StatusOK)
	require.Equal(t, types.AgentDelegationApprovalRequest{
		ID: created.RequestID,
		Agent: types.AgentDelegationAgent{
			ID:          f.agent.ID,
			DisplayName: "assistant",
			Description: "answers questions",
			Status:      types.UserStatusActive,
		},
		ExpiresAt: created.ExpiresAt,
		Access: types.AgentDelegationAccess{
			VMCPs: []types.AgentDelegationVMCPAccess{{
				VMCPID:          delegationTestVMCP,
				VMCPDisplayName: "Docs",
				Profiles:        []types.AgentDelegationVMCPProfile{{ID: delegationTestProfile, Name: "read only"}},
			}},
			ModelAccessPolicies: []types.AgentIdentityPolicyAccess{{ID: delegationTestPolicy, DisplayName: "Models"}},
			SkillAccessRules:    []types.AgentIdentityPolicyAccess{{ID: delegationTestSkillRule, DisplayName: "Skills"}},
		},
		// Only the host her browser goes back to, not the rest of the return URL, which is the agent's.
		ReturnHost: "agent.example.com",
	}, request)

	// She approves, and her browser goes back to the agent with a code, which the agent redeems with the secret it
	// kept in her session, for a token that acts on her behalf.
	code := f.approve(f.alice, created.RequestID)
	before = time.Now()
	token := decode[types.AgentDelegationToken](t, f.redeem(f.key.Key, created.RequestID, code, delegationSecretA), http.StatusOK)
	require.True(t, strings.HasPrefix(token.DelegationID, types.AgentDelegationIDPrefix))
	require.Equal(t, "Bearer", token.TokenType)
	require.WithinDuration(t, before.Add(persistent.DelegatedTokenTTL), token.ExpiresAt.Time, 5*time.Second)
	require.Equal(t, types.AgentDelegationUser{ID: f.alice.GetUID(), Email: "alice@example.com", DisplayName: "Alice", Status: types.UserStatusActive}, token.User)

	agentID, keyID := uintOf(t, f.agent.ID), f.key.ID
	decoded, err := f.tokens.DecodeDelegatedToken(t.Context(), token.AccessToken)
	require.NoError(t, err)
	require.Equal(t, agentID, decoded.AgentID)
	require.Equal(t, uintOf(t, f.alice.GetUID()), decoded.UserID)
	require.Equal(t, token.DelegationID, decoded.DelegationID)
	require.Equal(t, keyID, decoded.APIKeyID, "the calling key mints the token")
	// No other decoder accepts it.
	_, err = f.tokens.DecodeToken(t.Context(), token.AccessToken)
	require.ErrorIs(t, err, persistent.ErrDelegatedToken)

	// The code is used once.
	requireStatus(t, f.redeem(f.key.Key, created.RequestID, code, delegationSecretA), http.StatusBadRequest, "already used")

	// Later tokens come from the delegation, with any key of the agent, which mints them.
	stored, err := f.gateway.GetAgentDelegation(t.Context(), token.DelegationID)
	require.NoError(t, err)
	firstUse := *stored.LastUsedAt
	time.Sleep(5 * time.Millisecond)
	otherKey := f.createKey(f.agent.ID, types.AgentAPIKeyCreateRequest{Name: "worker", MCPServerIDs: []string{"*"}})
	again := decode[types.AgentDelegationToken](t, f.mint(otherKey.Key, token.DelegationID), http.StatusOK)
	require.Equal(t, token.DelegationID, again.DelegationID)
	require.NotEqual(t, token.AccessToken, again.AccessToken)
	decoded, err = f.tokens.DecodeDelegatedToken(t.Context(), again.AccessToken)
	require.NoError(t, err)
	require.Equal(t, otherKey.ID, decoded.APIKeyID)
	stored, err = f.gateway.GetAgentDelegation(t.Context(), token.DelegationID)
	require.NoError(t, err)
	require.True(t, stored.LastUsedAt.After(firstUse), "the delegation's last use moves")

	// Approving again keeps the delegation.
	require.Equal(t, token.DelegationID, f.delegate(f.alice).DelegationID)

	// Alice sees the agent acting for her, and an administrator sees Alice among the agent's delegations.
	mine := decode[types.AgentDelegationList](t, f.asUser(f.alice, http.MethodGet, "/api/me/agent-delegations", nil), http.StatusOK)
	require.Len(t, mine.Items, 1)
	require.Equal(t, token.DelegationID, mine.Items[0].ID)
	require.Equal(t, "assistant", mine.Items[0].Agent.DisplayName)
	require.NotNil(t, mine.Items[0].LastUsedAt)
	require.Empty(t, decode[types.AgentDelegationList](t, f.asUser(f.bob, http.MethodGet, "/api/me/agent-delegations", nil), http.StatusOK).Items)
	listed := decode[types.AgentDelegationList](t, f.asUser(f.admin, http.MethodGet, "/api/agents/"+f.agent.ID+"/delegations", nil), http.StatusOK)
	require.Len(t, listed.Items, 1)
	require.Equal(t, token.User, listed.Items[0].User)
	require.False(t, listed.Items[0].FirstApprovedAt.IsZero())
	require.True(t, listed.Items[0].LastApprovedAt.Time.After(listed.Items[0].FirstApprovedAt.Time))

	// Each step is in the admin change audit, with who did it.
	events, _, err := f.gateway.ListAdminAuditEvents(t.Context(), gclient.AdminAuditEventOptions{
		Actions: []string{
			gt.AdminAuditActionAgentDelegationRequestCreate,
			gt.AdminAuditActionAgentDelegationApprove,
			gt.AdminAuditActionAgentDelegationRequestRedeem,
		},
		Oldest: true,
	})
	require.NoError(t, err)
	var actions []string
	for _, event := range events {
		actions = append(actions, event.Action+" by "+event.ActorUserID)
	}
	agentActor, aliceActor := principal.Agent(agentID).String(), f.alice.GetUID()
	require.Equal(t, []string{
		gt.AdminAuditActionAgentDelegationRequestCreate + " by " + agentActor,
		gt.AdminAuditActionAgentDelegationApprove + " by " + aliceActor,
		gt.AdminAuditActionAgentDelegationRequestRedeem + " by " + agentActor,
		gt.AdminAuditActionAgentDelegationRequestCreate + " by " + agentActor,
		gt.AdminAuditActionAgentDelegationApprove + " by " + aliceActor,
		gt.AdminAuditActionAgentDelegationRequestRedeem + " by " + agentActor,
	}, actions)

	// The audit API names the agent as the actor of its steps.
	list, err := callAdminAuditEvents(t, f.gateway, "resourceKind="+gt.AdminAuditResourceAgentDelegationRequest)
	require.NoError(t, err)
	require.NotEmpty(t, list.Items)
	require.Equal(t, types.AuditLogActor{ActorType: types.AuditLogActorTypeAgent, ID: f.agent.ID, DisplayName: "assistant"}, list.Items[0].Actor)
	require.Equal(t, f.agent.ID, list.Items[0].ParentID)
}

// TestForwardedApprovalLinkOverHTTP is the attack Arcade calls COAT, end to end: a user of the agent forwards the
// approval link of their session to a victim, who approves it. The victim's browser takes the code back to the agent
// in the victim's own session, whose secret is not the one the request was made with, so the code is refused and used
// up. The one who forwarded the link never gets a token for the victim.
func TestForwardedApprovalLinkOverHTTP(t *testing.T) {
	f := newDelegationFixture(t)

	// Session A asks, and Bob approves the forwarded link.
	created := f.requestApproval(delegationSecretA)
	code := f.approve(f.bob, created.RequestID)

	// The code comes back in Bob's session B.
	requireStatus(t, f.redeem(f.key.Key, created.RequestID, code, delegationSecretB), http.StatusBadRequest, "secret does not match")
	// Session A, had it the code, could no longer redeem it.
	requireStatus(t, f.redeem(f.key.Key, created.RequestID, code, delegationSecretA), http.StatusBadRequest, "already used")
	// A session with no secret at all, or with one that is not even well formed, uses the code up the same way.
	for _, secret := range []string{"", "short"} {
		created = f.requestApproval(delegationSecretA)
		code = f.approve(f.bob, created.RequestID)
		requireStatus(t, f.redeem(f.key.Key, created.RequestID, code, secret), http.StatusBadRequest, "secret does not match")
		requireStatus(t, f.redeem(f.key.Key, created.RequestID, code, delegationSecretA), http.StatusBadRequest, "already used")
	}

	// Bob sees that he approved the agent, and can revoke it; the agent never learned the delegation's ID.
	mine := decode[types.AgentDelegationList](t, f.asUser(f.bob, http.MethodGet, "/api/me/agent-delegations", nil), http.StatusOK)
	require.Len(t, mine.Items, 1)
	require.Nil(t, mine.Items[0].LastUsedAt, "no token was ever minted")
}

func TestAgentDelegationRequestRefusalsOverHTTP(t *testing.T) {
	f := newDelegationFixture(t)
	create := func(key string, body any) *httptest.ResponseRecorder {
		return f.asAgent(key, http.MethodPost, "/api/agent-delegations", body)
	}
	valid := types.AgentDelegationRequestCreate{ReturnURL: delegationTestReturnURL, SecretHash: s256(delegationSecretA)}

	other := f.createAgent(types.AgentIdentityManifest{DisplayName: "other", AllowedReturnHosts: []string{"agent.example.com"}})
	otherKey := f.createKey(other.ID, types.AgentAPIKeyCreateRequest{Name: "web", CanAccessLLMProxy: true})
	noHosts := f.createAgent(types.AgentIdentityManifest{DisplayName: "no hosts"})
	noHostsKey := f.createKey(noHosts.ID, types.AgentAPIKeyCreateRequest{Name: "web", CanAccessLLMProxy: true})
	theirs := f.delegate(f.alice)

	for _, tt := range []struct {
		name     string
		key      string
		body     any
		contains string
	}{
		{
			name:     "another host",
			body:     types.AgentDelegationRequestCreate{ReturnURL: "https://evil.example.com/callback", SecretHash: valid.SecretHash},
			contains: "not an allowed return host",
		},
		{
			name:     "http to a host that is not a loopback",
			body:     types.AgentDelegationRequestCreate{ReturnURL: "http://agent.example.com/callback", SecretHash: valid.SecretHash},
			contains: "must use https",
		},
		{
			name:     "an agent with no allowed hosts",
			key:      noHostsKey.Key,
			body:     valid,
			contains: "no allowed return hosts",
		},
		{
			name:     "a malformed secret hash",
			body:     types.AgentDelegationRequestCreate{ReturnURL: delegationTestReturnURL, SecretHash: "not-a-hash"},
			contains: "secretHash",
		},
		{
			name:     "another agent's delegation",
			key:      otherKey.Key,
			body:     types.AgentDelegationRequestCreate{ReturnURL: delegationTestReturnURL, SecretHash: valid.SecretHash, DelegationID: theirs.DelegationID},
			contains: "is not a delegation of the agent",
		},
		{
			name:     "an unknown field",
			body:     map[string]string{"returnURL": delegationTestReturnURL, "secretHash": valid.SecretHash, "secret": delegationSecretA},
			contains: "unknown field",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			key := tt.key
			if key == "" {
				key = f.key.Key
			}
			requireStatus(t, create(key, tt.body), http.StatusBadRequest, tt.contains)
		})
	}

	// Plain http to a loopback host on the list is allowed, for development.
	decode[types.AgentDelegationRequestCreated](t, create(f.key.Key, types.AgentDelegationRequestCreate{ReturnURL: "http://localhost:3000/callback", SecretHash: valid.SecretHash}), http.StatusCreated)

	// An agent with too many requests waiting is told to slow down.
	for range gclient.MaxPendingAgentDelegationRequests {
		_, err := f.gateway.CreateAgentDelegationRequest(t.Context(), gclient.AgentDelegationRequestInput{AgentID: uintOf(t, other.ID), APIKeyID: otherKey.ID, ReturnURL: delegationTestReturnURL, SecretHash: valid.SecretHash})
		require.NoError(t, err)
	}
	require.Equal(t, http.StatusTooManyRequests, create(otherKey.Key, valid).Code)

	// A disabled agent is refused, even with a principal authenticated before it was disabled.
	f.requireRefusedOnceDisabled("/api/agent-delegations", valid)
}

func TestAgentDelegationApprovalRefusalsOverHTTP(t *testing.T) {
	f := newDelegationFixture(t)
	path := func(id string) string { return "/api/agent-delegation-requests/" + id }

	// A user no profile matches.
	f.setProfiles(types.AgentProfile{Name: "bob", Subjects: []types.Subject{{Type: types.SubjectTypeUser, ID: f.bob.GetUID()}}})
	created := f.requestApproval(delegationSecretA)
	// Reading the request says why; approving or cancelling it is refused before the handler.
	requireStatus(t, f.asUser(f.alice, http.MethodGet, path(created.RequestID), nil), http.StatusForbidden, "isn't allowed to act on your behalf")
	requireStatus(t, f.asUser(f.alice, http.MethodPost, path(created.RequestID)+"/approve", nil), http.StatusForbidden, "forbidden")
	requireStatus(t, f.asUser(f.alice, http.MethodPost, path(created.RequestID)+"/cancel", nil), http.StatusForbidden, "forbidden")

	// TestAgentDelegationApprovalRoutesNeedABrowserSession in pkg/api/authz checks who else is refused, and from which
	// pages; from Obot's own page, a user the profile matches approves.
	f.approve(f.bob, created.RequestID)

	// A used request is refused, and so is a cancelled or an expired one, or one that does not exist: reading it says
	// why, and approving it is refused before the handler.
	requireStatus(t, f.asUser(f.bob, http.MethodGet, path(created.RequestID), nil), http.StatusForbidden, "expired or was already used")
	requireStatus(t, f.asUser(f.bob, http.MethodPost, path(created.RequestID)+"/approve", nil), http.StatusForbidden, "forbidden")
	cancelled := f.requestApproval(delegationSecretA)
	redirect := decode[types.AgentDelegationRedirect](t, f.asUser(f.bob, http.MethodPost, path(cancelled.RequestID)+"/cancel", nil), http.StatusOK)
	u, err := url.Parse(redirect.RedirectURL)
	require.NoError(t, err)
	require.Equal(t, url.Values{"session": {"s1"}, "requestID": {cancelled.RequestID}, "error": {"access_denied"}}, u.Query())
	requireStatus(t, f.asUser(f.bob, http.MethodPost, path(cancelled.RequestID)+"/approve", nil), http.StatusForbidden, "forbidden")
	expired := f.requestApproval(delegationSecretA)
	require.NoError(t, f.db.Model(&gt.AgentDelegationRequest{}).Where("id = ?", expired.RequestID).Update("expires_at", time.Now().Add(-time.Second)).Error)
	requireStatus(t, f.asUser(f.bob, http.MethodGet, path(expired.RequestID), nil), http.StatusForbidden, "expired or was already used")
	requireStatus(t, f.asUser(f.bob, http.MethodPost, path(expired.RequestID)+"/approve", nil), http.StatusForbidden, "forbidden")
	requireStatus(t, f.asUser(f.bob, http.MethodGet, path("adr1missing"), nil), http.StatusNotFound, "doesn't exist")

	// A disabled agent can't be approved.
	pending := f.requestApproval(delegationSecretA)
	f.call(http.StatusOK, http.MethodPost, "/api/agents/"+f.agent.ID+"/disable", nil, nil)
	requireStatus(t, f.asUser(f.bob, http.MethodGet, path(pending.RequestID), nil), http.StatusForbidden, "disabled")
	requireStatus(t, f.asUser(f.bob, http.MethodPost, path(pending.RequestID)+"/approve", nil), http.StatusForbidden, "forbidden")
}

func TestAgentDelegationMintingRefusalsOverHTTP(t *testing.T) {
	f := newDelegationFixture(t)
	alice, bob := f.delegate(f.alice), f.delegate(f.bob)
	decode[types.AgentDelegationToken](t, f.mint(f.key.Key, alice.DelegationID), http.StatusOK)

	// Another agent's delegation is not found.
	other := f.createAgent(types.AgentIdentityManifest{DisplayName: "other"})
	otherKey := f.createKey(other.ID, types.AgentAPIKeyCreateRequest{Name: "web", CanAccessLLMProxy: true})
	requireStatus(t, f.mint(otherKey.Key, alice.DelegationID), http.StatusNotFound, "not found")
	requireStatus(t, f.mint(f.key.Key, "adl1missing"), http.StatusNotFound, "not found")

	// A grant that mixes the fields of the two, or names neither, is refused.
	requireStatus(t, f.asAgent(f.key.Key, http.MethodPost, "/api/agent-delegations/token", types.AgentDelegationTokenRequest{GrantType: types.AgentDelegationGrantDelegation, DelegationID: alice.DelegationID, Secret: delegationSecretA}), http.StatusBadRequest, "not part of")
	requireStatus(t, f.asAgent(f.key.Key, http.MethodPost, "/api/agent-delegations/token", types.AgentDelegationTokenRequest{GrantType: "refresh_token"}), http.StatusBadRequest, "grantType")

	// A disabled user is refused, and minting works again once they are enabled.
	require.NoError(t, f.db.Model(&gt.User{}).Where("id = ?", f.bob.GetUID()).Update("disabled_at", time.Now()).Error)
	requireStatus(t, f.mint(f.key.Key, bob.DelegationID), http.StatusForbidden, "disabled")
	require.NoError(t, f.db.Model(&gt.User{}).Where("id = ?", f.bob.GetUID()).Update("disabled_at", nil).Error)
	decode[types.AgentDelegationToken](t, f.mint(f.key.Key, bob.DelegationID), http.StatusOK)

	// A user no profile matches any more is refused.
	f.setProfiles(types.AgentProfile{Name: "eng", Subjects: []types.Subject{{Type: types.SubjectTypeGroup, ID: "eng"}}})
	requireStatus(t, f.mint(f.key.Key, alice.DelegationID), http.StatusForbidden, "no profile of the agent includes the user")
	// So is a code redeemed for her: the code is used up, but the delegation stands.
	f.setProfiles(types.AgentProfile{Name: "everyone", Subjects: everyUser()})
	created := f.requestApproval(delegationSecretA)
	code := f.approve(f.alice, created.RequestID)
	f.setProfiles(types.AgentProfile{Name: "eng", Subjects: []types.Subject{{Type: types.SubjectTypeGroup, ID: "eng"}}})
	// The refusal names the delegation, which stands, so that the agent can mint with it once the user is matched again.
	refused := f.redeem(f.key.Key, created.RequestID, code, delegationSecretA)
	requireStatus(t, refused, http.StatusForbidden, "no profile")
	require.Contains(t, refused.Body.String(), alice.DelegationID)
	f.setProfiles(types.AgentProfile{Name: "everyone", Subjects: everyUser()})
	requireStatus(t, f.redeem(f.key.Key, created.RequestID, code, delegationSecretA), http.StatusBadRequest, "already used")
	decode[types.AgentDelegationToken](t, f.mint(f.key.Key, alice.DelegationID), http.StatusOK)

	// A revoked delegation is not found.
	require.Equal(t, http.StatusNoContent, f.asUser(f.admin, http.MethodDelete, "/api/agents/"+f.agent.ID+"/delegations/"+alice.DelegationID, nil).Code)
	requireStatus(t, f.mint(f.key.Key, alice.DelegationID), http.StatusNotFound, "not found")

	// A disabled agent is refused, even with a principal authenticated before it was disabled.
	f.requireRefusedOnceDisabled("/api/agent-delegations/token", types.AgentDelegationTokenRequest{GrantType: types.AgentDelegationGrantDelegation, DelegationID: bob.DelegationID})
}

func TestAgentDelegationRevocationOverHTTP(t *testing.T) {
	f := newDelegationFixture(t)
	alice, bob := f.delegate(f.alice), f.delegate(f.bob)
	agentID := uintOf(t, f.agent.ID)

	// An administrator revokes only through the delegation's agent. TestAgentDelegationRoutesAuthorization checks that a
	// user revokes only their own.
	other := f.createAgent(types.AgentIdentityManifest{DisplayName: "other"})
	requireStatus(t, f.asUser(f.admin, http.MethodDelete, "/api/agents/"+other.ID+"/delegations/"+bob.DelegationID, nil), http.StatusNotFound, "agent delegation not found")
	require.Empty(t, f.cleanup.scopes)

	// Alice revokes hers, which removes what she set up through the agent. While that removal runs, approving the agent
	// again, as on another replica, is refused: what she set up then could be removed by it.
	againDuringRemoval := f.requestApproval(delegationSecretA)
	var duringRemoval *httptest.ResponseRecorder
	f.cleanup.during = func(agentdelegation.Scope) {
		f.cleanup.during = nil
		duringRemoval = f.asUser(f.alice, http.MethodPost, "/api/agent-delegation-requests/"+againDuringRemoval.RequestID+"/approve", nil)
	}
	rec := f.asUser(f.alice, http.MethodDelete, "/api/me/agent-delegations/"+alice.DelegationID, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.Equal(t, []agentdelegation.Scope{{AgentID: agentID, UserID: uintOf(t, f.alice.GetUID())}}, f.cleanup.scopes)
	requireStatus(t, duringRemoval, http.StatusConflict, "is being removed")
	// A revocation between that removal and the approval's transaction leaves a cleanup due that the approval did not
	// run. The gateway client refuses the approval then (TestRevokedAgentDelegationCleanupIsRetried in
	// pkg/gateway/client), and the user is answered the same way.
	refused, ok := errors.AsType[*types.ErrHTTP](agentDelegationApprovalError(gclient.ErrAgentDelegationCleanupClaimed))
	require.True(t, ok)
	require.Equal(t, http.StatusConflict, refused.Code)
	requireStatus(t, f.mint(f.key.Key, alice.DelegationID), http.StatusNotFound, "not found")
	require.Empty(t, decode[types.AgentDelegationList](t, f.asUser(f.alice, http.MethodGet, "/api/me/agent-delegations", nil), http.StatusOK).Items)

	// An administrator revokes Bob's. A failure to remove his setup does not fail the revocation: the removal stays due,
	// and the gateway client retries it.
	f.cleanup.err = errors.New("storage is down")
	rec = f.asUser(f.admin, http.MethodDelete, "/api/agents/"+f.agent.ID+"/delegations/"+bob.DelegationID, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.Equal(t, agentdelegation.Scope{AgentID: agentID, UserID: uintOf(t, f.bob.GetUID())}, f.cleanup.scopes[1])
	requireStatus(t, f.mint(f.key.Key, bob.DelegationID), http.StatusNotFound, "not found")
	require.Empty(t, decode[types.AgentDelegationList](t, f.asUser(f.admin, http.MethodGet, "/api/agents/"+f.agent.ID+"/delegations", nil), http.StatusOK).Items)

	// Both revocations are recorded, with who revoked.
	events, _, err := f.gateway.ListAdminAuditEvents(t.Context(), gclient.AdminAuditEventOptions{Actions: []string{gt.AdminAuditActionAgentDelegationRevoke}, Oldest: true})
	require.NoError(t, err)
	require.Len(t, events, 2)
	require.Equal(t, []string{f.alice.GetUID(), f.admin.GetUID()}, []string{events[0].ActorUserID, events[1].ActorUserID})
	require.Equal(t, []string{alice.DelegationID, bob.DelegationID}, []string{events[0].ResourceID, events[1].ResourceID})

	// Bob approves the agent again before his old setup is removed: the removal is retried first, so that, retried
	// later, it does not remove what he sets up now. While it still fails, the approval is refused for him to retry.
	again := f.requestApproval(delegationSecretA)
	requireStatus(t, f.asUser(f.bob, http.MethodPost, "/api/agent-delegation-requests/"+again.RequestID+"/approve", nil), http.StatusConflict, "still being removed")
	require.Len(t, f.cleanup.scopes, 3)
	f.cleanup.err = nil
	f.approve(f.bob, again.RequestID)
	require.Equal(t, agentdelegation.Scope{AgentID: agentID, UserID: uintOf(t, f.bob.GetUID())}, f.cleanup.scopes[3])
	// The removal is done, so approving once more removes nothing.
	f.approve(f.bob, f.requestApproval(delegationSecretA).RequestID)
	require.Len(t, f.cleanup.scopes, 4)
	// Each removal ran under the claim that the revocation or the approval took, and ends well before it expires.
	for i, claim := range f.cleanup.claims {
		require.False(t, claim.IsZero())
		require.False(t, f.cleanup.deadlines[i].IsZero())
		require.True(t, f.cleanup.deadlines[i].Before(claim), "deadline %v of claim %v", f.cleanup.deadlines[i], claim)
	}

	// A user who goes away once the removal is done still has its claim completed: otherwise approving the agent again
	// would be refused until the claim expires. So it is for the removal at revocation, and for the one an approval
	// runs first.
	disconnected := func(caller user.Info, method, path string) {
		t.Helper()
		ctx, disconnect := context.WithCancel(t.Context())
		defer disconnect()
		f.cleanup.during = func(agentdelegation.Scope) {
			f.cleanup.during = nil
			disconnect()
		}
		req := newJSONRequest(t, method, path, nil).WithContext(ctx)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		f.serve(caller, req)
		require.Nil(t, f.cleanup.during, "no removal ran")
	}
	alice = f.delegate(f.alice)
	disconnected(f.alice, http.MethodDelete, "/api/me/agent-delegations/"+alice.DelegationID)
	alice = f.delegate(f.alice)
	f.cleanup.err = errors.New("storage is down")
	require.Equal(t, http.StatusNoContent, f.asUser(f.alice, http.MethodDelete, "/api/me/agent-delegations/"+alice.DelegationID, nil).Code)
	f.cleanup.err = nil
	disconnected(f.alice, http.MethodPost, "/api/agent-delegation-requests/"+f.requestApproval(delegationSecretA).RequestID+"/approve")
	f.delegate(f.alice)
}

// TestAgentDelegationWithAuthenticationOff checks that without authentication, the "nobody" owner, who is every user,
// approves an agent through the same routes.
func TestAgentDelegationWithAuthenticationOff(t *testing.T) {
	f := newDelegationFixture(t)
	response, ok, err := authn.NewNoAuth(f.gateway).AuthenticateRequest(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	require.NoError(t, err)
	require.True(t, ok)
	nobody := response.User

	token := f.delegate(nobody)
	require.Equal(t, nobody.GetUID(), token.User.ID)
	mine := decode[types.AgentDelegationList](t, f.asUser(nobody, http.MethodGet, "/api/me/agent-delegations", nil), http.StatusOK)
	require.Len(t, mine.Items, 1)
	require.Equal(t, http.StatusNoContent, f.asUser(nobody, http.MethodDelete, "/api/me/agent-delegations/"+token.DelegationID, nil).Code)
}

func TestAgentAllowedReturnHostsOverHTTP(t *testing.T) {
	f := newAgentIdentityFixture(t)
	agent := f.createAgent(types.AgentIdentityManifest{DisplayName: "assistant", AllowedReturnHosts: []string{"Agent.Example.com", "localhost:3000"}})
	require.Equal(t, []string{"agent.example.com", "localhost:3000"}, agent.AllowedReturnHosts)

	var got types.AgentIdentity
	f.call(http.StatusOK, http.MethodGet, "/api/agents/"+agent.ID, nil, &got)
	require.Equal(t, agent.AllowedReturnHosts, got.AllowedReturnHosts)

	for _, hosts := range [][]string{{"https://agent.example.com"}, {"agent.example.com/callback"}, {"*.example.com"}, {"a.example.com", "A.example.com"}} {
		rec := f.do(http.MethodPut, "/api/agents/"+agent.ID, types.AgentIdentityManifest{DisplayName: "assistant", AllowedReturnHosts: hosts})
		require.Equal(t, http.StatusBadRequest, rec.Code, "%v: %s", hosts, rec.Body.String())
		require.Contains(t, rec.Body.String(), "allowedReturnHosts")
	}

	// An update replaces the list, so one that leaves it out clears it. A new value is decoded into, since decoding
	// into one that holds hosts would keep them.
	var cleared types.AgentIdentity
	f.call(http.StatusOK, http.MethodPut, "/api/agents/"+agent.ID, types.AgentIdentityManifest{DisplayName: "assistant"}, &cleared)
	require.Empty(t, cleared.AllowedReturnHosts)
}

// TestAgentDelegationRoutesAuthorization checks every delegation route against the server's authorizer, with the
// principals the server's authenticators build: the agent's routes are reached by an agent's own API key, the approval
// routes by users' browser sessions, a delegation under /api/me by its own user only, and the routes under an agent by
// administrators, and reads by auditors. TestAgentDelegationRoutesNeedTheAgentsKey in pkg/api/authz checks that no
// other credential of the agent reaches its routes.
func TestAgentDelegationRoutesAuthorization(t *testing.T) {
	f := newDelegationFixture(t)
	require.Len(t, f.routes, 9)
	alices := f.delegate(f.alice)
	admin := f.createUser("root", types.RoleAdmin)
	auditor := f.createUser("audit", types.RoleBasic|types.RoleAuditor)

	keyPrincipal := func(key string) user.Info { return f.keyPrincipal(newJSONRequest(t, http.MethodPost, "/", nil), key) }
	agentKey := keyPrincipal(f.key.Key)
	// A key with only an MCP scope reaches the agent's routes too: every key of the agent can ask for approval.
	mcpOnly := f.createKey(f.agent.ID, types.AgentAPIKeyCreateRequest{Name: "mcp", MCPServerIDs: []string{"*"}})
	mcpOnlyKey := keyPrincipal(mcpOnly.Key)

	const (
		agentRoutes = "agent"
		// approval is reading a request; approving or cancelling one is authorized only for a request the user may
		// approve, and the one asked for here does not exist.
		approval    = "approval"
		approveNone = "approve or cancel a missing request"
		meList      = "me list"
		meRevoke    = "me revoke"
		adminList   = "admin list"
		adminRevoke = "admin revoke"
	)
	kind := func(pattern string) string {
		switch {
		case strings.Contains(pattern, "/api/agent-delegations"):
			return agentRoutes
		case strings.HasPrefix(pattern, "GET /api/agent-delegation-requests/"):
			return approval
		case strings.Contains(pattern, "/api/agent-delegation-requests/"):
			return approveNone
		case pattern == "GET /api/me/agent-delegations":
			return meList
		case strings.HasPrefix(pattern, "DELETE /api/me/"):
			return meRevoke
		case strings.HasPrefix(pattern, "GET /api/agents/"):
			return adminList
		default:
			return adminRevoke
		}
	}
	for _, tt := range []struct {
		name  string
		user  user.Info
		key   string
		allow []string
	}{
		{
			name:  "an agent's key",
			user:  agentKey,
			key:   f.key.Key,
			allow: []string{agentRoutes},
		},
		{
			name:  "an agent's key with only an MCP scope",
			user:  mcpOnlyKey,
			key:   mcpOnly.Key,
			allow: []string{agentRoutes},
		},
		{
			name:  "the user of the delegation",
			user:  f.alice,
			allow: []string{approval, meList, meRevoke},
		},
		{
			name:  "another user",
			user:  f.bob,
			allow: []string{approval, meList},
		},
		{
			name:  "an administrator",
			user:  admin,
			allow: []string{approval, meList, adminList, adminRevoke},
		},
		{
			name:  "an auditor",
			user:  auditor,
			allow: []string{approval, meList, adminList},
		},
		{
			name: "unauthenticated",
			user: &user.DefaultInfo{Groups: []string{authz.UnauthenticatedGroup}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, pattern := range f.routes {
				method, path, _ := strings.Cut(pattern, " ")
				path = strings.NewReplacer("{agent_id}", f.agent.ID, "{request_id}", "adr1x", "{delegation_id}", alices.DelegationID).Replace(path)
				req := httptest.NewRequest(method, path, nil)
				if tt.key != "" {
					req.Header.Set("Authorization", "Bearer "+tt.key)
				}
				require.Equal(t, slices.Contains(tt.allow, kind(pattern)), f.authorizer.Authorize(req, tt.user), "%s %s", method, path)
			}
		})
	}
	// A delegation that does not exist is no user's.
	require.False(t, f.authorizer.Authorize(httptest.NewRequest(http.MethodDelete, "/api/me/agent-delegations/adl1missing", nil), f.alice))
}
