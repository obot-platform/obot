package authz

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/skillaccessrule"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
	gocache "k8s.io/client-go/tools/cache"
)

const (
	// agentTestKey is the API key of agentKeyPrincipal, as a request presents it.
	agentTestKey = "oak1-7-3-secret"

	agentTestVMCP         = "vmcp1shared"
	agentTestSkill        = "sk1agent"
	agentTestSystemServer = "sms1hooks"
)

var (
	// agentReachableRoutes are every route an agent's principal can reach with all the scopes of an agent's key: the
	// LLM proxy, the skill GET routes, MCP connections, and the API key webhook.
	agentReachableRoutes = []agentTestRoute{
		{
			method: http.MethodPost,
			path:   "/api/llm-proxy/v1/chat/completions",
		},
		{
			method: http.MethodPost,
			path:   "/api/llm-proxy/v1/messages",
		},
		{
			method: http.MethodGet,
			path:   "/api/llm-proxy/v1/models",
		},
		{
			method: http.MethodGet,
			path:   "/api/skills",
		},
		{
			method: http.MethodGet,
			path:   "/api/skills/" + agentTestSkill,
		},
		{
			method: http.MethodGet,
			path:   "/api/skills/" + agentTestSkill + "/download",
		},
		{
			method: http.MethodGet,
			path:   "/api/skills/" + agentTestSkill + "/preview",
		},
		{
			method: http.MethodPost,
			path:   "/mcp-connect/" + agentTestVMCP,
		},
		{
			method: http.MethodGet,
			path:   "/mcp-connect/" + agentTestVMCP,
		},
		{
			method: http.MethodDelete,
			path:   "/mcp-connect/" + agentTestVMCP,
		},
		{
			method: http.MethodPost,
			path:   "/api/api-keys/auth",
		},
		// With its own key, the agent asks users for approval to act on their behalf, and gets tokens to.
		{
			method: http.MethodPost,
			path:   "/api/agent-delegations",
		},
		{
			method: http.MethodPost,
			path:   "/api/agent-delegations/token",
		},
	}

	// agentUnreachableRoutes are routes no agent reaches: administration, user, device and API key management, the
	// routes open to any caller or to any authenticated one, the UI, and every route whose handler reads
	// api.Context.UserID without rejecting 0 (see the agent-identities call-site checklist).
	agentUnreachableRoutes = []agentTestRoute{
		// The caller's own user.
		{
			method: http.MethodGet,
			path:   "/api/me",
		},
		// A user's approval of an agent and the agents acting for them, which are the user's, and the delegations of an
		// agent, which are its administrators'.
		{
			method: http.MethodPost,
			path:   "/api/agent-delegation-requests/adr1x/approve",
		},
		{
			method: http.MethodGet,
			path:   "/api/me/agent-delegations",
		},
		{
			method: http.MethodGet,
			path:   "/api/agents/7/delegations",
		},
		// Other methods and routes beside the agent delegation routes that an agent's key reaches.
		{
			method: http.MethodGet,
			path:   "/api/agent-delegations",
		},
		{
			method: http.MethodDelete,
			path:   "/api/agent-delegations/adl1x",
		},
		// The admin change audit, and the admin API of agents, which no agent reaches, not even for itself.
		{
			method: http.MethodGet,
			path:   "/api/admin-audit-events",
		},
		{
			method: http.MethodGet,
			path:   "/api/agents",
		},
		{
			method: http.MethodPost,
			path:   "/api/agents/7/api-keys",
		},
		{
			method: http.MethodGet,
			path:   "/api/agents/7/vmcps/" + agentTestVMCP + "/readiness",
		},
		// The vMCP's preconfigured OAuth, which agents use but only administrators authorize.
		{
			method: http.MethodPost,
			path:   "/api/vmcps/" + agentTestVMCP + "/components/component/preconfigured-oauth",
		},
		// API keys, users, including the user with the agent's numeric ID and the agent's own encoded ID, and
		// administration.
		{
			method: http.MethodPost,
			path:   "/api/api-keys",
		},
		{
			method: http.MethodGet,
			path:   "/api/admin-api-keys",
		},
		{
			method: http.MethodGet,
			path:   "/api/users/7",
		},
		{
			method: http.MethodGet,
			path:   "/api/users/agent:7",
		},
		{
			method: http.MethodGet,
			path:   "/api/model-providers",
		},
		// MCP management, as opposed to connecting, and the registry, which GroupMCP grants users.
		{
			method: http.MethodGet,
			path:   "/api/vmcps/" + agentTestVMCP,
		},
		{
			method: http.MethodGet,
			path:   "/v0.1/servers",
		},
		// An agent's key has no composite scope, which only Obot's own loopback tokens carry.
		{
			method: http.MethodPost,
			path:   "/mcp-connect-composite/" + agentTestVMCP,
		},
		// Devices.
		{
			method: http.MethodPost,
			path:   "/api/devices/scans",
		},
		// Interactive sign-in and OAuth, where the handlers read api.Context.UserID, which is 0 for an agent.
		{
			method: http.MethodPost,
			path:   "/api/token-request/verify",
		},
		{
			method: http.MethodGet,
			path:   "/oauth/authorize/" + agentTestVMCP,
		},
		{
			method: http.MethodPost,
			path:   "/oauth/token",
		},
		// Routes open to any caller.
		{
			method: http.MethodGet,
			path:   "/api/healthz",
		},
		{
			method: http.MethodGet,
			path:   "/.well-known/oauth-protected-resource/mcp-connect/" + agentTestVMCP,
		},
		// Skills other than reading them.
		{
			method: http.MethodPost,
			path:   "/api/skills",
		},
		// SCIM and the UI.
		{
			method: http.MethodGet,
			path:   "/scim/v2/Users",
		},
		{
			method: http.MethodGet,
			path:   "/",
			ui:     true,
		},
		{
			method: http.MethodGet,
			path:   "/admin/users",
			ui:     true,
		},
	}
)

