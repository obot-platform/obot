package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	dockerclient "github.com/moby/moby/client"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/safehttp"
	"github.com/obot-platform/obot/pkg/utils"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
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
			name:         "internal destination with a hosted container Host",
			backend:      &dockerBackend{},
			config:       ServerConfig{Internal: true, URL: server.URL, HostHeader: "localhost:8000"},
			wantDescribe: "the Host sent to a hosted container never changes the address policy",
		},
		{
			name:         "remote destination with a hosted container Host",
			backend:      &dockerBackend{},
			config:       ServerConfig{URL: server.URL, HostHeader: "localhost:8000"},
			wantBlocked:  true,
			wantDescribe: "the Host sent to a hosted container never relaxes the address policy",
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
	internal.HostHeader = "localhost:8000"

	require.Equal(t, serverID(server), serverID(internal))
	require.Equal(t, utils.Digest(server), utils.Digest(internal))
}

// echoHostServer answers every request with the Host it received.
func echoHostServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Host)
	}))
	t.Cleanup(server.Close)
	return server
}

func receivedHost(t *testing.T, client *http.Client, rawURL string) string {
	t.Helper()
	resp, err := client.Get(rawURL)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(body)
}

func TestHTTPClientForServerSendsHostedContainerHost(t *testing.T) {
	hosted, gateway := echoHostServer(t), echoHostServer(t)
	hostedURL, err := url.Parse(hosted.URL)
	require.NoError(t, err)
	sm := &SessionManager{backend: &dockerBackend{}}

	client, err := sm.HTTPClientForServer(ServerConfig{Internal: true, URL: hosted.URL + "/mcp", HostHeader: "localhost:8000"}, HTTPClientOptions{})
	require.NoError(t, err)
	require.Equal(t, "localhost:8000", receivedHost(t, client, hosted.URL+"/mcp"), "requests to the hosted container")
	require.Equal(t, strings.TrimPrefix(gateway.URL, "http://"), receivedHost(t, client, gateway.URL), "requests to Obot's own gateway keep their Host")

	// The gateway proxies through the client's transport after setting the upstream's Host, as rewriteProxyRequest does.
	proxy := httptest.NewServer(&httputil.ReverseProxy{
		Transport: client.Transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(hostedURL)
			r.Out.Host = hostedURL.Host
		},
	})
	defer proxy.Close()
	require.Equal(t, "localhost:8000", receivedHost(t, http.DefaultClient, proxy.URL+"/mcp"), "proxied requests to the hosted container")

	client, err = sm.HTTPClientForServer(ServerConfig{Internal: true, URL: hosted.URL + "/mcp"}, HTTPClientOptions{})
	require.NoError(t, err)
	require.Equal(t, hostedURL.Host, receivedHost(t, client, hosted.URL+"/mcp"), "a server that accepted the dialed Host keeps it")
}

