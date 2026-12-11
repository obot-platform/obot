package mcpgateway

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/rest"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestVMCPInitializationReportsDisconnectedTunnel checks that initializing a vMCP whose component uses a disconnected
// tunnel fails with the tunnel's own message instead of the composite's generic "frontend identity unavailable".
func TestVMCPInitializationReportsDisconnectedTunnel(t *testing.T) {
	const (
		userID      = "42"
		vmcpName    = "vmcp1tunnel"
		instanceID  = "vmcpi1tunnel"
		serverName  = "ms1tunnel"
		componentID = "component"
		tunnelName  = "mt1tunnel"
	)
	_, credential, err := tunnel.NewCredential()
	require.NoError(t, err)
	credentialID, err := tunnel.CredentialID(credential)
	require.NoError(t, err)

	vmcp := &v1.VMCP{
		Name:      vmcpName,
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			UserID: userID,
			Manifest: types.VMCPManifest{
				Components: []types.VMCPComponent{{ID: componentID, Name: "DeepWiki", ForceSingleUser: true}},
			},
		},
	}
	instance := &v1.VMCPInstance{
		Name:      instanceID,
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPInstanceSpec{
			UserID:   userID,
			Manifest: types.VMCPInstanceManifest{VMCPID: vmcpName},
		},
	}
	// Record the configuration check the VMCPInstance controller performs, so the gateway does not wait for it.
	enabled := vmcpconfig.EnabledComponents(&user.DefaultInfo{UID: userID}, *vmcp, vmcpconfig.ComponentsForInstance(*vmcp, *instance))
	instance.Status.ConfigurationCheckHash = vmcpconfig.ConfigurationCheckHash(enabled, "")
	server := &v1.MCPServer{
		Name:      serverName,
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerSpec{
			UserID:          userID,
			VMCPInstanceID:  instance.Name,
			VMCPComponentID: componentID,
			Manifest: types.MCPServerManifest{
				Runtime: types.RuntimeRemote,
				RemoteConfig: &types.RemoteRuntimeConfig{
					URL:        "https://deepwiki.example/mcp",
					TunnelName: tunnelName,
				},
			},
		},
	}
	// The tunnel is configured but no agent is connected to it.
	configuredTunnel := &v1.MCPTunnel{
		Name:      tunnelName,
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPTunnelSpec{
			Manifest:     types.MCPTunnelManifest{DisplayName: "test", AllowedURLs: []string{"deepwiki.example"}},
			Credential:   credential,
			CredentialID: credentialID,
		},
	}

	storage := &vmcpInitialEventsClient{WithWatch: fake.NewClientBuilder().
		WithScheme(scheme.Scheme).
		WithObjects(vmcp, instance, server, configuredTunnel).
		WithIndex(&v1.VMCP{}, "spec.legacySlug", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCP).Spec.LegacySlug} }).
		WithIndex(&v1.VMCPInstance{}, "spec.legacySlug", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.LegacySlug} }).
		WithIndex(&v1.VMCPInstance{}, "spec.userID", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.UserID} }).
		WithIndex(&v1.VMCPInstance{}, "spec.manifest.vmcpID", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.Manifest.VMCPID} }).
		WithIndex(&v1.MCPServer{}, "spec.vmcpID", func(obj kclient.Object) []string { return []string{obj.(*v1.MCPServer).Spec.VMCPID} }).
		WithIndex(&v1.MCPServer{}, "spec.vmcpInstanceID", func(obj kclient.Object) []string { return []string{obj.(*v1.MCPServer).Spec.VMCPInstanceID} }).
		WithIndex(&v1.MCPServerInstance{}, "spec.vmcpInstanceID", func(obj kclient.Object) []string { return []string{obj.(*v1.MCPServerInstance).Spec.VMCPInstanceID} }).
		Build()}
	gateway := newLocalAgentAuditLogTestGatewayClient(t)

	// The component gateway and tunnel bridge share the gateway listener the session manager names in component URLs.
	var (
		handler       *Handler
		tunnelManager *tunnel.Manager
	)
	componentGateway := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/tunnel/bridge/") {
			tunnelManager.ServeBridge(w, r)
			return
		}
		id, ok := strings.CutPrefix(r.URL.Path, "/mcp-connect/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		r.SetPathValue("mcp_id", id)
		if err := handler.Proxy(api.Context{
			Request:        r,
			ResponseWriter: w,
			Storage:        storage,
			GatewayClient:  gateway,
			APIBaseURL:     "https://obot.example/api",
			User:           tunnelTestCaller(id, userID),
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	componentGateway.Start()
	t.Cleanup(componentGateway.Close)
	gatewayURL, err := url.Parse(componentGateway.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(gatewayURL.Port())
	require.NoError(t, err)

	tunnelManager, err = tunnel.NewManager(t.Context(), fmt.Sprintf("http://127.0.0.1:%d", port), storage, tunnel.PeerConfig{})
	require.NoError(t, err)
	t.Cleanup(tunnelManager.Close)

	cluster := newRemoteServerCluster()
	manager, err := mcp.NewSessionManager(t.Context(), false, false, mcp.NewGlobalTokenStore(gateway), nil, "https://obot.example", port,
		mcp.Options{MCPRuntimeBackend: mcp.RuntimeBackendKubernetes, MCPNamespace: "mcp"}, nil,
		&rest.Config{Host: "http://kubernetes.invalid"}, cluster, cluster, storage, gateway, system.DefaultNamespace, tunnelManager, nil, nil)
	require.NoError(t, err)
	handler, err = NewHandler(t.Context(), manager, mcp.NewGlobalTokenStore(gateway), nil, nil, "https://obot.example", filepath.Join(t.TempDir(), "catalog.db"), "", tunnelManager, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = handler.Close() })

	request := httptest.NewRequest(http.MethodPost, "https://obot.example/mcp-connect-composite/"+instanceID,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
	request.SetPathValue("mcp_id", instanceID)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	recorder := httptest.NewRecorder()

	err = handler.serve(api.Context{
		Request:        request,
		ResponseWriter: recorder,
		Storage:        storage,
		GatewayClient:  gateway,
		APIBaseURL:     "https://obot.example/api",
		User:           tunnelTestCaller(instanceID, userID),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), fmt.Sprintf("tunnel %q is not connected", tunnelName))
	require.NotContains(t, recorder.Body.String(), "frontend identity unavailable")
}

func tunnelTestCaller(mcpID, userID string) *user.DefaultInfo {
	return &user.DefaultInfo{
		Name:   "tunnel-test",
		UID:    userID,
		Groups: []string{types.GroupCompositeMCP, types.GroupMCP, types.GroupAuthenticated},
		Extra:  map[string][]string{"authorized_mcp_ids": {mcpID}},
	}
}
