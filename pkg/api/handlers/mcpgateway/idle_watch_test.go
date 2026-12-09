package mcpgateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/storage"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestWatchesNeverWakeIdleServers checks that the streams the composite keeps open to watch its components neither
// start a hosted server that idle shutdown stopped nor count as activity that keeps one running. A real request is
// what starts it; remote servers, which have nothing to start, are watched as before.
func TestWatchesNeverWakeIdleServers(t *testing.T) {
	tests := []struct {
		name        string
		runtime     types.Runtime
		idle        *bool
		listen      bool
		watchHeader bool
		wantStatus  int
	}{
		{
			name:       "listen stream to an idle hosted server",
			runtime:    types.RuntimeContainerized,
			idle:       new(true),
			listen:     true,
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:        "watch session of an idle hosted server",
			runtime:     types.RuntimeContainerized,
			idle:        new(true),
			watchHeader: true,
			wantStatus:  http.StatusServiceUnavailable,
		},
		{
			// Idle shutdown marks the server before stopping it, and the watch reconnects as the stop breaks it.
			name:        "watch session of a hosted server idle shutdown is stopping",
			runtime:     types.RuntimeContainerized,
			idle:        new(false),
			watchHeader: true,
			wantStatus:  http.StatusServiceUnavailable,
		},
		{
			name:       "listen stream to an idle remote server",
			runtime:    types.RuntimeRemote,
			idle:       new(true),
			listen:     true,
			wantStatus: http.StatusOK,
		},
		{
			name:        "watch session of a running remote server",
			runtime:     types.RuntimeRemote,
			watchHeader: true,
			wantStatus:  http.StatusOK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				lock         sync.Mutex
				watchHeaders []string
			)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					return
				}
				lock.Lock()
				watchHeaders = append(watchHeaders, r.Header.Get(compositeWatchHeader))
				lock.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
			}))
			defer upstream.Close()

			manifest := types.MCPServerManifest{Name: "one", Runtime: tt.runtime}
			if tt.runtime == types.RuntimeRemote {
				manifest.RemoteConfig = &types.RemoteRuntimeConfig{URL: upstream.URL}
			} else {
				manifest.ContainerizedConfig = &types.ContainerizedRuntimeConfig{Image: "example/one", Port: 8080, Path: "/mcp"}
			}
			lastRequest := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
			vmcp := &v1.VMCP{Name: "vmcp1idle", Namespace: system.DefaultNamespace, Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
				Components: []types.VMCPComponent{{ID: "one", Name: "one"}},
				Profiles: []types.VMCPProfile{
					{ID: "vp1seven", Subjects: []types.Subject{{Type: types.SubjectTypeAgent, ID: "7"}}, Permissions: types.VMCPProfilePermissions{AllowAllComponents: true}},
				},
			}}}
			server := &v1.MCPServer{
				Name:      "ms1idle",
				Namespace: system.DefaultNamespace,
				Spec:      v1.MCPServerSpec{VMCPID: vmcp.Name, VMCPComponentID: "one", Manifest: manifest},
				Status:    v1.MCPServerStatus{Idle: tt.idle, LastRequestTime: lastRequest},
			}
			instance := &v1.VMCPInstance{Name: "vmcpi1idle7", Namespace: system.DefaultNamespace, Spec: v1.VMCPInstanceSpec{UserID: "agent:7", Manifest: types.VMCPInstanceManifest{VMCPID: vmcp.Name}}}
			connection := &v1.MCPServerInstance{Name: "msi1idle7", Namespace: system.DefaultNamespace, Spec: v1.MCPServerInstanceSpec{
				UserID:          "agent:7",
				VMCPInstanceID:  instance.Name,
				VMCPComponentID: "one",
				MCPServerName:   server.Name,
			}}
			storageClient := storage.Client(fake.NewClientBuilder().
				WithScheme(storagescheme.Scheme).
				WithStatusSubresource(&v1.MCPClientSession{}, &v1.MCPServer{}).
				WithObjects(vmcp, server, instance, connection).
				Build())
			gateway, _ := newHeadlessTestGatewayClient(t)
			manager := newHeadlessTestManager(t, gateway, storageClient, newRemoteServerCluster(), nil)
			handler := &Handler{ctx: t.Context(), mcpSessionManager: manager, globalTokenStore: mcp.NewGlobalTokenStore(gateway), auditLogCollector: new(recordingProxyAuditCollector)}

			method := "tools/list"
			if tt.listen {
				method = "subscriptions/listen"
			}
			request := httptest.NewRequest(http.MethodPost, "http://localhost:8080/mcp-connect/"+connection.Name, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":{}}`))
			request.SetPathValue("mcp_id", connection.Name)
			request.Header.Set("Content-Type", "application/json")
			if tt.listen {
				request.Header.Set("Mcp-Method", method)
			}
			if tt.watchHeader {
				request.Header.Set(compositeWatchHeader, "true")
			}
			recorder := httptest.NewRecorder()
			require.NoError(t, handler.Proxy(api.Context{
				Request:        request,
				ResponseWriter: recorder,
				Storage:        storageClient,
				GatewayClient:  gateway,
				APIBaseURL:     "https://obot.example/api",
				// The composite's own connection to the component, which alone may mark its requests as watching.
				User: gatewayclient.AgentUserInfo(&gatewaytypes.Agent{ID: 7}, []string{types.GroupMCP, types.GroupCompositeMCP, types.GroupAuthenticated}, map[string][]string{
					"oauth_connection_id": {instance.Name},
					"authorized_mcp_ids":  {connection.Name},
				}),
			}))

			require.Equal(t, tt.wantStatus, recorder.Code, recorder.Body.String())
			var stored v1.MCPServer
			require.NoError(t, storageClient.Get(t.Context(), kclient.ObjectKeyFromObject(server), &stored))
			require.True(t, stored.Status.LastRequestTime.Equal(&lastRequest), "a watch counted as activity: last request %s", stored.Status.LastRequestTime)
			lock.Lock()
			defer lock.Unlock()
			require.Equal(t, tt.wantStatus == http.StatusOK, len(watchHeaders) > 0, "the upstream was reached %d times", len(watchHeaders))
			for _, header := range watchHeaders {
				require.Empty(t, header, "the watch mark reached the upstream")
			}
		})
	}
}
