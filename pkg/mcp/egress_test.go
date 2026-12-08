package mcp

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/safehttp"
	"github.com/obot-platform/obot/pkg/utils"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// loopbackServer returns a server on a loopback address that counts the connections it accepts.
func loopbackServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()

	conns := new(atomic.Int64)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	return server, conns
}

func TestHTTPClientForServerChoosesPolicyByDestination(t *testing.T) {
	server, _ := loopbackServer(t)
	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)

	tests := []struct {
		name         string
		backend      backend
		global       RemoteMCPURLValidationConfig
		config       ServerConfig
		wantBlocked  bool
		wantDescribe string
	}{
		{
			name:         "remote destination on a Kubernetes allow-listed host",
			backend:      &kubernetesBackend{serviceFQDN: serverURL.Host},
			config:       ServerConfig{},
			wantBlocked:  true,
			wantDescribe: "the backend's allow list applies only to internal destinations",
		},
		{
			name:         "internal destination on a Kubernetes allow-listed host",
			backend:      &kubernetesBackend{serviceFQDN: serverURL.Host},
			config:       ServerConfig{Internal: true},
			wantDescribe: "hosted endpoints and Obot's own URLs use the backend's allow list",
		},
		{
			name:         "remote destination with Docker relaxing localhost",
			backend:      &dockerBackend{},
			config:       ServerConfig{},
			wantBlocked:  true,
			wantDescribe: "Docker's backend-wide relaxation applies only to internal destinations",
		},
		{
			name:         "internal destination with Docker relaxing localhost",
			backend:      &dockerBackend{},
			config:       ServerConfig{Internal: true},
			wantDescribe: "Docker reaches its containers on localhost",
		},
		{
			name:         "remote destination the global policy allows",
			backend:      &dockerBackend{},
			global:       RemoteMCPURLValidationConfig{AllowLocalhostMCP: true},
			config:       ServerConfig{},
			wantDescribe: "the remote policy is the administrator's global policy",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sm := &SessionManager{backend: tt.backend, remoteURLValidationConfig: tt.global}
			client, err := sm.HTTPClientForServer(tt.config, HTTPClientOptions{})
			require.NoError(t, err)

			resp, err := client.Get(server.URL)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if tt.wantBlocked {
				_, blocked := errors.AsType[*safehttp.BlockedAddressError](err)
				require.True(t, blocked, "%s: error = %v, want a *safehttp.BlockedAddressError", tt.wantDescribe, err)
				return
			}
			require.NoError(t, err, tt.wantDescribe)
		})
	}
}

func TestHTTPClientForServerSharesConnections(t *testing.T) {
	server, conns := loopbackServer(t)
	sm := &SessionManager{backend: &dockerBackend{}}

	for i := range 5 {
		// A new client per request, as the gateway makes one, with headers that differ per request.
		client, err := sm.HTTPClientForServer(ServerConfig{
			Internal: true,
			Headers:  []string{"X-Request=" + string(rune('a'+i))},
		}, HTTPClientOptions{})
		require.NoError(t, err)

		resp, err := client.Get(server.URL)
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	require.Equal(t, int64(1), conns.Load(), "requests through clients for the same policy share one connection")
}

func TestInternalDoesNotChangeServerIdentity(t *testing.T) {
	server := ServerConfig{
		Runtime:       types.RuntimeContainerized,
		MCPServerName: "hosted",
		URL:           "http://hosted.obot-mcp.svc.cluster.local/mcp",
	}
	internal := server
	internal.Internal = true

	require.Equal(t, serverID(server), serverID(internal))
	require.Equal(t, utils.Digest(server), utils.Digest(internal))
}

func TestBackendsMarkHostedEndpointsInternal(t *testing.T) {
	hosted, err := (&dockerBackend{}).buildServerConfig(ServerConfig{MCPServerName: "hosted"}, &container.Summary{
		ID: "container",
		Ports: []container.Port{{
			PrivatePort: 8080,
			PublicPort:  32768,
		}},
	}, 8080, false)
	require.NoError(t, err)
	require.True(t, hosted.Internal, "Docker hosted endpoint")

	// A hosted Kubernetes server whose Deployment is already rolled out, so its connection comes from the cache.
	server := ServerConfig{Runtime: types.RuntimeContainerized, MCPServerName: "hosted", ContainerPort: 8080, StartupTimeout: time.Second}
	k, _, _ := pruneTestBackend(t,
		&appsv1.Deployment{
			Name:      server.MCPServerName,
			Namespace: "obot-mcp",
			Status:    appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
		},
		&corev1.Pod{
			Name:              "running-pod",
			Namespace:         "obot-mcp",
			CreationTimestamp: metav1.Now(),
			Labels:            map[string]string{"app": server.MCPServerName},
			Status:            corev1.PodStatus{Phase: corev1.PodRunning},
		},
	)
	k.setDeploymentCache(server.MCPServerName, kubernetesDeploymentCacheEntry{hash: serverID(server) + utils.Digest(server.Files), podName: "running-pod"})
	hosted, err = k.ensureServerDeployment(t.Context(), server)
	require.NoError(t, err)
	require.True(t, hosted.Internal, "Kubernetes hosted endpoint")

	k, _, _ = pruneTestBackend(t)
	remote, err := k.ensureServerDeployment(t.Context(), remoteServerConfig(types.RuntimeRemote, "scope"))
	require.NoError(t, err)
	require.False(t, remote.Internal, "Kubernetes remote server")
}

func TestLaunchServerForProxyLeavesRemoteURLPolicyToTheClient(t *testing.T) {
	k, _, _ := pruneTestBackend(t)
	sm := &SessionManager{backend: k}
	server := remoteServerConfig(types.RuntimeRemote, "scope")
	server.URL = "http://localhost:1/mcp"
	server.StartupTimeout = time.Minute

	_, err := sm.LaunchServer(t.Context(), server)
	require.ErrorContains(t, err, "must not be a localhost URL", "LaunchServer still validates for callers that don't connect")

	launched, err := sm.LaunchServerForProxy(t.Context(), server)
	require.NoError(t, err)
	require.False(t, launched.Internal)

	// The client the gateway proxies through refuses the same URL when it dials.
	client, err := sm.HTTPClientForServer(launched, HTTPClientOptions{})
	require.NoError(t, err)
	_, err = client.Get(launched.URL)
	_, blocked := errors.AsType[*safehttp.BlockedAddressError](err)
	require.True(t, blocked, "error = %v, want a *safehttp.BlockedAddressError", err)
}

// A session that isn't a direct connection goes to Obot's own gateway, whatever the server's URL, and must be marked
// internal. Docker's internal policy allows localhost and the default remote policy refuses it, so the session
// reaches the gateway on loopback only with the mark.
func TestLoadSessionMarksGatewayConnectionsInternal(t *testing.T) {
	mcpServer := gomcp.NewServer(&gomcp.Implementation{Name: "gateway"}, nil)
	gateway := httptest.NewServer(gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return mcpServer }, nil))
	defer gateway.Close()
	sm := &SessionManager{backend: &dockerBackend{}, baseURL: gateway.URL}
	t.Cleanup(sm.Close)

	// The token storage spares the test a token service; the session still goes through the gateway.
	_, err := sm.loadSession(t.Context(), ServerConfig{MCPServerName: "server", UserID: "7", URL: "https://example.com/mcp"}, "default",
		ClientOption{ClientName: "test", TokenStorage: &recordingTokenStorage{}})
	require.NoError(t, err)
}
