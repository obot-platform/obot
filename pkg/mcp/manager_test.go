package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestEffectiveKubernetesResourceMaximums(t *testing.T) {
	maximum := resource.MustParse("500m")
	storageClient := fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithObjects(&v1.K8sSettings{
			Name:      system.K8sSettingsName,
			Namespace: system.DefaultNamespace,
			Spec:      v1.K8sSettingsSpec{MaxCPURequest: &maximum},
		}).
		Build()

	t.Run("Kubernetes backend uses persisted maximum", func(t *testing.T) {
		manager := &SessionManager{runtimeBackend: RuntimeBackendKubernetes}
		got, err := manager.EffectiveKubernetesResourceMaximums(t.Context(), storageClient)
		require.NoError(t, err)
		require.NotNil(t, got.CPURequest)
		require.Zero(t, got.CPURequest.Cmp(maximum))
	})

	t.Run("runtime ignores startup maximum", func(t *testing.T) {
		startupMaximum := resource.MustParse("100m")
		manager := &SessionManager{
			runtimeBackend:   RuntimeBackendKubernetes,
			resourceMaximums: ResourceMaximums{CPURequest: &startupMaximum},
		}
		got, err := manager.EffectiveKubernetesResourceMaximums(t.Context(), storageClient)
		require.NoError(t, err)
		require.NotNil(t, got.CPURequest)
		require.Zero(t, got.CPURequest.Cmp(maximum))
	})

	t.Run("startup uses strictest persisted and configured maximum", func(t *testing.T) {
		startupMaximum := resource.MustParse("100m")
		manager := &SessionManager{
			runtimeBackend:   RuntimeBackendKubernetes,
			resourceMaximums: ResourceMaximums{CPURequest: &startupMaximum},
		}
		got, err := manager.StartupKubernetesResourceMaximums(t.Context(), storageClient)
		require.NoError(t, err)
		require.NotNil(t, got.CPURequest)
		require.Zero(t, got.CPURequest.Cmp(startupMaximum))
	})

	t.Run("startup uses configured maximum before settings exist", func(t *testing.T) {
		startupMaximum := resource.MustParse("100m")
		manager := &SessionManager{
			runtimeBackend:   RuntimeBackendKubernetes,
			resourceMaximums: ResourceMaximums{CPURequest: &startupMaximum},
		}
		emptyStorageClient := fake.NewClientBuilder().WithScheme(storagescheme.Scheme).Build()
		got, err := manager.StartupKubernetesResourceMaximums(t.Context(), emptyStorageClient)
		require.NoError(t, err)
		require.NotNil(t, got.CPURequest)
		require.Zero(t, got.CPURequest.Cmp(startupMaximum))
	})

	t.Run("non-Kubernetes backend ignores persisted maximum", func(t *testing.T) {
		manager := &SessionManager{runtimeBackend: runtimeBackendDocker}
		got, err := manager.EffectiveKubernetesResourceMaximums(t.Context(), nil)
		require.NoError(t, err)
		require.True(t, got.Empty())
	})
}