type agentTestRoute struct {
	method string
	path   string
	// ui marks a route that the server's mux serves with the UI fallback.
	ui bool
}

// agentReachableRoutesUnder returns the routes of agentReachableRoutes under prefix.
func agentReachableRoutesUnder(prefix string) []agentTestRoute {
	return slices.DeleteFunc(slices.Clone(agentReachableRoutes), func(route agentTestRoute) bool {
		return !strings.HasPrefix(route.path, prefix)
	})
}

func newAgentTestAuthorizer(t *testing.T) *Authorizer {
	t.Helper()

	// A shared vMCP whose profile names agent 7 and every user.
	vmcp := &v1.VMCP{
		Name:      agentTestVMCP,
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			Manifest: types.VMCPManifest{
				Components: []types.VMCPComponent{
					{
						ID: "component",
					},
				},
				Profiles: []types.VMCPProfile{
					{
						Subjects: []types.Subject{
							{
								Type: types.SubjectTypeAgent,
								ID:   "7",
							},
							{
								Type: types.SubjectTypeSelector,
								ID:   "*",
							},
						},
					},
				},
			},
		},
	}
	skill := &v1.Skill{
		Name:      agentTestSkill,
		Namespace: system.DefaultNamespace,
		Spec: v1.SkillSpec{
			RepoID: "repo-1",
		},
		Status: v1.SkillStatus{
			Valid: true,
		},
	}
	systemServer := &v1.SystemMCPServer{
		Name:      agentTestSystemServer,
		Namespace: system.DefaultNamespace,
	}
	storage := newMCPIDIsAuthorizedTestStorage(vmcp, skill, systemServer)

	indexer := gocache.NewIndexer(gocache.MetaNamespaceKeyFunc, skillaccessrule.Indexers())
	if err := indexer.Add(&v1.SkillAccessRule{
		Name:      "allow-all",
		Namespace: system.DefaultNamespace,
		Spec: v1.SkillAccessRuleSpec{
			Manifest: types.SkillAccessRuleManifest{
				Subjects: []types.Subject{
					{
						Type: types.SubjectTypeAgent,
						ID:   "7",
					},
				},
				Resources: []types.SkillResource{
					{
						Type: types.SkillResourceTypeSelector,
						ID:   "*",
					},
				},
			},
		},
	}); err != nil {
		t.Fatalf("add skill access rule: %v", err)
	}

	return NewAuthorizer(nil, storage, storage, false, nil, skillaccessrule.NewHelper(indexer), nil)
}

