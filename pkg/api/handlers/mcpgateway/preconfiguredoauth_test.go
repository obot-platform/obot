package mcpgateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	mmmcpcomponent "github.com/obot-platform/mmmcp/component"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/storage"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	vmcpaccess "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"k8s.io/apiserver/pkg/authentication/user"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestAgentGrantFailuresAreReportedAsInvalid checks that a component that refuses an agent whose connection used the
// vMCP's preconfigured OAuth grant is reported as the grant being invalid rather than as needing OAuth, naming only the
// component, since the grant is the vMCP's; and that the gateway refuses a component whose grant broke with a bare 401
// at the component hop, which the composite answers with that 409, and with the 409 itself anywhere else. Neither
// carries a challenge.
func TestAgentGrantFailuresAreReportedAsInvalid(t *testing.T) {
	cfg := mcp.ServerConfig{
		Runtime: types.RuntimeVMCP,
		Components: []mcp.ComponentServer{
			{ComponentID: "granted", Name: "ms1granted", URL: "http://localhost/mcp-connect/msi1granted", OAuthGrant: &mcp.OAuthGrantRef{ComponentID: "granted", Owner: principal.PreconfiguredOAuthOwner("vmcp1agent"), MCPID: "vmcp1agent/granted"}},
			{ComponentID: "ungranted", Name: "ms1ungranted", URL: "http://localhost/mcp-connect/msi1ungranted"},
		},
	}
	response, err := agentOAuthRequiredResponse(api.Context{Request: httptest.NewRequest(http.MethodPost, "/mcp-connect/vmcp1test", nil), User: agentUserInfo(7)}, cfg, []*mmmcpcomponent.AuthorizationError{
		{URL: "http://localhost/mcp-connect/msi1granted", StatusCode: http.StatusUnauthorized},
		{URL: "http://localhost/mcp-connect/msi1ungranted", StatusCode: http.StatusUnauthorized},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusConflict, response.status)
	require.Empty(t, response.headers.Values("WWW-Authenticate"))
	require.Equal(t, vmcpaccess.AgentReadinessFailure{
		Error: vmcpaccess.AgentOAuthRequiredError,
		Reasons: []vmcpaccess.ReadinessReason{
			{ComponentID: "granted", Code: types.AgentReadinessOAuthInvalid},
			{ComponentID: "ungranted", Code: types.AgentReadinessOAuthRequired},
		},
	}, readAgentFailure(t, bytes.NewReader(response.body)))

	componentHop := api.Context{User: agentLoopbackCaller("vmcpi1agent")}
	response = preconfiguredOAuthInvalidResponse(componentHop, "granted")
	require.Equal(t, http.StatusUnauthorized, response.status)
	require.Empty(t, response.headers.Values("WWW-Authenticate"))
	require.NotEmpty(t, mmmcpcomponent.AuthorizationChallenges(&http.Response{StatusCode: response.status, Header: response.headers}), "the composite must read the refusal as the component's authorization failure")

	response = preconfiguredOAuthInvalidResponse(api.Context{User: agentKeyCaller()}, "granted")
	require.Equal(t, http.StatusConflict, response.status)
	require.Empty(t, response.headers.Values("WWW-Authenticate"))
	require.Equal(t, vmcpaccess.AgentReadinessFailure{
		Error:   vmcpaccess.AgentOAuthRequiredError,
		Reasons: []vmcpaccess.ReadinessReason{{ComponentID: "granted", Code: types.AgentReadinessOAuthInvalid}},
	}, readAgentFailure(t, bytes.NewReader(response.body)))

	// Through the composite: the component's bare 401 becomes the agent's 409, naming the grant as invalid.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "MCP server requires authentication", http.StatusUnauthorized)
	}))
	defer upstream.Close()
	gateway, db := newHeadlessTestGatewayClient(t)
	storageClient := newMCPProxyTestStorage()
	compositeCfg := mcp.ServerConfig{
		Runtime: types.RuntimeVMCP,
		Components: []mcp.ComponentServer{{
			ComponentID: "granted",
			Name:        "ms1granted",
			DisplayName: "granted",
			URL:         upstream.URL,
			OAuthGrant:  &mcp.OAuthGrantRef{ComponentID: "granted", Owner: principal.PreconfiguredOAuthOwner("vmcp1agent"), MCPID: "vmcp1agent/granted"},
		}},
	}
	recorder, _ := serveComposite(t, newHeadlessTestManager(t, gateway, storageClient, nil, nil), storageClient, gateway, compositeCfg, "vmcpi1agent", agentLoopbackCaller("vmcpi1agent"))
	require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
	require.Empty(t, recorder.Header().Values("WWW-Authenticate"))
	require.Equal(t, vmcpaccess.AgentReadinessFailure{
		Error:   vmcpaccess.AgentOAuthRequiredError,
		Reasons: []vmcpaccess.ReadinessReason{{ComponentID: "granted", Code: types.AgentReadinessOAuthInvalid}},
	}, readAgentFailure(t, bytes.NewReader(recorder.Body.Bytes())))
	requireNoOAuthState(t, db)
}