func TestHTTPClientForServer(t *testing.T) {
	const timeout = 3 * time.Second
	backend := &kubernetesBackend{
		httpListenPort:   8080,
		mcpNamespace:     "obot-mcp",
		mcpClusterDomain: "cluster.local",
		serviceFQDN:      "obot.obot-system.svc.cluster.local",
	}

	t.Run("Kubernetes service URL dial retries", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		server.Close() // Refuse connections so retrying clients reach the request deadline.
		serverURL, err := url.Parse(server.URL)
		require.NoError(t, err)
		localBackend := &kubernetesBackend{
			mcpNamespace:     backend.mcpNamespace,
			mcpClusterDomain: backend.mcpClusterDomain,
			serviceFQDN:      serverURL.Host,
		}

		for _, tt := range []struct {
			name      string
			url       string
			wantRetry bool
		}{
			{
				name:      "service URL",
				url:       "http://test-server.obot-mcp.svc.cluster.local",
				wantRetry: true,
			},
			{
				name:      "service URL with path",
				url:       "http://test-server.obot-mcp.svc.cluster.local/mcp",
				wantRetry: true,
			},
			{
				name: "remote URL",
				url:  "https://example.com/mcp",
			},
			{
				name: "remote URL sharing service prefix",
				url:  "http://test-server.obot-mcp.svc.cluster.local.example.com/mcp",
			},
		} {
			t.Run(tt.name, func(t *testing.T) {
				client, err := (&SessionManager{backend: localBackend}).HTTPClientForServer(ServerConfig{
					MCPServerName: "test-server",
					URL:           tt.url,
				}, HTTPClientOptions{})
				require.NoError(t, err)
				ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
				defer cancel()
				// Exercise the configured client against a local closed port without cluster DNS.
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
				require.NoError(t, err)
				resp, err := client.Do(req)
				if resp != nil {
					resp.Body.Close()
				}
				if tt.wantRetry {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				} else {
					require.ErrorIs(t, err, syscall.ECONNREFUSED)
					require.NotErrorIs(t, err, context.DeadlineExceeded)
				}
			})
		}
	})

	t.Run("direct server", func(t *testing.T) {
		httpClient, err := (&SessionManager{backend: backend}).HTTPClientForServer(ServerConfig{}, HTTPClientOptions{Timeout: timeout})
		if err != nil {
			t.Fatal(err)
		}
		if httpClient.Timeout != timeout {
			t.Fatalf("client timeout = %v, want %v", httpClient.Timeout, timeout)
		}
		if httpClient.Transport == nil {
			t.Fatal("direct client uses the default transport")
		}
	})

	t.Run("direct server options", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-MCP-Test") != "injected" {
				t.Errorf("injected header = %q, want injected", req.Header.Get("X-MCP-Test"))
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()
		serverURL, err := url.Parse(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		httpClient, err := (&SessionManager{backend: &kubernetesBackend{serviceFQDN: serverURL.Host}}).HTTPClientForServer(
			ServerConfig{Headers: []string{"X-MCP-Test=injected"}},
			HTTPClientOptions{Timeout: timeout},
		)
		if err != nil {
			t.Fatal(err)
		}

		response, err := httpClient.Get(server.URL)
		if err != nil {
			t.Fatalf("allow-listed direct request failed: %v", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			t.Fatalf("response status = %d, want %d", response.StatusCode, http.StatusNoContent)
		}
	})

	t.Run("direct server uses Kubernetes backend allow list", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()

		serverURL, err := url.Parse(server.URL)
		if err != nil {
			t.Fatal(err)
		}

		httpClient, err := (&SessionManager{
			backend: &kubernetesBackend{
				serviceFQDN: serverURL.Host,
			},
		}).HTTPClientForServer(ServerConfig{}, HTTPClientOptions{Timeout: timeout})
		if err != nil {
			t.Fatal(err)
		}

		response, err := httpClient.Get(server.URL)
		if err != nil {
			t.Fatalf("request to backend-allowlisted server failed: %v", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			t.Fatalf("response status = %d, want %d", response.StatusCode, http.StatusNoContent)
		}
	})

	t.Run("tunnel manager required", func(t *testing.T) {
		_, err := (&SessionManager{}).HTTPClientForServer(ServerConfig{TunnelName: "office"}, HTTPClientOptions{Timeout: timeout, DirectConnect: true})
		if err == nil {
			t.Fatal("tunneled server without tunnel manager returned no error")
		}
	})

	t.Run("tunneled server", func(t *testing.T) {
		tunnelManager, err := tunnel.NewManager(t.Context(), "http://127.0.0.1:8080", fake.NewClientBuilder().Build(), tunnel.PeerConfig{})
		if err != nil {
			t.Fatal(err)
		}
		defer tunnelManager.Close()

		httpClient, err := (&SessionManager{tunnelManager: tunnelManager}).HTTPClientForServer(
			ServerConfig{TunnelName: "office"},
			HTTPClientOptions{Timeout: timeout, DirectConnect: true},
		)
		if err != nil {
			t.Fatal(err)
		}
		if httpClient.Timeout != timeout {
			t.Fatalf("client timeout = %v, want %v", httpClient.Timeout, timeout)
		}
		if httpClient.Transport == nil {
			t.Fatal("tunneled client uses the default transport")
		}
	})

	t.Run("invalid tunnel name", func(t *testing.T) {
		tunnelManager, err := tunnel.NewManager(t.Context(), "http://127.0.0.1:8080", fake.NewClientBuilder().Build(), tunnel.PeerConfig{})
		if err != nil {
			t.Fatal(err)
		}
		defer tunnelManager.Close()

		_, err = (&SessionManager{tunnelManager: tunnelManager}).HTTPClientForServer(
			ServerConfig{TunnelName: "Office"},
			HTTPClientOptions{Timeout: timeout, DirectConnect: true},
		)
		if err == nil {
			t.Fatal("invalid tunnel name returned no error")
		}
	})
}

// TestServerIDIgnoresAnUnsetOAuthRouteRevision checks that the route revision only enters the server ID once a route has
// changed: a server that never had one keeps the ID, and so the deployment, it had before the field existed.
func TestServerIDIgnoresAnUnsetOAuthRouteRevision(t *testing.T) {
	server := ServerConfig{Runtime: types.RuntimeRemote, URL: "https://example.com/mcp"}

	encoded, err := json.Marshal(server)
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(encoded)), "oauthrouterevision")

	versioned := server
	versioned.OAuthRouteRevision = "route-one"
	require.NotEqual(t, serverID(server), serverID(versioned))
}