// TestBackendsCarryReadinessHost checks that the Host a hosted container answered readiness to reaches the connection
// each backend returns, and stays with it while the deployment is unchanged.
func TestBackendsCarryReadinessHost(t *testing.T) {
	t.Run("Docker", func(t *testing.T) {
		tests := []struct {
			name string
			// running is a container already running; otherwise Obot creates and starts it.
			running           bool
			acceptsDialedHost bool
		}{
			{
				name:    "running container rejecting the dialed Host gets its loopback Host",
				running: true,
			},
			{
				name:    "new container rejecting the dialed Host gets its loopback Host",
				running: false,
			},
			{
				name:              "running container accepting the dialed Host keeps it",
				running:           true,
				acceptsDialedHost: true,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				// Obot dials the container at 127.0.0.1:<port>; its loopback Host is localhost:<port>.
				hosted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if !tt.acceptsDialedHost && !strings.HasPrefix(r.Host, "localhost:") {
						http.Error(w, "forbidden: host not allowed", http.StatusForbidden)
						return
					}
					w.WriteHeader(http.StatusOK)
				}))
				defer hosted.Close()
				port := hosted.Listener.Addr().(*net.TCPAddr).Port

				server := ServerConfig{Runtime: types.RuntimeContainerized, MCPServerName: "hosted", ContainerImage: "example.com/mcp:latest", ContainerPort: port}
				summary := container.Summary{
					ID:     "hosted-id",
					Names:  []string{"/hosted"},
					State:  container.StateRunning,
					Labels: map[string]string{"mcp.config.hash": serverID(server), "mcp.file.env.keys.hash": fileEnvKeysHash(nil)},
					NetworkSettings: &container.NetworkSettingsSummary{Networks: map[string]*network.EndpointSettings{
						"mcp": {IPAddress: "127.0.0.1"},
					}},
				}
				var exists atomic.Bool
				exists.Store(tt.running)
				api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch path := strings.TrimPrefix(r.URL.Path, "/v1.44"); {
					case r.Method == http.MethodGet && path == "/containers/json":
						list := []container.Summary{}
						if exists.Load() {
							list = append(list, summary)
						}
						_ = json.NewEncoder(w).Encode(list)
					case r.Method == http.MethodGet && path == "/containers/hosted-id/json":
						_, _ = io.WriteString(w, `{"Id":"hosted-id","State":{"Status":"running","Running":true}}`)
					case !tt.running && r.Method == http.MethodPost && path == "/images/create":
						_, _ = io.WriteString(w, `{"status":"pulled"}`)
					case !tt.running && r.Method == http.MethodPost && path == "/containers/create":
						exists.Store(true)
						w.WriteHeader(http.StatusCreated)
						_, _ = io.WriteString(w, `{"Id":"hosted-id"}`)
					case !tt.running && r.Method == http.MethodPost && path == "/containers/hosted-id/start":
						w.WriteHeader(http.StatusNoContent)
					default:
						t.Errorf("unexpected Docker request: %s %s", r.Method, r.URL)
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				defer api.Close()
				cli, err := dockerclient.NewClientWithOpts(dockerclient.WithHost(api.URL), dockerclient.WithVersion("1.44"))
				require.NoError(t, err)
				defer cli.Close()
				d := &dockerBackend{client: cli, containerEnv: true, network: "mcp", syncedFilesHash: map[string]string{}}

				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				connection, err := d.ensureDeployment(ctx, server, "deployment", true)
				require.NoError(t, err)

				var want string
				if !tt.acceptsDialedHost {
					want = net.JoinHostPort("localhost", strconv.Itoa(port))
				}
				require.Equal(t, want, connection.HostHeader, "the connection Docker returns carries the readiness Host")
			})
		}
	})

	server := ServerConfig{Runtime: types.RuntimeContainerized, MCPServerName: "hosted", ContainerPort: 8080, StartupTimeout: 2 * time.Second}
	rolledOut := []kclient.Object{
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
	}

	t.Run("Kubernetes readiness", func(t *testing.T) {
		var probes atomic.Int64
		service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			probes.Add(1)
			if r.Host != "localhost:8080" {
				http.Error(w, "forbidden: host not allowed", http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer service.Close()
		k, _, _ := pruneTestBackend(t, rolledOut...)
		// Readiness runs until its context ends, as ensureDeployment bounds it by the startup timeout.
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		podName, hostHeader, err := k.updatedMCPPodName(ctx, service.URL, server.MCPServerName, server, "", "")
		require.NoError(t, err)
		require.Equal(t, "running-pod", podName)
		require.Equal(t, "localhost:8080", hostHeader, "a new pod gets the Host it answered readiness to")

		probes.Store(0)
		podName, hostHeader, err = k.updatedMCPPodName(ctx, service.URL, server.MCPServerName, server, "running-pod", "localhost:8080")
		require.NoError(t, err)
		require.Equal(t, "running-pod", podName)
		require.Equal(t, "localhost:8080", hostHeader, "an unchanged pod keeps its Host")
		require.Zero(t, probes.Load(), "an unchanged pod is not probed again")
	})

	t.Run("Kubernetes cache", func(t *testing.T) {
		for _, cachedHost := range []string{"localhost:8080", ""} {
			k, _, _ := pruneTestBackend(t, rolledOut...)
			k.setDeploymentCache(server.MCPServerName, kubernetesDeploymentCacheEntry{
				hash:       serverID(server) + utils.Digest(server.Files),
				podName:    "running-pod",
				hostHeader: cachedHost,
			})
			for range 2 {
				connection, err := k.ensureServerDeployment(t.Context(), server)
				require.NoError(t, err)
				require.Equal(t, cachedHost, connection.HostHeader, "the connection carries the cached Host")
				require.Equal(t, cachedHost, k.getDeploymentCache(server.MCPServerName).hostHeader, "the cache keeps the Host")
			}
		}
	})
}

func TestBackendsMarkHostedEndpointsInternal(t *testing.T) {
	hosted, err := (&dockerBackend{}).buildServerConfig(ServerConfig{MCPServerName: "hosted", HostHeader: "localhost:8080"}, &container.Summary{
		ID: "container",
		Ports: []container.Port{{
			PrivatePort: 8080,
			PublicPort:  32768,
		}},
	}, 8080, false)
	require.NoError(t, err)
	require.True(t, hosted.Internal, "Docker hosted endpoint")
	require.Equal(t, "localhost:8080", hosted.HostHeader, "Docker carries the readiness Host to the connection")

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
