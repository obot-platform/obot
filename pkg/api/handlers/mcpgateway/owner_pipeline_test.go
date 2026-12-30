package mcpgateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/mmmcp/toolsearch"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/server"
	"github.com/obot-platform/obot/pkg/api/server/ratelimiter"
	"github.com/obot-platform/obot/pkg/auth"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewayserver "github.com/obot-platform/obot/pkg/gateway/server"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/guardrails"
	"github.com/obot-platform/obot/pkg/jwt/persistent"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/mcp/auditlogs"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	vmcpaccess "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/rs/cors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type ownerTestEntitlements struct{}

type ownerBrowserTransport func(*http.Request) (*http.Response, error)

func (ownerTestEntitlements) Entitlements(context.Context) (types.Entitlements, error) {
	return types.Entitlements{}, nil
}

func (f ownerBrowserTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestVMCPPublicOwnerPipeline(t *testing.T) {
	for _, searchEnabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("tool search %t", searchEnabled), func(t *testing.T) {
			testVMCPPublicOwnerPipeline(t, searchEnabled)
		})
	}
}

func testVMCPPublicOwnerPipeline(t *testing.T, searchEnabled bool) {
	t.Helper()
	const (
		base   = "https://obot.example"
		origin = "https://browser.example"
		userID = "42"
		apiKey = "fixture-api-key"
	)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	caller := &user.DefaultInfo{
		Name: "fixture", UID: userID, Groups: []string{types.GroupMCP, types.GroupAuthenticated},
		Extra: map[string][]string{
			"set-cookies":             {"refreshed=session; Path=/"},
			principal.APIKeyIDExtra:   {"7"},
			principal.APIKeyNameExtra: {"records-client"},
		},
	}
	var current atomic.Pointer[gomcp.Server]
	var upstreamServers []*gomcp.Server
	var executed atomic.Int32
	setSchema := func(writeSchema map[string]any) {
		component := gomcp.NewServer(&gomcp.Implementation{Name: "records", Version: "1"}, nil)
		for _, tool := range []*gomcp.Tool{
			{Name: "read_record", InputSchema: map[string]any{"type": "object"}},
			{Name: "write_record", InputSchema: writeSchema},
		} {
			component.AddTool(tool, func(context.Context, *gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
				executed.Add(1)
				return &gomcp.CallToolResult{}, nil
			})
		}
		upstreamServers = append(upstreamServers, component)
		current.Store(component)
	}
	setSchema(map[string]any{"type": "object"})
	// served records the component sessions that served a request beyond the handshake: the client's. The owner's
	// sessions that only watch the components for changes outlive the client's, while their catalogs are cached.
	var served sync.Map
	upstreamHandler := gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return current.Load() }, nil)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sessionID := r.Header.Get("Mcp-Session-Id"); sessionID != "" && r.Method == http.MethodPost {
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			r.Body = io.NopCloser(bytes.NewReader(body))
			var message struct {
				Method string `json:"method"`
			}
			if json.Unmarshal(body, &message) == nil && message.Method != "notifications/initialized" {
				served.Store(sessionID, true)
			}
		}
		upstreamHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(upstream.Close)
	// Google Workspace's MCP servers speak 2026-07-28, which go-sdk serves only statelessly; records' upstream is stateful.
	var confirmedWrites atomic.Int32
	confirmComponent := gomcp.NewServer(&gomcp.Implementation{Name: "drive", Version: "1"}, nil)
	// Like Google Workspace's MCP servers, confirm_write refuses a client that cannot confirm and otherwise writes
	// only when the user accepts.
	confirmComponent.AddTool(&gomcp.Tool{Name: "confirm_write", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, req *gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if caps := req.ClientCapabilities(); caps == nil || caps.Elicitation == nil {
			return &gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: "requires user confirmation"}}}, nil
		}
		if req.Params.RequestState != "confirm" {
			return &gomcp.CallToolResult{
				InputRequests: gomcp.InputRequestMap{"confirm": &gomcp.ElicitParams{
					Message:         "Write the record?",
					RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"confirm": map[string]any{"type": "boolean"}}},
				}},
				RequestState: "confirm",
			}, nil
		}
		if answer, ok := req.Params.InputResponses["confirm"].(*gomcp.ElicitResult); !ok || answer.Action != "accept" || answer.Content["confirm"] != true {
			return &gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: "not written"}}}, nil
		}
		confirmedWrites.Add(1)
		return &gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: "written"}}}, nil
	})
	confirmUpstream := httptest.NewServer(gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return confirmComponent }, &gomcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(confirmUpstream.Close)

	resource := &v1.VMCP{
		Name: "vmcp1fixture", Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			UserID: userID, LegacySlug: "fixture-alias",
			Manifest: types.VMCPManifest{
				DisplayName: "Records", ToolSearch: searchEnabled,
				Components: []types.VMCPComponent{{Name: "records", ID: "records", ForceSingleUser: true}},
			},
		},
	}
	missingOAuth := resource.DeepCopy()
	missingOAuth.Name = "vmcp1missingoauth"
	missingOAuth.Spec.LegacySlug = ""
	missingOAuth.Spec.Manifest.Components[0].CatalogEntry.Manifest.RemoteConfig = &types.RemoteCatalogConfig{StaticOAuthRequired: true}
	missingOAuth.Status.Components = []v1.VMCPComponentStatus{{
		Name:                     "records",
		OAuthCredentialCheckHash: "checked",
	}}
	instance := &v1.VMCPInstance{
		Name: "vmcpi1fixture", Namespace: system.DefaultNamespace,
		Spec: v1.VMCPInstanceSpec{UserID: userID, LegacySlug: "ms1fixture", Manifest: types.VMCPInstanceManifest{VMCPID: resource.Name}},
	}
	instance.CreationTimestamp = metav1.NewTime(time.Unix(20, 0))
	retiring := instance.DeepCopy()
	retiring.Name = "vmcpi1retiring"
	retiring.Spec.LegacySlug = "ms1retiring"
	retiring.CreationTimestamp = metav1.NewTime(time.Unix(10, 0))
	retiring.DeletionTimestamp = new(metav1.Now())
	retiring.Finalizers = []string{v1.VMCPInstanceFinalizer}
	components := vmcpaccess.EnabledComponents(caller, *resource, vmcpaccess.ComponentsForInstance(*resource, *instance))
	instance.Status.ConfigurationCheckHash = vmcpaccess.ConfigurationCheckHash(components, "")
	backing := &v1.MCPServer{
		Name: "ms1records", Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerSpec{
			UserID: userID, VMCPInstanceID: instance.Name, VMCPComponentID: "records",
			Manifest: types.MCPServerManifest{
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteRuntimeConfig{URL: upstream.URL},
			},
		},
	}
	confirmResource := &v1.VMCP{
		Name: "vmcp1confirm", Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			UserID: userID,
			Manifest: types.VMCPManifest{
				DisplayName: "Drive", ToolSearch: searchEnabled,
				Components: []types.VMCPComponent{{Name: "drive", ID: "drive", ForceSingleUser: true}},
			},
		},
	}
	confirmInstance := &v1.VMCPInstance{
		Name: "vmcpi1confirm", Namespace: system.DefaultNamespace,
		Spec: v1.VMCPInstanceSpec{UserID: userID, Manifest: types.VMCPInstanceManifest{VMCPID: confirmResource.Name}},
	}
	confirmInstance.Status.ConfigurationCheckHash = vmcpaccess.ConfigurationCheckHash(
		vmcpaccess.EnabledComponents(caller, *confirmResource, vmcpaccess.ComponentsForInstance(*confirmResource, *confirmInstance)), "")
	confirmBacking := &v1.MCPServer{
		Name: "ms1drive", Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerSpec{
			UserID: userID, VMCPInstanceID: confirmInstance.Name, VMCPComponentID: "drive",
			Manifest: types.MCPServerManifest{
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteRuntimeConfig{URL: confirmUpstream.URL},
			},
		},
	}
	storage := &vmcpInitialEventsClient{WithWatch: fake.NewClientBuilder().
		WithScheme(scheme.Scheme).
		WithObjects(resource, missingOAuth, instance, retiring, backing, confirmResource, confirmInstance, confirmBacking).
		WithStatusSubresource(&v1.MCPClientSession{}, &v1.MCPServer{}).
		WithIndex(&v1.VMCP{}, "spec.legacySlug", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCP).Spec.LegacySlug} }).
		WithIndex(&v1.VMCPInstance{}, "spec.legacySlug", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.LegacySlug} }).
		WithIndex(&v1.VMCPInstance{}, "spec.userID", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.UserID} }).
		WithIndex(&v1.VMCPInstance{}, "spec.manifest.vmcpID", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.Manifest.VMCPID} }).
		WithIndex(&v1.MCPServer{}, "spec.vmcpInstanceID", func(obj kclient.Object) []string { return []string{obj.(*v1.MCPServer).Spec.VMCPInstanceID} }).
		Build()}
	gateway, db := newHeadlessTestGatewayClient(t)
	tokens, err := persistent.NewTokenService(base, gateway)
	require.NoError(t, err)
	require.NoError(t, tokens.EnsureJWK(ctx))

	// A shared vMCP that a profile grants an agent, whose requests take the same handoff to the owner.
	agentRecord, err := gateway.CreateAgent(ctx, gatewaytypes.Agent{
		DisplayName: "records agent",
		Profiles:    []types.AgentProfile{{Name: "everyone", Subjects: []types.Subject{{Type: types.SubjectTypeSelector, ID: types.SubjectWildcardID}}}},
	})
	require.NoError(t, err)
	// The same agent acting on behalf of the user, with a token minted from a stored delegation.
	require.NoError(t, db.Create(&gatewaytypes.User{ID: 42, Username: "fixture", HashedUsername: "hashed-fixture", Email: "fixture@example.com", Role: types.RoleBasic}).Error)
	agentKey, err := gateway.CreateAgentAPIKey(ctx, agentRecord.ID, gatewaytypes.AgentAPIKeyCreateRequest{Name: "records", MCPServerIDs: []string{"*"}})
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, db.Create(&gatewaytypes.AgentDelegation{ID: "adl1records", AgentID: agentRecord.ID, UserID: 42, APIKeyID: agentKey.ID, FirstApprovedAt: now, LastApprovedAt: now}).Error)
	delegatedToken, _, err := tokens.NewDelegatedToken(ctx, agentRecord.ID, 42, "adl1records", agentKey.ID, 0)
	require.NoError(t, err)
	delegatedAuth := gatewayserver.NewDelegatedTokenAuthenticator(gateway, tokens)
	delegatedRequest := httptest.NewRequest(http.MethodPost, "/mcp-connect/vmcp1agents", nil)
	delegatedRequest.Header.Set("Authorization", "Bearer "+delegatedToken)
	delegatedResponse, ok, err := delegatedAuth.AuthenticateRequest(delegatedRequest)
	require.NoError(t, err)
	require.True(t, ok)
	delegatedOwner, err := principal.CallerOwner(delegatedResponse.User)
	require.NoError(t, err)
	agentCaller := gatewayclient.AgentUserInfo(agentRecord, []string{types.GroupMCP, types.GroupAuthenticated}, map[string][]string{
		"authorized_mcp_ids": {"*"},
	})
	agentOwner, err := principal.CallerOwner(agentCaller)
	require.NoError(t, err)
	shared := resource.DeepCopy()
	shared.Name, shared.ResourceVersion, shared.Spec.UserID, shared.Spec.LegacySlug = "vmcp1agents", "", "", ""
	shared.Spec.Manifest.Profiles = []types.VMCPProfile{{
		ID:          "vp1agent",
		Subjects:    []types.Subject{{Type: types.SubjectTypeAgent, ID: strconv.FormatUint(uint64(agentRecord.ID), 10)}},
		Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
	}}
	require.NoError(t, storage.Create(ctx, shared))
	// Each agent caller's own connection to the shared vMCP, as the controllers leave it.
	agentInstances := map[string]string{}
	for owner, caller := range map[string]user.Info{agentOwner: agentCaller, delegatedOwner: delegatedResponse.User} {
		name := "vmcpi1agent" + strconv.Itoa(len(agentInstances))
		connection := &v1.VMCPInstance{
			Name: name, Namespace: system.DefaultNamespace,
			Spec: v1.VMCPInstanceSpec{UserID: owner, Manifest: types.VMCPInstanceManifest{VMCPID: shared.Name}},
		}
		connection.Status.ConfigurationCheckHash = vmcpaccess.ConfigurationCheckHash(
			vmcpaccess.EnabledComponents(caller, *shared, vmcpaccess.ComponentsForInstance(*shared, *connection)), "")
		server := backing.DeepCopy()
		server.Name, server.ResourceVersion = "ms1records"+name, ""
		server.Spec.UserID, server.Spec.VMCPInstanceID = owner, name
		require.NoError(t, storage.Create(ctx, connection))
		require.NoError(t, storage.Create(ctx, server))
		agentInstances[owner] = name
	}

	index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{
		"server-names":        func(any) ([]string, error) { return []string{resource.Name}, nil },
		"catalog-names":       func(any) ([]string, error) { return nil, nil },
		"catalog-entry-names": func(any) ([]string, error) { return nil, nil },
		"selectors":           func(any) ([]string, error) { return nil, nil },
	})
	selectors := types.MCPSelectors{{Method: "tools/call", Identifiers: []string{"write_record"}}}
	for _, filter := range []*v1.MCPWebhookValidation{
		{
			Spec:   v1.MCPWebhookValidationSpec{Manifest: types.MCPWebhookValidationManifest{Selectors: selectors}},
			Status: v1.MCPWebhookValidationStatus{Configured: true},
		},
		{
			Spec: v1.MCPWebhookValidationSpec{Manifest: types.MCPWebhookValidationManifest{
				Selectors: selectors,
				Guardrail: &types.MCPGuardrailFilterConfig{
					GuardrailIDs: []string{"secrets"}, Action: types.MCPGuardrailActionBlock,
					Direction: types.MCPGuardrailDirectionRequest, SamplingRate: 100,
				},
			}},
		},
	} {
		filter.Name = "policy"
		if filter.Spec.Manifest.Guardrail != nil {
			filter.Name = "secrets"
		}
		filter.Namespace = system.DefaultNamespace
		require.NoError(t, index.Add(filter))
	}
	type replica struct {
		*httptest.Server
		tunnel                *tunnel.Manager
		collector             *recordingProxyAuditCollector
		rateLimit             int
		publicAuth, hookCalls atomic.Int32
		// interrupted counts handoffs the owner read and then dropped before answering, as an owner that goes away would.
		interrupt   atomic.Bool
		interrupted atomic.Int32
	}
	startReplica := func(id string) *replica {
		t.Helper()
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = listener.Close() })
		local := "http://" + listener.Addr().String()
		r := &replica{collector: new(recordingProxyAuditCollector), rateLimit: 100}
		if id == "second" {
			r.rateLimit = 200
		}
		r.tunnel, err = tunnel.NewManager(ctx, local, storage, tunnel.PeerConfig{
			ID: id, Token: "fixture-peer", ServiceName: "fixture", ServiceNamespace: system.DefaultNamespace,
		})
		require.NoError(t, err)
		t.Cleanup(r.tunnel.Close)
		kube := newMCPProxyTestKube()
		sessions, err := mcp.NewSessionManager(ctx, false, false, mcp.NewGlobalTokenStore(gateway), tokens, base, listener.Addr().(*net.TCPAddr).Port,
			mcp.Options{MCPRuntimeBackend: mcp.RuntimeBackendKubernetes, MCPNamespace: "mcp"}, mcp.NewWebhookHelper(index, base),
			&rest.Config{Host: "http://kubernetes.invalid"}, kube, kube, storage, gateway, system.DefaultNamespace, r.tunnel, vmcpaccess.NewPreconfiguredOAuthStore(gateway, nil, nil), nil)
		require.NoError(t, err)
		t.Cleanup(sessions.Close)
		h, err := NewHandler(ctx, sessions, mcp.NewGlobalTokenStore(gateway), tokens, r.collector, base, filepath.Join(t.TempDir(), "catalog.db"), "", r.tunnel, nil, guardrails.New(&guardrailStore{}, nil), nil)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, h.Close()) })
		h.hookRunner = &scriptedMCPHookRunner{run: func(input mcp.SessionMessageHook, _ string) (mcp.SessionMessageHook, bool, error) {
			var params struct{ Name string }
			if len(input.Message.Params) != 0 {
				if err := json.Unmarshal(input.Message.Params, &params); err != nil {
					return mcp.SessionMessageHook{}, false, err
				}
				assert.Equal(t, "write_record", params.Name)
				r.hookCalls.Add(1)
			}
			return mcp.SessionMessageHook{Accept: true, Message: input.Message}, true, nil
		}}
		// As the server wires it, a handoff token authenticates only on the owner's tunnel.
		authenticator := authn.NewAuthenticator(r.tunnel.RequireOwnerTunnelForHandoffs(authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
			if principal, ok, err := r.tunnel.AuthenticateRequest(req); ok || err != nil {
				return principal, ok, err
			}
			bearer := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
			if persistent.ClaimsDelegatedToken(bearer) {
				return delegatedAuth.AuthenticateRequest(req)
			}
			// Loopback and handoff tokens authenticate as the server's token authenticator admits them.
			if claims, err := tokens.DecodeToken(req.Context(), bearer); err == nil && claims.MCPID != "" {
				return tokens.AuthenticateRequest(req)
			}
			r.publicAuth.Add(1)
			if bearer == apiKey || req.Header.Get("X-API-Key") == apiKey {
				return &authenticator.Response{User: caller}, true, nil
			}
			if bearer == "agent" {
				return &authenticator.Response{User: agentCaller}, true, nil
			}
			if bearer == "other-user" {
				return &authenticator.Response{User: &user.DefaultInfo{UID: "99", Groups: caller.Groups}}, true, nil
			}
			if cookie, err := req.Cookie(auth.ObotAccessTokenCookie); err == nil && cookie.Value == "fixture" {
				return &authenticator.Response{User: caller}, true, nil
			}
			return authn.Anonymous{}.AuthenticateRequest(req)
		})))
		limiter, err := ratelimiter.New(ratelimiter.Options{UnauthenticatedRateLimit: 100, AuthenticatedRateLimit: r.rateLimit})
		require.NoError(t, err)
		router := server.NewServer(storage, gateway, nil, system.DefaultNamespace, authenticator,
			authz.NewAuthorizer(gateway, storage, storage, false, nil, nil, nil), nil, nil, limiter, base, "", nil, ownerTestEntitlements{})
		router.HandleFunc("/mcp-connect/{mcp_id}", h.Proxy)
		router.HandleFunc("/mcp-connect-composite/{mcp_id}", func(req api.Context) error {
			if slices.Contains(req.User.GetGroups(), types.GroupVMCPHandoff) && r.interrupt.Load() {
				_, _ = io.Copy(io.Discard, req.Request.Body)
				r.interrupted.Add(1)
				panic(http.ErrAbortHandler)
			}
			if slices.Contains(req.User.GetGroups(), types.GroupVMCPHandoff) {
				// The owner's policy sees the client's headers: no X-Forwarded-For the client didn't send.
				assert.False(t, strings.HasPrefix(req.Request.Header.Get("X-Forwarded-For"), "127.0.0.1"), req.Request.Header.Get("X-Forwarded-For"))
				// The owner receives the caller only as the signed handoff token, never the client's credentials.
				assert.Empty(t, req.Request.Header.Get("Cookie"))
				assert.Empty(t, req.Request.Header.Get("X-API-Key"))
				public, err := url.Parse(cmp.Or(req.User.GetExtra()["resource"]...))
				if assert.NoError(t, err) && !principal.ClaimsAgent(req.User) {
					assert.Contains(t, []string{resource.Name, resource.Spec.LegacySlug, instance.Spec.LegacySlug, confirmResource.Name}, strings.TrimPrefix(public.Path, "/mcp-connect/"))
					assert.Equal(t, "public.example", public.Host)
					assert.Equal(t, userID, req.User.GetUID())
					assert.Equal(t, []string{"records-client"}, req.User.GetExtra()[principal.APIKeyNameExtra])
				} else if err == nil {
					// Agents call the shared vMCP without a browser; checkAgent asserts what the owner ran.
					assert.Equal(t, "/mcp-connect/"+shared.Name, public.Path)
				}
			}
			return h.ProxyComposite(req)
		})
		router.HTTPHandle("GET "+tunnel.PeerConnectPath, http.HandlerFunc(r.tunnel.ServePeer))
		router.HTTPHandle("GET /tunnel/composite/register/{key}", http.HandlerFunc(r.tunnel.ServeCompositeRegistration))
		listenerServer := httptest.NewUnstartedServer(cors.New(cors.Options{
			AllowedOrigins: []string{"*"}, AllowedMethods: []string{http.MethodGet, http.MethodPost, http.MethodDelete},
			AllowedHeaders: []string{"*"}, ExposedHeaders: []string{"*"},
		}).Handler(router))
		_ = listenerServer.Listener.Close()
		listenerServer.Listener = listener
		listenerServer.Start()
		t.Cleanup(listenerServer.Close)
		// Cleanups run last first, in the order the server shuts down: the composite's watch streams to its components
		// pass through the listener, so they end before the listener waits for its connections, and the handler closes
		// after it.
		t.Cleanup(h.StopCompositeWatches)
		r.Server = listenerServer
		return r
	}
	first := startReplica("first")
	second := startReplica("second")
	peerURL := func(r *replica) string { return strings.Replace(r.URL, "http://", "ws://", 1) + tunnel.PeerConnectPath }
	first.tunnel.ReconcilePeers(map[string]string{"second": peerURL(second)})
	second.tunnel.ReconcilePeers(map[string]string{"first": peerURL(first)})
	key := tunnel.CompositeSessionKey(instance.Name)

	browserRequest := func(method, path, body string, headers map[string]string) *http.Response {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, method, first.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		request.Host = "public.example"
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		response, err := first.Client().Do(request)
		require.NoError(t, err)
		t.Cleanup(func() { _ = response.Body.Close() })
		return response
	}
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"browser","version":"1"},"capabilities":{}}}`
	preflight := browserRequest(http.MethodOptions, "/mcp-connect/"+resource.Name, "", map[string]string{
		"Origin": origin, "Access-Control-Request-Method": "POST",
		"Access-Control-Request-Headers": "authorization, content-type, mcp-protocol-version, mcp-session-id, x-api-key",
	})
	require.Equal(t, http.StatusNoContent, preflight.StatusCode)
	require.Equal(t, []string{"*"}, preflight.Header.Values("Access-Control-Allow-Origin"))
	require.Len(t, preflight.Header.Values("Access-Control-Allow-Headers"), 1)
	require.Contains(t, strings.ToLower(preflight.Header.Get("Access-Control-Allow-Headers")), "mcp-session-id")
	require.Empty(t, preflight.Header.Get("Access-Control-Allow-Credentials"))
	require.Zero(t, first.publicAuth.Load())
	forged := browserRequest(http.MethodPost, "/mcp-connect-composite/"+instance.Name, initialize, map[string]string{
		"X-API-Key": apiKey, "X-Obot-MCP-Composite-Owner": "forged", "X-Obot-Composite-Public-Request": "forged",
	})
	require.Equal(t, http.StatusForbidden, forged.StatusCode)
	// Without the owner marker the handoff authenticates nobody, so the caller's own credential is used and denied the route.
	require.Equal(t, int32(1), first.publicAuth.Load(), "a forged handoff is an ordinary caller")
	direct := browserRequest(http.MethodPost, "/mcp-connect-composite/"+instance.Name, initialize, map[string]string{"X-API-Key": apiKey})
	require.Equal(t, http.StatusForbidden, direct.StatusCode)
	unauthorized := browserRequest(http.MethodPost, "/mcp-connect/"+instance.Spec.LegacySlug, initialize, map[string]string{
		"Authorization": "Bearer other-user",
	})
	require.Equal(t, http.StatusForbidden, unauthorized.StatusCode)
	deleting := browserRequest(http.MethodPost, "/mcp-connect/"+retiring.Name+"?method=initialize", initialize, map[string]string{
		"Origin": "https://public.example", "Sec-Fetch-Site": "same-origin", "Cookie": auth.ObotAccessTokenCookie + "=fixture",
	})
	require.Equal(t, http.StatusForbidden, deleting.StatusCode)
	require.False(t, first.tunnel.HasCompositeSession(tunnel.CompositeSessionKey(retiring.Name)))
	crossSiteCookie := browserRequest(http.MethodPost, "/mcp-connect/"+resource.Name, initialize, map[string]string{
		"Origin": origin, "Sec-Fetch-Site": "cross-site", "Cookie": auth.ObotAccessTokenCookie + "=fixture",
	})
	require.Equal(t, http.StatusForbidden, crossSiteCookie.StatusCode)
	missingOAuthResponse := browserRequest(http.MethodPost, "/mcp-connect/"+missingOAuth.Name, initialize, map[string]string{
		"X-API-Key": apiKey,
	})
	// The refusal answers the client's call, as a deployment failure does.
	require.Equal(t, http.StatusOK, missingOAuthResponse.StatusCode)
	require.Equal(t, []string{"refreshed=session; Path=/"}, missingOAuthResponse.Header.Values("Set-Cookie"))
	require.Contains(t, readBody(t, missingOAuthResponse.Body), "requires administrator static OAuth configuration")
	created, err := vmcpaccess.FindInstance(ctx, storage, missingOAuth.Namespace, missingOAuth.Name, userID)
	require.NoError(t, err)
	require.Nil(t, created)
	require.False(t, first.tunnel.HasCompositeSession(key))
	require.False(t, second.tunnel.HasCompositeSession(key))

	newBrowserSessionWith := func(ingress, owner *replica, connectID string, options *gomcp.ClientOptions, protocolVersion string) *gomcp.ClientSession {
		t.Helper()
		client := &http.Client{Transport: ownerBrowserTransport(func(req *http.Request) (*http.Response, error) {
			req = req.Clone(req.Context())
			req.Host = "public.example"
			req.Header.Set("Origin", origin)
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			req.Header.Set("Sec-Fetch-Mode", "cors")
			if connectID == instance.Spec.LegacySlug {
				req.Header.Set("Authorization", "Bearer "+apiKey)
			} else {
				req.Header.Set("X-API-Key", apiKey)
			}
			beforeIngress, beforeOwner := ingress.publicAuth.Load(), owner.publicAuth.Load()
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				return nil, err
			}
			if resp.StatusCode < 400 {
				assert.Equal(t, []string{"*"}, resp.Header.Values("Access-Control-Allow-Origin"))
				assert.Equal(t, []string{"refreshed=session; Path=/"}, resp.Header.Values("Set-Cookie"))
				assert.Equal(t, []string{strconv.Itoa(ingress.rateLimit)}, resp.Header.Values("X-RateLimit-Limit"))
				assert.Len(t, resp.Header.Values("X-RateLimit-Remaining"), 1)
				assert.Equal(t, beforeIngress+1, ingress.publicAuth.Load())
				if ingress != owner {
					assert.Equal(t, beforeOwner, owner.publicAuth.Load())
				}
			}
			return resp, nil
		})}
		session, err := gomcp.NewClient(&gomcp.Implementation{Name: "browser", Version: "1"}, options).Connect(ctx,
			&gomcp.StreamableClientTransport{Endpoint: ingress.URL + "/mcp-connect/" + connectID, DisableStandaloneSSE: true, HTTPClient: client},
			&gomcp.ClientSessionOptions{ProtocolVersion: protocolVersion})
		require.NoError(t, err)
		return session
	}
	newBrowserSession := func(ingress, owner *replica, connectID string) *gomcp.ClientSession {
		t.Helper()
		return newBrowserSessionWith(ingress, owner, connectID, nil, "2025-11-25")
	}
	search := func(session *gomcp.ClientSession, tool string) toolsearch.Hit {
		t.Helper()
		result, err := session.CallTool(ctx, &gomcp.CallToolParams{Name: toolsearch.SearchToolName, Arguments: map[string]any{"query": tool}})
		require.NoError(t, err)
		require.False(t, result.IsError, "%v", result.Content)
		var found toolsearch.Results
		require.NoError(t, json.Unmarshal([]byte(result.Content[0].(*gomcp.TextContent).Text), &found))
		for _, result := range found.Tools {
			if result.Reference.Name == tool {
				return result
			}
		}
		t.Fatalf("tool %q absent from search: %#v", tool, found)
		return toolsearch.Hit{}
	}
	call := func(session *gomcp.ClientSession, ref toolsearch.Hit, args map[string]any) (*gomcp.CallToolResult, error) {
		t.Helper()
		return session.CallTool(ctx, &gomcp.CallToolParams{Name: toolsearch.CallToolName, Arguments: map[string]any{
			"name": ref.Reference.Name, "revision": ref.Revision, "arguments": args,
		}})
	}

	// checkConfirmation calls confirm_write as a stateless client, the way Claude Code connects, through first to the
	// owner, second: the component's confirmation reaches the user, and the write happens only when they accept
	// (obot-platform/obot#8703).
	checkConfirmation := func() {
		t.Helper()
		confirmKey := tunnel.CompositeSessionKey(confirmInstance.Name)
		if !second.tunnel.HasCompositeSession(confirmKey) {
			require.NoError(t, second.tunnel.ClaimCompositeSession(ctx, ctx, confirmKey))
		}
		require.Eventually(t, func() bool { return first.tunnel.HasCompositeSession(confirmKey) }, 5*time.Second, 10*time.Millisecond)
		for _, tc := range []struct {
			name       string
			answer     string
			wantText   string
			wantWrites int32
			wantAsked  bool
		}{
			{
				name:       "accept",
				answer:     "accept",
				wantText:   "written",
				wantWrites: 1,
				wantAsked:  true,
			},
			{
				name:       "decline",
				answer:     "decline",
				wantText:   "not written",
				wantWrites: 0,
				wantAsked:  true,
			},
			{
				name:       "no elicitation",
				wantText:   "requires user confirmation",
				wantWrites: 0,
				wantAsked:  false,
			},
		} {
			var asked atomic.Bool
			options := &gomcp.ClientOptions{}
			if tc.answer != "" {
				options.ElicitationHandler = func(context.Context, *gomcp.ElicitRequest) (*gomcp.ElicitResult, error) {
					asked.Store(true)
					if tc.answer != "accept" {
						return &gomcp.ElicitResult{Action: tc.answer}, nil
					}
					return &gomcp.ElicitResult{Action: "accept", Content: map[string]any{"confirm": true}}, nil
				}
			}
			before := confirmedWrites.Load()
			session := newBrowserSessionWith(first, second, confirmResource.Name, options, "2026-07-28")
			var (
				result *gomcp.CallToolResult
				err    error
			)
			if searchEnabled {
				result, err = call(session, search(session, "confirm_write"), map[string]any{})
			} else {
				result, err = session.CallTool(ctx, &gomcp.CallToolParams{Name: "confirm_write"})
			}
			require.NoError(t, err, tc.name)
			require.NoError(t, session.Close())
			require.False(t, result.IsError, "%s: %v", tc.name, result.Content)
			require.Equal(t, tc.wantText, result.Content[0].(*gomcp.TextContent).Text, tc.name)
			require.Equal(t, tc.wantWrites, confirmedWrites.Load()-before, tc.name)
			require.Equal(t, tc.wantAsked, asked.Load(), tc.name)
		}
	}

	// checkAgent connects an agent through first to its connection's owner, second, and calls a tool there.
	checkAgent := func(bearer, owner string) {
		t.Helper()
		ownerKey := tunnel.CompositeSessionKey(agentInstances[owner])
		if !second.tunnel.HasCompositeSession(ownerKey) {
			require.NoError(t, second.tunnel.ClaimCompositeSession(ctx, ctx, ownerKey))
		}
		require.Eventually(t, func() bool { return first.tunnel.HasCompositeSession(ownerKey) }, 5*time.Second, 10*time.Millisecond)
		client := &http.Client{Transport: ownerBrowserTransport(func(req *http.Request) (*http.Response, error) {
			req = req.Clone(req.Context())
			req.Header.Set("Authorization", "Bearer "+bearer)
			return http.DefaultTransport.RoundTrip(req)
		})}
		session, err := gomcp.NewClient(&gomcp.Implementation{Name: "agent", Version: "1"}, nil).Connect(ctx,
			&gomcp.StreamableClientTransport{Endpoint: first.URL + "/mcp-connect/" + shared.Name, DisableStandaloneSSE: true, HTTPClient: client},
			&gomcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
		require.NoError(t, err)
		defer session.Close()
		var result *gomcp.CallToolResult
		if searchEnabled {
			result, err = call(session, search(session, "read_record"), map[string]any{})
		} else {
			result, err = session.CallTool(ctx, &gomcp.CallToolParams{Name: "read_record"})
		}
		require.NoError(t, err)
		require.False(t, result.IsError, "%v", result.Content)
		second.collector.mu.Lock()
		defer second.collector.mu.Unlock()
		require.True(t, slices.ContainsFunc(second.collector.entries, func(entry auditlogs.MCPAuditLog) bool {
			return entry.CallIdentifier == "read_record" && entry.Subject == owner && entry.Metadata["mcpID"] == shared.Name
		}), "the owner did not audit the agent's call")
	}

	if !searchEnabled {
		require.NoError(t, second.tunnel.ClaimCompositeSession(ctx, ctx, key))
		require.Eventually(t, func() bool { return first.tunnel.HasCompositeSession(key) }, 5*time.Second, 10*time.Millisecond)
		session := newBrowserSession(first, second, resource.Spec.LegacySlug)
		defer session.Close()
		result, err := session.CallTool(ctx, &gomcp.CallToolParams{Name: "write_record"})
		require.NoError(t, err)
		require.False(t, result.IsError, "%v", result.Content)
		require.Equal(t, int32(1), executed.Load())
		require.Equal(t, int32(1), second.hookCalls.Load())
		require.Zero(t, first.hookCalls.Load())
		checkConfirmation()

		beforeIngress, beforeOwner := first.publicAuth.Load(), second.publicAuth.Load()
		sameOriginCookie := browserRequest(http.MethodPost, "/mcp-connect/"+resource.Name+"?method=initialize", initialize, map[string]string{
			"Origin": "https://public.example", "Sec-Fetch-Site": "same-origin", "Cookie": auth.ObotAccessTokenCookie + "=fixture",
			"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
		})
		require.Equal(t, http.StatusOK, sameOriginCookie.StatusCode)
		require.Equal(t, []string{"refreshed=session; Path=/"}, sameOriginCookie.Header.Values("Set-Cookie"))
		require.Equal(t, beforeIngress+1, first.publicAuth.Load())
		require.Equal(t, beforeOwner, second.publicAuth.Load())
		checkAgent("agent", agentOwner)
		checkAgent(delegatedToken, delegatedOwner)
		return
	}

	local := newBrowserSession(first, first, resource.Name)
	oldWrite := search(local, "write_record")
	oldRead := search(local, "read_record")
	require.NoError(t, local.Close())
	first.tunnel.CloseCompositeSessions()
	require.Eventually(t, func() bool { return !second.tunnel.HasCompositeSession(key) }, 5*time.Second, 10*time.Millisecond)
	setSchema(map[string]any{
		"type":       "object",
		"properties": map[string]any{"note": map[string]any{"type": "string"}},
	})
	require.NoError(t, second.tunnel.ClaimCompositeSession(ctx, ctx, key))
	require.Eventually(t, func() bool { return first.tunnel.HasCompositeSession(key) }, 5*time.Second, 10*time.Millisecond)
	session := newBrowserSession(first, second, instance.Spec.LegacySlug)
	defer session.Close()
	newWrite := search(session, "write_record")
	require.NotEqual(t, oldWrite.Revision, newWrite.Revision)
	require.Equal(t, oldRead.Revision, search(session, "read_record").Revision)
	stale, err := call(session, oldWrite, map[string]any{})
	require.NoError(t, err)
	require.True(t, stale.IsError)
	require.Contains(t, stale.Content[0].(*gomcp.TextContent).Text, "STALE_TOOL_REFERENCE")
	require.Zero(t, executed.Load())
	require.Zero(t, second.hookCalls.Load())

	_, err = call(session, newWrite, map[string]any{"note": testSecret})
	require.ErrorContains(t, err, `Blocked by the "secrets" guardrail`)
	require.Zero(t, executed.Load())
	require.Equal(t, int32(1), second.hookCalls.Load())
	fresh, err := call(session, newWrite, map[string]any{"note": "safe"})
	require.NoError(t, err)
	require.False(t, fresh.IsError)
	require.Equal(t, int32(1), executed.Load())
	require.Equal(t, int32(2), second.hookCalls.Load())
	require.Zero(t, first.hookCalls.Load())
	checkConfirmation()

	func() {
		second.collector.mu.Lock()
		defer second.collector.mu.Unlock()
		var attributed int
		for _, entry := range second.collector.entries {
			if entry.CallIdentifier == "write_record" {
				attributed++
				require.Equal(t, userID, entry.Subject)
				require.Equal(t, resource.Name, entry.Metadata["mcpID"])
				// The owner attributes the call to the caller's key, which it never sees.
				require.Equal(t, "7", entry.Metadata[principal.APIKeyIDExtra])
				require.Equal(t, "records-client", entry.Metadata[principal.APIKeyNameExtra])
			}
		}
		require.Equal(t, 2, attributed)
	}()
	checkAgent("agent", agentOwner)
	checkAgent(delegatedToken, delegatedOwner)

	require.NoError(t, session.Close())
	// The owner ends the component sessions that served the client after the client's, through its own listener.
	servedSessions := 0
	served.Range(func(any, any) bool { servedSessions++; return true })
	require.NotZero(t, servedSessions, "no component session served the client")
	require.Eventually(t, func() bool {
		for _, server := range upstreamServers {
			for componentSession := range server.Sessions() {
				if _, ok := served.Load(componentSession.ID()); ok {
					return false
				}
			}
		}
		return true
	}, 5*time.Second, 10*time.Millisecond)
	// Without Sec-Fetch-Site, the owner compares Origin with the public host, as ingress does.
	originOnlyCookie := browserRequest(http.MethodPost, "/mcp-connect/"+resource.Name, initialize, map[string]string{
		"Origin": "https://public.example", "Cookie": auth.ObotAccessTokenCookie + "=fixture",
		"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
	})
	require.Equal(t, http.StatusOK, originOnlyCookie.StatusCode, readBody(t, originOnlyCookie.Body))
	// A client's own bearer token and a legacy handoff header naming another caller never reach the owner, which runs
	// as the caller ingress admitted.
	beforeAudit := func() int {
		second.collector.mu.Lock()
		defer second.collector.mu.Unlock()
		return len(second.collector.entries)
	}()
	forgedIdentity := browserRequest(http.MethodPost, "/mcp-connect/"+resource.Name, initialize, map[string]string{
		"X-API-Key": apiKey, "Authorization": "Bearer forged-handoff", "X-Obot-Composite-Public-Request": "forged",
		"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
	})
	require.Equal(t, http.StatusOK, forgedIdentity.StatusCode, readBody(t, forgedIdentity.Body))
	require.Eventually(t, func() bool {
		second.collector.mu.Lock()
		defer second.collector.mu.Unlock()
		return len(second.collector.entries) > beforeAudit
	}, 5*time.Second, 10*time.Millisecond)
	func() {
		second.collector.mu.Lock()
		defer second.collector.mu.Unlock()
		for _, entry := range second.collector.entries[beforeAudit:] {
			require.Equal(t, userID, entry.Subject)
		}
	}()
	// The owner audits the client's address as one replica would: the leftmost X-Forwarded-For entry behind a proxy,
	// and otherwise the address that reached ingress.
	for forwardedFor, want := range map[string]string{"203.0.113.7, 10.0.0.1": "203.0.113.7", "": "127.0.0.1:"} {
		before := func() int {
			second.collector.mu.Lock()
			defer second.collector.mu.Unlock()
			return len(second.collector.entries)
		}()
		headers := map[string]string{"X-API-Key": apiKey, "Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
		if forwardedFor != "" {
			headers["X-Forwarded-For"] = forwardedFor
		}
		addressed := browserRequest(http.MethodPost, "/mcp-connect/"+resource.Name, initialize, headers)
		require.Equal(t, http.StatusOK, addressed.StatusCode, readBody(t, addressed.Body))
		require.Eventually(t, func() bool {
			second.collector.mu.Lock()
			defer second.collector.mu.Unlock()
			return len(second.collector.entries) > before
		}, 5*time.Second, 10*time.Millisecond)
		func() {
			second.collector.mu.Lock()
			defer second.collector.mu.Unlock()
			for _, entry := range second.collector.entries[before:] {
				require.True(t, strings.HasPrefix(entry.ClientIP, want), "X-Forwarded-For %q: audited client IP %q", forwardedFor, entry.ClientIP)
			}
		}()
	}

	// A handoff token captured in transit authenticates nowhere but the owner's tunnel: not on a public route, and not
	// sent straight to the owner's composite route.
	for name, captured := range map[string]struct {
		caller   user.Info
		vmcp     string
		instance string
	}{
		"user":                      {caller: caller, vmcp: resource.Name, instance: instance.Name},
		"agent":                     {caller: agentCaller, vmcp: shared.Name, instance: agentInstances[agentOwner]},
		"agent on behalf of a user": {caller: delegatedResponse.User, vmcp: shared.Name, instance: agentInstances[delegatedOwner]},
	} {
		handoff, err := compositeHandoffToken(ctx, tokens, captured.caller, "https://public.example/mcp-connect/"+captured.vmcp, captured.instance, captured.vmcp, time.Now())
		require.NoError(t, err, name)
		for _, target := range []string{first.URL + "/mcp-connect/" + captured.vmcp, second.URL + "/mcp-connect-composite/" + captured.instance} {
			replay, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(initialize))
			require.NoError(t, err)
			replay.Header.Set("Authorization", "Bearer "+handoff)
			replay.Header.Set("Content-Type", "application/json")
			replay.Header.Set("Accept", "application/json, text/event-stream")
			response, err := http.DefaultClient.Do(replay)
			require.NoError(t, err)
			_ = response.Body.Close()
			require.Equal(t, http.StatusUnauthorized, response.StatusCode, "%s handoff token at %s", name, target)
		}
	}
	// A valid composite loopback token sent through the tunnel, as a peer that captured one could, is not a handoff.
	loopback, err := compositeLoopbackToken(ctx, tokens, caller, base+"/mcp-connect-composite/"+instance.Name, instance.Name, nil, resource.Name, time.Now())
	require.NoError(t, err)
	relayed := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp-connect/"+resource.Name, strings.NewReader(initialize))
	relayed.Header.Set("Content-Type", "application/json")
	relayed.Header.Set("Accept", "application/json, text/event-stream")
	relayedResponse := httptest.NewRecorder()
	_, err = first.tunnel.ForwardPublicComposite(relayedResponse, relayed, key, instance.Name, loopback)
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, relayedResponse.Code, relayedResponse.Body.String())
	// An owner that goes away after it read a call may have run it: the client learns that on the call's id, not as a
	// 503 it would retry, and ingress leaves the audit to the owner.
	func() {
		first.interrupt.Store(true)
		second.interrupt.Store(true)
		defer first.interrupt.Store(false)
		defer second.interrupt.Store(false)
		first.collector.mu.Lock()
		audited := len(first.collector.entries)
		first.collector.mu.Unlock()
		call := browserRequest(http.MethodPost, "/mcp-connect/"+resource.Name,
			`{"jsonrpc":"2.0","id":"interrupted","method":"tools/call","params":{"name":"write_record","arguments":{}}}`,
			map[string]string{"X-API-Key": apiKey, "Content-Type": "application/json", "Accept": "application/json, text/event-stream"})
		body := readBody(t, call.Body)
		require.Equal(t, http.StatusOK, call.StatusCode, body)
		require.JSONEq(t, `{"jsonrpc":"2.0","id":"interrupted","error":{"code":-32603,"message":"the vMCP owner became unavailable; the call may have run"}}`, body)
		require.Equal(t, int32(1), first.interrupted.Load()+second.interrupted.Load())
		first.collector.mu.Lock()
		defer first.collector.mu.Unlock()
		require.Len(t, first.collector.entries, audited, "ingress must not audit a call the owner may have audited")
	}()

	// Leave the peer exchange registered while making its owner HTTP listener unreachable.
	require.NoError(t, second.Listener.Close())
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	require.True(t, first.tunnel.HasCompositeSession(key))
	failure := browserRequest(http.MethodGet, "/mcp-connect/"+resource.Name, "", map[string]string{
		"Origin": "https://public.example", "Sec-Fetch-Site": "same-origin", "Cookie": auth.ObotAccessTokenCookie + "=fixture",
	})
	require.Equal(t, http.StatusServiceUnavailable, failure.StatusCode)
	// Ingress charges quota for a request the owner never received.
	require.Equal(t, []string{strconv.Itoa(first.rateLimit)}, failure.Header.Values("X-RateLimit-Limit"))
	require.Equal(t, []string{"refreshed=session; Path=/"}, failure.Header.Values("Set-Cookie"))

	// A configured provider the license doesn't cover refuses connects at ingress, before any handoff or write.
	require.NoError(t, storage.Create(ctx, &v1.AuthProvider{
		Name: "unlicensed", Namespace: system.DefaultNamespace,
		Spec: v1.AuthProviderSpec{AuthProviderManifest: types.AuthProviderManifest{
			CommonProviderMetadata: types.CommonProviderMetadata{RequiredEntitlements: []string{"unlicensed-feature"}},
		}},
		Status: v1.AuthProviderStatus{Configured: true},
	}))
	refused := browserRequest(http.MethodPost, "/mcp-connect/"+resource.Name, initialize, map[string]string{"X-API-Key": apiKey})
	require.Equal(t, http.StatusPaymentRequired, refused.StatusCode)
	require.Equal(t, []string{"refreshed=session; Path=/"}, refused.Header.Values("Set-Cookie"))
	newUser := browserRequest(http.MethodPost, "/mcp-connect/"+resource.Name, initialize, map[string]string{
		"Authorization": "Bearer other-user",
	})
	require.Equal(t, http.StatusPaymentRequired, newUser.StatusCode)
	created, err = vmcpaccess.FindInstance(ctx, storage, resource.Namespace, resource.Name, "99")
	require.NoError(t, err)
	require.Nil(t, created)

	first.collector.mu.Lock()
	defer first.collector.mu.Unlock()
	last := first.collector.entries[len(first.collector.entries)-1]
	require.Equal(t, "transport/error", last.CallType)
	require.Equal(t, http.StatusServiceUnavailable, last.ResponseStatus)
	require.Empty(t, last.CallIdentifier)
	require.Equal(t, userID, last.Subject)
}