// agentKeyPrincipal returns the principal of agent 7 as the API key authenticator builds it for a key with scopes.
func agentKeyPrincipal(scopes gatewaytypes.APIKeyScopes) user.Info {
	return gatewayclient.AgentUserInfo(&gatewaytypes.Agent{
		ID:          7,
		DisplayName: "nightly build",
	}, scopes.Groups(nil), map[string][]string{
		"authorized_mcp_ids":         scopes.MCPServerIDs,
		principal.APIKeyIDExtra:      {"3"},
		principal.APIKeyNameExtra:    {"ci"},
		principal.APIKeyRawNameExtra: {"ci"},
	})
}

// agentTestRequest returns a request for route that presents agentTestKey, as the requests of agentKeyPrincipal do.
func agentTestRequest(route agentTestRoute) *http.Request {
	req := httptest.NewRequest(route.method, route.path, nil)
	req.Header.Set("Authorization", "Bearer "+agentTestKey)
	if route.ui {
		// The server's mux serves the UI as its "/" fallback, and sets the pattern it matched.
		req.Pattern = "/"
	}
	return req
}

// TestAgentRouteReachability checks an agent's principal against the route rules: with every scope an agent's key
// can have, it reaches only the LLM proxy, the skill GET routes, MCP connections, the API key webhook and the agent
// delegation routes.
func TestAgentRouteReachability(t *testing.T) {
	authorizer := newAgentTestAuthorizer(t)
	agent := agentKeyPrincipal(gatewaytypes.APIKeyScopes{
		CanAccessSkills:   true,
		CanAccessLLMProxy: true,
		MCPServerIDs:      []string{"*"},
	})

	for _, route := range agentReachableRoutes {
		t.Run("reaches "+route.method+" "+route.path, func(t *testing.T) {
			if !authorizer.Authorize(agentTestRequest(route), agent) {
				t.Fatal("the agent was denied")
			}
		})
	}
	for _, route := range agentUnreachableRoutes {
		t.Run("denied "+route.method+" "+route.path, func(t *testing.T) {
			if authorizer.Authorize(agentTestRequest(route), agent) {
				t.Fatal("the agent was authorized")
			}
		})
	}
}

// TestAgentRoutesFollowKeyScopes checks that an agent reaches each route only with the scope that grants it, and needs
// no other scope for it. In particular, a key without an MCP scope connects to no vMCP, not even one the agent is
// granted: an empty authorized_mcp_ids restricts nothing, so the key is kept out only because it has no GroupMCP. And a
// key without the Skills scope reaches no skill route, although a skill access rule that names the agent grants it
// every skill.
func TestAgentRoutesFollowKeyScopes(t *testing.T) {
	authorizer := newAgentTestAuthorizer(t)
	llmRoutes := agentReachableRoutesUnder("/api/llm-proxy/")
	skillRoutes := agentReachableRoutesUnder("/api/skills")
	connect := agentTestRoute{
		method: http.MethodPost,
		path:   "/mcp-connect/" + agentTestVMCP,
	}

	for _, tt := range []struct {
		name        string
		scopes      gatewaytypes.APIKeyScopes
		wantLLM     bool
		wantSkills  bool
		wantConnect bool
	}{
		{
			name: "LLM proxy only",
			scopes: gatewaytypes.APIKeyScopes{
				CanAccessLLMProxy: true,
			},
			wantLLM: true,
		},
		{
			name: "Skills only",
			scopes: gatewaytypes.APIKeyScopes{
				CanAccessSkills: true,
			},
			wantSkills: true,
		},
		{
			name: "the granted vMCP",
			scopes: gatewaytypes.APIKeyScopes{
				MCPServerIDs: []string{agentTestVMCP},
			},
			wantConnect: true,
		},
		{
			name: "another vMCP",
			scopes: gatewaytypes.APIKeyScopes{
				MCPServerIDs: []string{"vmcp1other"},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			agent := agentKeyPrincipal(tt.scopes)
			check := func(routes []agentTestRoute, want bool) {
				t.Helper()
				for _, route := range routes {
					if got := authorizer.Authorize(agentTestRequest(route), agent); got != want {
						t.Errorf("%s %s: authorized = %v, want %v", route.method, route.path, got, want)
					}
				}
			}
			check(llmRoutes, tt.wantLLM)
			check(skillRoutes, tt.wantSkills)
			check([]agentTestRoute{connect}, tt.wantConnect)
		})
	}
}

