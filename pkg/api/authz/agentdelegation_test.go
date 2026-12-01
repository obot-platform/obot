package authz

import (
	"crypto/sha256"
	"encoding/base64"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/hash"
	"github.com/obot-platform/obot/pkg/principal"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	storageservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// browserUser returns the principal of a user's browser session, with role.
func browserUser(id string, role types.Role) user.Info {
	extra := map[string][]string{
		"auth_provider_name":      {"okta-auth-provider"},
		"auth_provider_namespace": {system.DefaultNamespace},
	}
	principal.RecordPrincipal(extra, types.PrincipalKindUser, types.UserStatusActive)
	return &user.DefaultInfo{Name: "user" + id, UID: id, Groups: role.Groups(), Extra: extra}
}

func withUserExtra(u user.Info, name string, extra map[string][]string) user.Info {
	merged := maps.Clone(u.GetExtra())
	maps.Copy(merged, extra)
	return &user.DefaultInfo{Name: name, UID: u.GetUID(), Groups: u.GetGroups(), Extra: merged}
}

// TestAgentDelegationApprovalRoutesNeedABrowserSession checks that only a user's browser session reads, approves or
// cancels an agent's request, and approves or cancels only from Obot's own pages, and only a request the user may
// approve now.
func TestAgentDelegationApprovalRoutesNeedABrowserSession(t *testing.T) {
	ctx := t.Context()
	// Obot's UI is served from its own hostname, whose pages call the API.
	authorizer, gateway, services := newGatewayTestAuthorizer(t, "https://obot.example.com", "https://ui.example.com")
	// The owner, user 1, and Alice, whom the agent's profile includes, as it does every user.
	var users []*gatewaytypes.User
	for _, name := range []string{"owner", "alice"} {
		u := &gatewaytypes.User{Username: name, HashedUsername: hash.String(name), Role: types.RoleBasic}
		require.NoError(t, services.DB.DB.Create(u).Error)
		users = append(users, u)
	}
	agent, err := gateway.CreateAgent(ctx, gatewaytypes.Agent{
		DisplayName:        "assistant",
		Profiles:           []types.AgentProfile{{Name: "everyone", Subjects: []types.Subject{{Type: types.SubjectTypeSelector, ID: types.SubjectWildcardID}}}},
		AllowedReturnHosts: []string{"agent.example.com"},
	})
	require.NoError(t, err)
	digest := sha256.Sum256([]byte(strings.Repeat("s", 43)))
	request, err := gateway.CreateAgentDelegationRequest(ctx, gatewayclient.AgentDelegationRequestInput{
		AgentID: agent.ID, APIKeyID: 1, ReturnURL: "https://agent.example.com/callback", SecretHash: base64.RawURLEncoding.EncodeToString(digest[:]),
	})
	require.NoError(t, err)
	routes := []agentTestRoute{
		{
			method: http.MethodGet,
			path:   "/api/agent-delegation-requests/" + request.ID,
		},
		{
			method: http.MethodPost,
			path:   "/api/agent-delegation-requests/" + request.ID + "/approve",
		},
		{
			method: http.MethodPost,
			path:   "/api/agent-delegation-requests/" + request.ID + "/cancel",
		},
	}
	alice := browserUser(principal.User(users[1].ID).ID, types.RoleBasic)

	for _, tt := range []struct {
		name    string
		user    user.Info
		headers map[string]string
		reached bool
	}{
		{
			name:    "a user's browser, from Obot's page",
			user:    alice,
			headers: map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://example.com"},
			reached: true,
		},
		{
			name:    "an administrator's browser",
			user:    browserUser("1", types.RoleAdmin),
			reached: true,
		},
		{
			name:    "a client that is not a browser",
			user:    alice,
			reached: true,
		},
		{
			name: "the owner with authentication off",
			user: func() user.Info {
				extra := map[string][]string{"obot_groups": types.RoleOwner.Groups()}
				principal.RecordPrincipal(extra, types.PrincipalKindUser, types.UserStatusActive)
				return &user.DefaultInfo{Name: "nobody", UID: "1", Groups: (types.RoleOwner | types.RoleAuditor).Groups(), Extra: extra}
			}(),
			reached: true,
		},
		{
			name: "a user's API key",
			user: withUserExtra(alice, "user5", map[string][]string{
				principal.APIKeyIDExtra:   {"9"},
				principal.APIKeyNameExtra: {"cli"},
			}),
		},
		{
			name:    "a user named bootstrap",
			user:    withUserExtra(alice, system.BootstrapName, nil),
			reached: true,
		},
		{
			name: "the bootstrap login",
			user: withUserExtra(alice, system.BootstrapName, map[string][]string{"auth_provider_name": {system.BootstrapName}, "auth_provider_namespace": nil}),
		},
		{
			name: "the bootstrap auth provider",
			user: withUserExtra(alice, "user5", map[string][]string{"auth_provider_name": {system.BootstrapName}}),
		},
		{
			name: "a caller that records no principal",
			user: &user.DefaultInfo{Name: "user5", UID: alice.GetUID(), Groups: types.RoleBasic.Groups()},
		},
		{
			name: "unauthenticated",
			user: &user.DefaultInfo{Name: "anonymous", Groups: []string{UnauthenticatedGroup}},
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

	// Approving and cancelling a request that does not exist, or that the user may not approve, is refused before the
	// handler; reading it is left to the handler, which explains why.
	for _, route := range routes {
		req := httptest.NewRequest(route.method, strings.Replace(route.path, request.ID, "adr1missing", 1), nil)
		require.Equal(t, route.method == http.MethodGet, authorizer.Authorize(req, alice), "%s %s", route.method, req.URL.Path)
	}

	// The UI's own pages, served from the UI's hostname, approve and cancel.
	for _, route := range routes {
		req := httptest.NewRequest(route.method, route.path, nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Origin", "https://ui.example.com")
		require.True(t, authorizer.Authorize(req, alice), "%s %s from the UI's hostname", route.method, route.path)
	}

	// Another site's page reads nothing it could not before, but approves and cancels nothing.
	for _, headers := range []map[string]string{
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "same-site"},
		{"Origin": "https://evil.example.com"},
	} {
		for _, route := range routes {
			req := httptest.NewRequest(route.method, route.path, nil)
			for name, value := range headers {
				req.Header.Set(name, value)
			}
			require.Equal(t, route.method == http.MethodGet, authorizer.Authorize(req, alice), "%v: %s %s", headers, route.method, route.path)
		}
	}
}

// newGatewayTestAuthorizer returns an authorizer with an empty gateway database, for the resource checks that read it,
// such as checkAgentDelegation, and the services the database is in.
func newGatewayTestAuthorizer(t *testing.T, trustedURLs ...string) (*Authorizer, *gatewayclient.Client, *storageservices.Services) {
	t.Helper()
	services, err := storageservices.New(storageservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	database, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate())
	storage := clientfake.NewClientBuilder().WithScheme(storagescheme.Scheme).Build()
	gateway := gatewayclient.New(t.Context(), database, storage, nil, nil, time.Hour, 10, 0, 0, 0, false)
	t.Cleanup(func() { _ = gateway.Close() })
	return NewAuthorizer(gateway, storage, storage, false, nil, nil, nil, trustedURLs...), gateway, services
}