// TestComponentHopUsesTheVMCPGrant proxies an agent's composite loopback to its connection to a shared component: the
// upstream receives the token of the vMCP's grant for the component, never the agent's own; a refresh that fails for a
// reason that may pass is a 503 that leaves the grant valid; and without a grant the agent sends no token at all.
// Which agents a grant serves, and a broken grant, are TestComponentConnectionsUseThePreconfiguredOAuth's (pkg/mcp)
// and, end to end, TestAgentsUseTheVMCPGrantAnAdministratorAuthorized's (oauth).
func TestComponentHopUsesTheVMCPGrant(t *testing.T) {
	var (
		lock           sync.Mutex
		authorizations []string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only the proxied MCP request counts: something on the test host probes listening ports.
		if r.Method != http.MethodPost {
			return
		}
		lock.Lock()
		authorizations = append(authorizations, r.Header.Get("Authorization"))
		lock.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	defer upstream.Close()
	tokenEndpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "provider outage", http.StatusServiceUnavailable)
	}))
	defer tokenEndpoint.Close()

	vmcp := &v1.VMCP{Name: "vmcp1hop", Namespace: system.DefaultNamespace, Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
		Components: []types.VMCPComponent{{
			ID:   "one",
			Name: "one",
			CatalogEntry: types.MCPServerCatalogEntrySnapshot{Manifest: types.MCPServerCatalogEntryManifest{
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteCatalogConfig{FixedURL: upstream.URL},
			}},
		}},
		Profiles: []types.VMCPProfile{
			{ID: "vp1seven", Subjects: []types.Subject{{Type: types.SubjectTypeAgent, ID: "7"}}, Permissions: types.VMCPProfilePermissions{AllowAllComponents: true}},
		},
	}}, Status: v1.VMCPStatus{
		// Authorize records a grant before it stores it; without a record the grants stored below would not be looked up.
		PreconfiguredOAuth: []v1.VMCPPreconfiguredOAuthGrant{{ComponentID: "one", GrantIDs: []string{"grant-1", "grant-2"}}},
	}}
	shared := &v1.MCPServer{Name: "ms1hop", Namespace: system.DefaultNamespace, Spec: v1.MCPServerSpec{
		VMCPID:          vmcp.Name,
		VMCPComponentID: "one",
		Manifest:        types.MCPServerManifest{Name: "one", Runtime: types.RuntimeRemote, RemoteConfig: &types.RemoteRuntimeConfig{URL: upstream.URL}},
	}}
	instance := &v1.VMCPInstance{Name: "vmcpi1hop7", Namespace: system.DefaultNamespace, Spec: v1.VMCPInstanceSpec{UserID: "agent:7", Manifest: types.VMCPInstanceManifest{VMCPID: vmcp.Name}}}
	connection := &v1.MCPServerInstance{Name: "msi1hop7", Namespace: system.DefaultNamespace, Spec: v1.MCPServerInstanceSpec{
		UserID:          "agent:7",
		VMCPInstanceID:  instance.Name,
		VMCPComponentID: "one",
		MCPServerName:   shared.Name,
	}}
	storageClient := storage.Client(fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithStatusSubresource(&v1.MCPClientSession{}, &v1.MCPServer{}).
		WithObjects(vmcp, shared, instance, connection).
		Build())
	gateway, _ := newHeadlessTestGatewayClient(t)
	manager := newHeadlessTestManager(t, gateway, storageClient, newRemoteServerCluster(), vmcpaccess.NewPreconfiguredOAuthStore(gateway, nil, nil))
	handler := &Handler{ctx: t.Context(), mcpSessionManager: manager, globalTokenStore: mcp.NewGlobalTokenStore(gateway), auditLogCollector: new(recordingProxyAuditCollector)}

	owner, mcpID := principal.PreconfiguredOAuthOwner(vmcp.Name), vmcpaccess.PreconfiguredOAuthMCPID(vmcp.Name, "one")
	conf := &oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: tokenEndpoint.URL, AuthStyle: oauth2.AuthStyleInParams}}
	require.NoError(t, gateway.ReplaceMCPOAuthGrant(t.Context(), owner, mcpID, upstream.URL, "", "grant-1", "1", conf, &oauth2.Token{AccessToken: "vmcp-grant-token", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)}))
	// The agent's own token for its connection, which it must never use.
	require.NoError(t, gateway.ReplaceMCPOAuthToken(t.Context(), connection.Spec.UserID, connection.Name, upstream.URL, "", "", conf, &oauth2.Token{AccessToken: "agent-own-token"}))

	proxy := func() *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "http://localhost:8080/mcp-connect/"+connection.Name, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		request.SetPathValue("mcp_id", connection.Name)
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		require.NoError(t, handler.Proxy(api.Context{
			Request:        request,
			ResponseWriter: recorder,
			Storage:        storageClient,
			GatewayClient:  gateway,
			APIBaseURL:     "https://obot.example/api",
			User:           agentLoopbackCaller(instance.Name),
		}))
		return recorder
	}

	recorder := proxy()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	lock.Lock()
	require.Equal(t, []string{"Bearer vmcp-grant-token"}, authorizations)
	authorizations = nil
	lock.Unlock()

	// An expired grant whose refresh fails for a reason that may pass: 503, and the grant stays valid.
	require.NoError(t, gateway.ReplaceMCPOAuthGrant(t.Context(), owner, mcpID, upstream.URL, "", "grant-2", "1", conf, &oauth2.Token{AccessToken: "expired", RefreshToken: "refresh", TokenType: "Bearer", Expiry: time.Now().Add(-time.Hour)}))
	recorder = proxy()
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
	stored, err := gateway.GetMCPOAuthToken(t.Context(), owner, mcpID, upstream.URL, "")
	require.NoError(t, err)
	require.Nil(t, stored.InvalidatedAt)

	// Without any grant, the agent reaches the upstream with no token: never with its own.
	require.NoError(t, gateway.DeleteMCPOAuthGrantsForOwner(t.Context(), owner))
	recorder = proxy()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	lock.Lock()
	require.Equal(t, []string{""}, authorizations)
	lock.Unlock()
}