// TestAgentWithoutMCPScopeIDsReachesNoMCPConnection checks that an agent principal with GroupMCP but no
// authorized_mcp_ids connects to nothing, rather than to every vMCP it is granted.
func TestAgentWithoutMCPScopeIDsReachesNoMCPConnection(t *testing.T) {
	authorizer := newAgentTestAuthorizer(t)
	for _, groups := range [][]string{
		{types.GroupMCP, types.GroupAuthenticated},
		{types.GroupMCP, types.GroupCompositeMCP, types.GroupAuthenticated},
	} {
		agent := gatewayclient.AgentUserInfo(&gatewaytypes.Agent{ID: 7}, groups, nil)
		for _, path := range []string{"/mcp-connect/" + agentTestVMCP, "/mcp-connect-composite/" + agentTestVMCP} {
			if authorizer.Authorize(httptest.NewRequest(http.MethodPost, path, nil), agent) {
				t.Errorf("groups %v: an agent with no authorized MCP IDs reached %s", groups, path)
			}
		}
	}
}

// TestAgentCompositeLoopbackReachesItsVMCP checks that the principal of a composite loopback token issued to an agent
// reaches the composite connection it names, as a user's does.
func TestAgentCompositeLoopbackReachesItsVMCP(t *testing.T) {
	authorizer := newAgentTestAuthorizer(t)
	agent := gatewayclient.AgentUserInfo(&gatewaytypes.Agent{ID: 7}, []string{types.GroupMCP, types.GroupCompositeMCP, types.GroupAuthenticated}, map[string][]string{
		"authorized_mcp_ids": {"component", agentTestVMCP},
	})
	if !authorizer.Authorize(httptest.NewRequest(http.MethodPost, "/mcp-connect-composite/"+agentTestVMCP, nil), agent) {
		t.Fatal("the agent's composite loopback was denied")
	}
	if authorizer.Authorize(httptest.NewRequest(http.MethodGet, "/api/me", nil), agent) {
		t.Fatal("the agent's composite loopback reached a user route")
	}
}

// TestAgentPrincipalsAreConfinedWhateverTheirGroups checks that a principal that claims to be an agent is never
// authorized as a user: not with a group that no agent is granted, and not when its UID and recorded kind disagree.
func TestAgentPrincipalsAreConfinedWhateverTheirGroups(t *testing.T) {
	authorizer := newAgentTestAuthorizer(t)
	allScopes := []string{types.GroupLLM, types.GroupSkills, types.GroupMCP, types.GroupAuthenticated}
	agentExtra := func(kind types.PrincipalKind) map[string][]string {
		extra := map[string][]string{
			"authorized_mcp_ids": {"*"},
		}
		if kind != "" {
			principal.RecordKind(extra, kind)
		}
		principal.RecordUserStatus(extra, types.UserStatusActive)
		return extra
	}

	for _, tt := range []struct {
		name string
		user user.Info
	}{
		{
			name: "agent with an administrator's groups",
			user: gatewayclient.AgentUserInfo(&gatewaytypes.Agent{ID: 7}, append(allScopes, types.RoleAdmin.Groups()...), map[string][]string{
				"authorized_mcp_ids": {"*"},
			}),
		},
		{
			name: "agent UID recorded as a user",
			user: &user.DefaultInfo{
				Name:   "agent:7",
				UID:    "agent:7",
				Groups: append(allScopes, types.RoleAdmin.Groups()...),
				Extra:  agentExtra(types.PrincipalKindUser),
			},
		},
		{
			name: "user UID recorded as an agent",
			user: &user.DefaultInfo{
				Name:   "7",
				UID:    "7",
				Groups: append(allScopes, types.RoleAdmin.Groups()...),
				Extra:  agentExtra(types.PrincipalKindAgent),
			},
		},
		{
			name: "agent UID with no recorded kind",
			user: &user.DefaultInfo{
				Name:   "agent:7",
				UID:    "agent:7",
				Groups: append(allScopes, types.RoleAdmin.Groups()...),
				Extra:  agentExtra(""),
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, route := range append(agentReachableRoutes, agentUnreachableRoutes...) {
				if authorizer.Authorize(agentTestRequest(route), tt.user) {
					t.Errorf("%s %s: authorized", route.method, route.path)
				}
			}
		})
	}
}