// userCompositeLoopbackCaller returns the principal of the composite loopback token issued for user uid's connection to
// a vMCP, with which the composite reaches each of the user's component connections.
func userCompositeLoopbackCaller(uid, instance string) user.Info {
	return &user.DefaultInfo{Name: uid, UID: uid, Groups: []string{types.GroupMCP, types.GroupCompositeMCP, types.GroupAuthenticated}, Extra: map[string][]string{
		"oauth_connection_id": {instance},
		"oauth_client_id":     {"downstream-client"},
	}}
}

// TestUsersAreToldAnAdministratorMustAuthorizeAgain checks what a user's vMCP connection answers when a component that
// the vMCP preconfigures OAuth for refuses it, at the composite: whether the component hop found the grant broken (a
// bare 401) or the upstream refused the grant's token (a challenge), the user gets a 409 that names the component and
// says an administrator must authorize it again, never a challenge to authorize it themselves, and no challenge is
// retained. A component without preconfigured OAuth is left to the user's own authorization, as before.
func TestUsersAreToldAnAdministratorMustAuthorizeAgain(t *testing.T) {
	granted := mcp.ComponentServer{
		ComponentID: "granted",
		Name:        "ms1granted",
		DisplayName: "Granted",
		URL:         "http://localhost/mcp-connect/msi1granted",
		OAuthGrant:  &mcp.OAuthGrantRef{ComponentID: "granted", Owner: principal.PreconfiguredOAuthOwner("vmcp1users"), MCPID: "vmcp1users/granted"},
	}
	own := mcp.ComponentServer{ComponentID: "own", Name: "ms1own", DisplayName: "Own", URL: "http://localhost/mcp-connect/msi1own"}
	cfg := mcp.ServerConfig{Runtime: types.RuntimeVMCP, Components: []mcp.ComponentServer{granted, own}}
	readFailure := func(t *testing.T, body []byte) preconfiguredOAuthFailure {
		t.Helper()
		var failure preconfiguredOAuthFailure
		require.NoError(t, json.Unmarshal(body, &failure), string(body))
		return failure
	}

	// Any challenged component with preconfigured OAuth makes it the administrator's, and no challenge is answered.
	response, err := userPreconfiguredOAuthResponse(cfg, []*mmmcpcomponent.AuthorizationError{
		{URL: own.URL, StatusCode: http.StatusUnauthorized},
		{URL: granted.URL, StatusCode: http.StatusUnauthorized},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusConflict, response.status)
	require.Empty(t, response.headers.Values("WWW-Authenticate"))
	failure := readFailure(t, response.body)
	require.Equal(t, preconfiguredOAuthInvalidError, failure.Error)
	require.Equal(t, []string{"granted"}, failure.ComponentIDs)
	require.Contains(t, failure.Message, `"Granted"`)
	require.Contains(t, failure.Message, "An administrator must authorize it again")

	// A component without preconfigured OAuth is the user's to authorize, as before.
	response, err = userPreconfiguredOAuthResponse(cfg, []*mmmcpcomponent.AuthorizationError{{URL: own.URL, StatusCode: http.StatusUnauthorized}})
	require.NoError(t, err)
	require.Nil(t, response)
	// A challenge that is not one of the connection's components is refused.
	_, err = userPreconfiguredOAuthResponse(cfg, []*mmmcpcomponent.AuthorizationError{{URL: "http://localhost/mcp-connect/elsewhere"}})
	require.Error(t, err)

	// Outside the component hop, a user is answered with the 409 directly.
	response = preconfiguredOAuthInvalidResponse(api.Context{User: &user.DefaultInfo{UID: "101", Groups: []string{types.GroupAuthenticated}}}, "granted")
	require.Equal(t, http.StatusConflict, response.status)
	require.Equal(t, preconfiguredOAuthInvalidError, readFailure(t, response.body).Error)

	// Through the composite, for a component hop that found the grant broken and for an upstream that refused it.
	for name, refuse := range map[string]http.HandlerFunc{
		"the grant broke": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "MCP server requires authentication", http.StatusUnauthorized)
		},
		"the upstream refused the grant": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", resource_metadata="https://provider.example.com/.well-known/oauth-protected-resource"`)
			http.Error(w, "invalid token", http.StatusUnauthorized)
		},
	} {
		t.Run(name, func(t *testing.T) {
			upstream := httptest.NewServer(refuse)
			defer upstream.Close()
			gateway, db := newHeadlessTestGatewayClient(t)
			storageClient := newMCPProxyTestStorage()
			component := granted
			component.URL = upstream.URL
			compositeCfg := mcp.ServerConfig{Runtime: types.RuntimeVMCP, Components: []mcp.ComponentServer{component}}
			recorder, _ := serveComposite(t, newHeadlessTestManager(t, gateway, storageClient, nil, nil), storageClient, gateway, compositeCfg, "vmcpi1user", userCompositeLoopbackCaller("101", "vmcpi1user"))
			require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
			require.Empty(t, recorder.Header().Values("WWW-Authenticate"))
			failure := readFailure(t, recorder.Body.Bytes())
			require.Equal(t, preconfiguredOAuthInvalidError, failure.Error)
			require.Equal(t, []string{"granted"}, failure.ComponentIDs)
			requireNoOAuthState(t, db)
		})
	}
}