// TestUserWithTheAgentsIDIsNotConfined checks that the agent rules apply to the agent alone: the user with the
// agent's numeric ID keeps the routes of a user. TestAgentRouteReachability checks that agent 7 gets none of them.
func TestUserWithTheAgentsIDIsNotConfined(t *testing.T) {
	authorizer := newAgentTestAuthorizer(t)
	extra := map[string][]string{
		"obot_groups": types.RoleBasic.RoleGroups(),
	}
	principal.RecordKind(extra, types.PrincipalKindUser)
	principal.RecordUserStatus(extra, types.UserStatusActive)
	user := &user.DefaultInfo{
		Name:   "alice",
		UID:    "7",
		Groups: types.RoleBasic.Groups(),
		Extra:  extra,
	}

	for _, route := range []agentTestRoute{
		{
			method: http.MethodGet,
			path:   "/api/me",
		},
		{
			method: http.MethodPost,
			path:   "/api/api-keys",
		},
		{
			method: http.MethodGet,
			path:   "/api/users/7",
		},
		{
			method: http.MethodPost,
			path:   "/mcp-connect/" + agentTestVMCP,
		},
	} {
		if !authorizer.Authorize(agentTestRequest(route), user) {
			t.Errorf("%s %s: the user was denied", route.method, route.path)
		}
	}
}

// TestAgentsDoNotConnectToSystemMCPServers checks that an agent connects only through vMCPs: a system MCP server, which
// a user whose key allows every MCP server reaches, is not reachable by an agent whose key does.
func TestAgentsDoNotConnectToSystemMCPServers(t *testing.T) {
	authorizer := newAgentTestAuthorizer(t)
	scopes := gatewaytypes.APIKeyScopes{
		MCPServerIDs: []string{"*"},
	}
	extra := map[string][]string{
		"authorized_mcp_ids": scopes.MCPServerIDs,
	}
	principal.RecordKind(extra, types.PrincipalKindUser)
	principal.RecordUserStatus(extra, types.UserStatusActive)
	user := &user.DefaultInfo{
		Name:   "alice",
		UID:    "7",
		Groups: scopes.Groups(nil),
		Extra:  extra,
	}
	agent := agentKeyPrincipal(scopes)

	req := func() *http.Request {
		return httptest.NewRequest(http.MethodPost, "/mcp-connect/"+agentTestSystemServer, nil)
	}
	if !authorizer.Authorize(req(), user) {
		t.Fatal("the user's key that allows every MCP server was denied the system server")
	}
	if authorizer.Authorize(req(), agent) {
		t.Fatal("the agent reached a system MCP server")
	}
}

// TestSkillAdminBypassNeverAppliesToAgents checks that the administrator and auditor bypass of skill access rules
// never applies to an agent, even one marked as either: only the rules that match the agent grant it a skill. The
// bypass still applies to users.
func TestSkillAdminBypassNeverAppliesToAgents(t *testing.T) {
	skill := &v1.Skill{
		Name:      agentTestSkill,
		Namespace: system.DefaultNamespace,
		Spec: v1.SkillSpec{
			RepoID: "repo-1",
		},
		Status: v1.SkillStatus{
			Valid: true,
		},
	}
	storage := newMCPIDIsAuthorizedTestStorage(skill)
	indexer := gocache.NewIndexer(gocache.MetaNamespaceKeyFunc, skillaccessrule.Indexers())
	// The skill is granted to user 7 only, never to agent 7.
	if err := indexer.Add(&v1.SkillAccessRule{
		Name:      "user-7",
		Namespace: system.DefaultNamespace,
		Spec: v1.SkillAccessRuleSpec{
			Manifest: types.SkillAccessRuleManifest{
				Subjects: []types.Subject{
					{
						Type: types.SubjectTypeUser,
						ID:   "7",
					},
				},
				Resources: []types.SkillResource{
					{
						Type: types.SkillResourceTypeSkill,
						ID:   agentTestSkill,
					},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	authorizer := NewAuthorizer(nil, storage, storage, false, nil, skillaccessrule.NewHelper(indexer), nil)

	agent := agentKeyPrincipal(gatewaytypes.APIKeyScopes{
		CanAccessSkills: true,
	})
	userExtra := map[string][]string{}
	principal.RecordKind(userExtra, types.PrincipalKindUser)
	otherUser := &user.DefaultInfo{
		Name:  "admin",
		UID:   "9",
		Extra: userExtra,
	}

	for _, tt := range []struct {
		name string
		user User
		want bool
	}{
		{
			name: "agent",
			user: User{
				Info: agent,
			},
			want: false,
		},
		{
			name: "agent marked as an administrator",
			user: User{
				Info:           agent,
				IsAdmin:        true,
				CanReadAsAdmin: true,
			},
			want: false,
		},
		{
			name: "administrator no rule grants the skill",
			user: User{
				Info:           otherUser,
				IsAdmin:        true,
				CanReadAsAdmin: true,
			},
			want: true,
		},
		{
			name: "user no rule grants the skill",
			user: User{
				Info: otherUser,
			},
			want: false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/skills/"+agentTestSkill, nil)
			got, err := authorizer.checkSkill(req, &Resources{SkillID: agentTestSkill}, tt.user)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("checkSkill = %v, want %v", got, tt.want)
			}
		})
	}

	// Through the authorizer, an agent's principal is never marked as an administrator, read-only administrator or
	// auditor, and the rule for user 7 does not grant agent 7 the skill.
	for _, route := range agentReachableRoutesUnder("/api/skills/") {
		if authorizer.Authorize(agentTestRequest(route), agent) {
			t.Errorf("%s %s: the agent reached a skill no rule grants it", route.method, route.path)
		}
	}
}

// TestAgentDelegationRoutesNeedTheAgentsKey checks that the agent delegation routes are reached with an agent's own
// API key, whatever its scopes, and with no other credential of the agent: not the token of an internal MCP
// connection, not the composite loopback, whose token carries the key of the connection it serves, not a token with
// which the agent acts on behalf of a user, and not a principal whose request presents anything but the key the
// principal records.
func TestAgentDelegationRoutesNeedTheAgentsKey(t *testing.T) {
	authorizer := newAgentTestAuthorizer(t)
	routes := []agentTestRoute{
		{
			method: http.MethodPost,
			path:   "/api/agent-delegations",
		},
		{
			method: http.MethodPost,
			path:   "/api/agent-delegations/token",
		},
	}
	withExtra := func(u user.Info, groups []string, extra map[string][]string) user.Info {
		merged := maps.Clone(u.GetExtra())
		maps.Copy(merged, extra)
		return &user.DefaultInfo{Name: u.GetName(), UID: u.GetUID(), Groups: append(slices.Clone(u.GetGroups()), groups...), Extra: merged}
	}
	llmKey := agentKeyPrincipal(gatewaytypes.APIKeyScopes{CanAccessLLMProxy: true})
	onBehalfOf := withExtra(llmKey, nil, nil)
	principal.RecordOnBehalfOf(onBehalfOf.GetExtra(), 3)
	malformedOnBehalfOf := withExtra(llmKey, nil, map[string][]string{principal.OnBehalfOfExtra: {"agent:3"}})

	for _, tt := range []struct {
		name    string
		user    user.Info
		headers map[string]string
		reached bool
	}{
		{
			name:    "a key with only an LLM scope",
			user:    llmKey,
			headers: map[string]string{"Authorization": "Bearer " + agentTestKey},
			reached: true,
		},
		{
			name:    "a key with only an MCP scope",
			user:    agentKeyPrincipal(gatewaytypes.APIKeyScopes{MCPServerIDs: []string{agentTestVMCP}}),
			headers: map[string]string{"Authorization": "Bearer " + agentTestKey},
			reached: true,
		},
		{
			name:    "the key in X-API-Key, which the key authenticator reads too",
			user:    llmKey,
			headers: map[string]string{"X-API-Key": agentTestKey},
			reached: true,
		},
		{
			name: "the token of an internal MCP connection",
			user: gatewayclient.AgentUserInfo(&gatewaytypes.Agent{ID: 7}, []string{types.GroupMCP, types.GroupAuthenticated}, map[string][]string{
				"authorized_mcp_ids": {agentTestVMCP},
			}),
			headers: map[string]string{"Authorization": "Bearer " + agentTestKey},
		},
		{
			name:    "the composite loopback",
			user:    withExtra(agentKeyPrincipal(gatewaytypes.APIKeyScopes{MCPServerIDs: []string{agentTestVMCP}}), []string{types.GroupCompositeMCP}, nil),
			headers: map[string]string{"Authorization": "Bearer " + agentTestKey},
		},
		{
			name:    "acting on behalf of a user",
			user:    onBehalfOf,
			headers: map[string]string{"Authorization": "Bearer " + agentTestKey},
		},
		{
			name:    "a malformed on-behalf-of user",
			user:    malformedOnBehalfOf,
			headers: map[string]string{"Authorization": "Bearer " + agentTestKey},
		},
		{
			name:    "another key of the agent presented",
			user:    llmKey,
			headers: map[string]string{"Authorization": "Bearer oak1-7-4-secret"},
		},
		{
			name:    "a key of another agent presented",
			user:    llmKey,
			headers: map[string]string{"Authorization": "Bearer oak1-8-3-secret"},
		},
		{
			name:    "a user's key with the same IDs presented",
			user:    llmKey,
			headers: map[string]string{"Authorization": "Bearer ok1-7-3-secret"},
		},
		{
			name:    "a token presented",
			user:    llmKey,
			headers: map[string]string{"Authorization": "Bearer eyJhbGciOiJFZERTQSJ9.e30.c2ln"},
		},
		{
			name:    "a token presented ahead of the key",
			user:    llmKey,
			headers: map[string]string{"Authorization": "Bearer eyJhbGciOiJFZERTQSJ9.e30.c2ln", "X-API-Key": agentTestKey},
		},
		{
			name:    "the key only in X-Obot-Api-Key, which is read on the LLM proxy only",
			user:    llmKey,
			headers: map[string]string{gatewayclient.HeaderObotAPIKey: agentTestKey},
		},
		{
			name: "nothing presented",
			user: llmKey,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, route := range routes {
				req := httptest.NewRequest(route.method, route.path, nil)
				for name, value := range tt.headers {
					req.Header.Set(name, value)
				}
				require.Equal(t, tt.reached, authorizer.Authorize(req, tt.user), "%s %s", route.method, route.path)
			}
		})
	}

	// No user reaches them, not even an owner presenting the agent's key.
	for _, role := range []types.Role{types.RoleOwner, types.RoleBasic} {
		for _, route := range routes {
			require.False(t, authorizer.Authorize(agentTestRequest(route), &user.DefaultInfo{UID: "1", Groups: role.Groups()}), "%s %s", route.method, route.path)
		}
	}
}
