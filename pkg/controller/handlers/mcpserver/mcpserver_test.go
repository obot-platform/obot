package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/nah/pkg/untriggered"
	"github.com/obot-platform/obot/apiclient/types"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	storageservices "github.com/obot-platform/obot/pkg/storage/services"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	oauthRouteTestURL = "https://remote.example.com/mcp"
)

// writeBeforeUpdateClient runs before, once, just ahead of the first update, so that update conflicts the way it would
// after another writer's change.
type writeBeforeUpdateClient struct {
	kclient.WithWatch
	before func()
	done   bool
}

func newFakeClient(t *testing.T, objects ...kclient.Object) kclient.WithWatch {
	t.Helper()
	return newFakeClientWithLists(t, func(ctx context.Context, c kclient.WithWatch, list kclient.ObjectList, _ bool, opts ...kclient.ListOption) error {
		return c.List(ctx, list, opts...)
	}, objects...)
}

// newFakeClientWithLists builds a fake controller client whose lists go through list. Like the controller's client, it
// accepts nah's untriggered wrappers and tells list whether the read is uncached.
func newFakeClientWithLists(t *testing.T, list func(ctx context.Context, c kclient.WithWatch, list kclient.ObjectList, uncached bool, opts ...kclient.ListOption) error, objects ...kclient.Object) kclient.WithWatch {
	t.Helper()

	return fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithStatusSubresource(&v1.MCPServer{}).
		WithIndex(&v1.MCPNetworkPolicy{}, "spec.mcpServerName", func(obj kclient.Object) []string {
			policy := obj.(*v1.MCPNetworkPolicy)
			if policy.Spec.MCPServerName == "" {
				return nil
			}
			return []string{policy.Spec.MCPServerName}
		}).
		WithIndex(&v1.MCPServerInstance{}, "spec.mcpServerName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerInstance).Spec.MCPServerName}
		}).
		WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c kclient.WithWatch, key kclient.ObjectKey, obj kclient.Object, opts ...kclient.GetOption) error {
			return c.Get(ctx, key, untriggered.Unwrap(obj).(kclient.Object), opts...)
		}, List: func(ctx context.Context, c kclient.WithWatch, objects kclient.ObjectList, opts ...kclient.ListOption) error {
			if holder, ok := objects.(*untriggered.HolderList); ok {
				return list(ctx, c, holder.ObjectList, holder.IsUncached(), opts...)
			}
			return list(ctx, c, objects, false, opts...)
		}}).
		WithObjects(objects...).
		Build()
}

func newMCPServer(name string) *v1.MCPServer {
	return &v1.MCPServer{
		APIVersion: v1.SchemeGroupVersion.String(),
		Kind:       "MCPServer",
		Name:       name,
		Namespace:  "default",
	}
}

func newTestGatewayClient(t *testing.T) *gatewayclient.Client {
	t.Helper()
	storageServices, err := storageservices.New(storageservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	database, err := gatewaydb.New(storageServices.DB.DB, storageServices.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate())
	gatewayClient := gatewayclient.New(t.Context(), database, nil, nil, nil, time.Hour, 10, 90, 90, 90, true)
	t.Cleanup(func() { _ = gatewayClient.Close() })
	return gatewayClient
}

func TestShouldSyncOAuthMetadata(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name            string
		lastRequestTime metav1.Time
		lastSyncTime    metav1.Time
		expected        bool
	}{
		{
			name:     "skips server with no requests",
			expected: false,
		},
		{
			name:            "syncs after request with no previous sync",
			lastRequestTime: metav1.NewTime(now.Add(-5 * time.Minute)),
			expected:        true,
		},
		{
			name:            "skips when last request predates sync",
			lastRequestTime: metav1.NewTime(now.Add(-2 * time.Hour)),
			lastSyncTime:    metav1.NewTime(now.Add(-90 * time.Minute)),
			expected:        false,
		},
		{
			name:            "skips when sync interval has not elapsed",
			lastRequestTime: metav1.NewTime(now.Add(-10 * time.Minute)),
			lastSyncTime:    metav1.NewTime(now.Add(-30 * time.Minute)),
			expected:        false,
		},
		{
			name:            "syncs after interval and newer request",
			lastRequestTime: metav1.NewTime(now.Add(-10 * time.Minute)),
			lastSyncTime:    metav1.NewTime(now.Add(-2 * time.Hour)),
			expected:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newMCPServer("test-server")
			server.Status.LastRequestTime = tt.lastRequestTime
			server.Status.LastOAuthMetadataSync = tt.lastSyncTime

			assert.Equal(t, tt.expected, shouldSyncOAuthMetadata(server, now))
		})
	}
}

func TestShutdownIdleServersSetsLastRequestTimeForOlderServers(t *testing.T) {
	server := newMCPServer("older-server")
	server.CreationTimestamp = metav1.NewTime(time.Now().Add(-2 * time.Hour))

	client := newFakeClient(t, server)
	req := router.Request{
		Client:    client,
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}

	err := (&Handler{}).ShutdownIdleServers(req, &router.ResponseWrapper{})
	require.NoError(t, err)

	var updated v1.MCPServer
	require.NoError(t, client.Get(t.Context(), router.Key(server.Namespace, server.Name), &updated))
	assert.False(t, updated.Status.LastRequestTime.IsZero())
	assert.WithinDuration(t, time.Now(), updated.Status.LastRequestTime.Time, 5*time.Second)
}

func TestShutdownIdleServersSkipsRecentlyCreatedServersWithoutLastRequestTime(t *testing.T) {
	server := newMCPServer("new-server")
	server.CreationTimestamp = metav1.NewTime(time.Now().Add(-30 * time.Second))

	client := newFakeClient(t, server)
	req := router.Request{
		Client:    client,
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}

	err := (&Handler{}).ShutdownIdleServers(req, &router.ResponseWrapper{})
	require.NoError(t, err)

	var updated v1.MCPServer
	require.NoError(t, client.Get(t.Context(), router.Key(server.Namespace, server.Name), &updated))
	assert.True(t, updated.Status.LastRequestTime.IsZero())
}

func TestShutdownIdleServersSchedulesRetryUsingServerSpecificInterval(t *testing.T) {
	server := newMCPServer("custom-interval")
	server.Spec.Manifest.IdleShutdownIntervalHours = 5
	server.Status.LastRequestTime = metav1.NewTime(time.Now().Add(-2 * time.Hour))

	req := router.Request{
		Client:    newFakeClient(t, server),
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}
	resp := &router.ResponseWrapper{}

	err := (&Handler{
		singleUserIdleShutdownDelay: 15 * time.Hour,
		multiUserIdleShutdownDelay:  20 * time.Hour,
	}).ShutdownIdleServers(req, resp)
	require.NoError(t, err)

	assert.InDelta(t, (3 * time.Hour).Seconds(), resp.Delay.Seconds(), 1)
}

func TestShutdownIdleServersUsesMultiUserDefaultIdleInterval(t *testing.T) {
	server := newMCPServer("shared-server")
	server.Spec.MCPCatalogID = "catalog-1"
	server.Status.LastRequestTime = metav1.NewTime(time.Now().Add(-2 * time.Hour))

	req := router.Request{
		Client:    newFakeClient(t, server),
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}
	resp := &router.ResponseWrapper{}

	err := (&Handler{
		singleUserIdleShutdownDelay: 15 * time.Hour,
		multiUserIdleShutdownDelay:  9 * time.Hour,
	}).ShutdownIdleServers(req, resp)
	require.NoError(t, err)

	assert.InDelta(t, (7 * time.Hour).Seconds(), resp.Delay.Seconds(), 1)
}

func TestShutdownIdleServersSkipsWhenShutdownDisabled(t *testing.T) {
	server := newMCPServer("disabled-shutdown")
	server.Spec.Manifest.IdleShutdownIntervalHours = -1
	server.Status.LastRequestTime = metav1.NewTime(time.Now().Add(-24 * time.Hour))

	req := router.Request{
		Client:    newFakeClient(t, server),
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}
	resp := &router.ResponseWrapper{}

	err := (&Handler{
		singleUserIdleShutdownDelay: 15 * time.Hour,
	}).ShutdownIdleServers(req, resp)
	require.NoError(t, err)
	assert.Zero(t, resp.Delay)
}

func TestEnsureMCPNetworkPolicyCreatesPolicy(t *testing.T) {
	server := newMCPServer("egress-server")
	server.Spec.Manifest.Runtime = types.RuntimeNPX
	server.Spec.Manifest.NPXConfig = &types.NPXRuntimeConfig{
		Package:       "@test/package",
		EgressDomains: []string{"api.example.com", "*.google.com"},
	}

	client := newFakeClient(t, server)
	req := router.Request{
		Client:    client,
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}

	err := (&Handler{networkPolicyProviderEnabled: true}).EnsureMCPNetworkPolicy(req, &router.ResponseWrapper{})
	require.NoError(t, err)

	var policies v1.MCPNetworkPolicyList
	require.NoError(t, client.List(t.Context(), &policies, kclient.InNamespace(server.Namespace), kclient.MatchingFields{
		"spec.mcpServerName": server.Name,
	}))
	require.Len(t, policies.Items, 1)
	policy := policies.Items[0]
	assert.True(t, strings.HasPrefix(policy.Name, "mnp1"))
	assert.Equal(t, server.Name, policy.Spec.MCPServerName)
	assert.Equal(t, map[string]string{"app": server.Name}, policy.Spec.PodSelector)
	assert.Equal(t, []string{"*.google.com", "api.example.com"}, policy.Spec.EgressDomains)
	assert.False(t, policy.Spec.DenyAllEgress)
}

func TestEnsureMCPNetworkPolicyCreatesDenyAllPolicy(t *testing.T) {
	server := newMCPServer("deny-all-server")
	server.Spec.Manifest.Runtime = types.RuntimeUVX
	server.Spec.Manifest.UVXConfig = &types.UVXRuntimeConfig{
		Package:       "test-package",
		DenyAllEgress: new(true),
	}

	client := newFakeClient(t, server)
	req := router.Request{
		Client:    client,
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}

	err := (&Handler{networkPolicyProviderEnabled: true}).EnsureMCPNetworkPolicy(req, &router.ResponseWrapper{})
	require.NoError(t, err)

	var policies v1.MCPNetworkPolicyList
	require.NoError(t, client.List(t.Context(), &policies, kclient.InNamespace(server.Namespace), kclient.MatchingFields{
		"spec.mcpServerName": server.Name,
	}))
	require.Len(t, policies.Items, 1)
	assert.Empty(t, policies.Items[0].Spec.EgressDomains)
	assert.True(t, policies.Items[0].Spec.DenyAllEgress)
}

func TestEnsureMCPNetworkPolicyOpenAPI(t *testing.T) {
	for _, tt := range []struct {
		name              string
		config            types.OpenAPIRuntimeConfig
		defaultDenyAll    bool
		wantDomains       []string
		wantDenyAllEgress bool
	}{
		{
			name: "configured domains replace an existing policy",
			config: types.OpenAPIRuntimeConfig{
				EgressDomains: []string{"api.example.com", "*.example.com"},
			},
			defaultDenyAll: true,
			wantDomains:    []string{"*.example.com", "api.example.com"},
		},
		{
			name:              "global deny default applies when no domains are configured",
			defaultDenyAll:    true,
			wantDenyAllEgress: true,
		},
		{
			name: "explicit allow all overrides the deny default",
			config: types.OpenAPIRuntimeConfig{
				DenyAllEgress: new(false),
			},
			defaultDenyAll: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := newMCPServer("openapi-server")
			server.Spec.Manifest.Runtime = types.RuntimeOpenAPI
			server.Spec.Manifest.OpenAPIConfig = &tt.config

			existing := &v1.MCPNetworkPolicy{
				Name:      "existing-policy",
				Namespace: server.Namespace,
				Spec: v1.MCPNetworkPolicySpec{
					MCPServerName: server.Name,
					DenyAllEgress: true,
				},
			}
			client := newFakeClient(t, server, existing)
			req := router.Request{
				Client:    client,
				Ctx:       t.Context(),
				Object:    server,
				Namespace: server.Namespace,
				Name:      server.Name,
			}

			err := (&Handler{
				networkPolicyProviderEnabled: true,
				defaultDenyAllEgress:         tt.defaultDenyAll,
			}).EnsureMCPNetworkPolicy(req, &router.ResponseWrapper{})
			require.NoError(t, err)

			var policies v1.MCPNetworkPolicyList
			require.NoError(t, client.List(t.Context(), &policies, kclient.InNamespace(server.Namespace), kclient.MatchingFields{
				"spec.mcpServerName": server.Name,
			}))
			require.Len(t, policies.Items, 1)
			assert.Equal(t, tt.wantDomains, policies.Items[0].Spec.EgressDomains)
			assert.Equal(t, tt.wantDenyAllEgress, policies.Items[0].Spec.DenyAllEgress)
			assert.Equal(t, map[string]string{"app": server.Name}, policies.Items[0].Spec.PodSelector)
		})
	}
}

func TestEnsureMCPNetworkPolicyDeletesPolicyWhenProviderDisabled(t *testing.T) {
	server := newMCPServer("no-provider-server")
	existing := &v1.MCPNetworkPolicy{
		Name:      server.Name,
		Namespace: server.Namespace,
		Spec: v1.MCPNetworkPolicySpec{
			MCPServerName: server.Name,
		},
	}

	client := newFakeClient(t, server, existing)
	req := router.Request{
		Client:    client,
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}

	err := (&Handler{}).EnsureMCPNetworkPolicy(req, &router.ResponseWrapper{})
	require.NoError(t, err)

	var policies v1.MCPNetworkPolicyList
	require.NoError(t, client.List(t.Context(), &policies, kclient.InNamespace(server.Namespace), kclient.MatchingFields{
		"spec.mcpServerName": server.Name,
	}))
	require.Empty(t, policies.Items)
}

func TestEnsureMCPNetworkPolicyDeletesPolicyForUnsupportedRuntime(t *testing.T) {
	server := newMCPServer("remote-server")
	server.Spec.Manifest.Runtime = types.RuntimeRemote
	server.Spec.Manifest.RemoteConfig = &types.RemoteRuntimeConfig{URL: "https://example.com/mcp"}

	existing := &v1.MCPNetworkPolicy{
		Name:      server.Name,
		Namespace: server.Namespace,
		Spec: v1.MCPNetworkPolicySpec{
			MCPServerName: server.Name,
		},
	}

	client := newFakeClient(t, server, existing)
	req := router.Request{
		Client:    client,
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}

	err := (&Handler{networkPolicyProviderEnabled: true}).EnsureMCPNetworkPolicy(req, &router.ResponseWrapper{})
	require.NoError(t, err)

	var policies v1.MCPNetworkPolicyList
	require.NoError(t, client.List(t.Context(), &policies, kclient.InNamespace(server.Namespace), kclient.MatchingFields{
		"spec.mcpServerName": server.Name,
	}))
	require.Empty(t, policies.Items)
}

func TestEnsureMCPCatalogIDRecordsScopeForSnapshotBackedServers(t *testing.T) {
	const entryName = "default-everything-c001b50cc6rtk"

	tests := []struct {
		name              string
		entrySpec         v1.MCPServerCatalogEntrySpec
		existingStatusID  string
		expectedCatalogID string
	}{
		{
			name:              "catalog-scoped entry records its catalog",
			entrySpec:         v1.MCPServerCatalogEntrySpec{MCPCatalogName: "default"},
			existingStatusID:  "",
			expectedCatalogID: "default",
		},
		{
			name:              "workspace-scoped entry records its workspace",
			entrySpec:         v1.MCPServerCatalogEntrySpec{PowerUserWorkspaceID: "puw1-test"},
			existingStatusID:  "",
			expectedCatalogID: "puw1-test",
		},
		{
			name:              "unscoped entry leaves the status untouched",
			entrySpec:         v1.MCPServerCatalogEntrySpec{},
			existingStatusID:  "",
			expectedCatalogID: "",
		},
		{
			name:              "legacy entry-name status is replaced by the workspace",
			entrySpec:         v1.MCPServerCatalogEntrySpec{PowerUserWorkspaceID: "puw1-test"},
			existingStatusID:  entryName,
			expectedCatalogID: "puw1-test",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := &v1.MCPServerCatalogEntry{
				Name:      entryName,
				Namespace: "default",
				Spec:      tt.entrySpec,
			}
			server := &v1.MCPServer{
				Name:      "ms1-vmcp-component",
				Namespace: "default",
				Spec: v1.MCPServerSpec{
					MCPServerCatalogEntryName: entryName,
					VMCPInstanceID:            "vmcpi1-test",
				},
				Status: v1.MCPServerStatus{MCPCatalogID: tt.existingStatusID},
			}

			client := newFakeClient(t, entry, server)
			require.NoError(t, (&Handler{}).EnsureMCPCatalogID(router.Request{
				Client:    client,
				Ctx:       t.Context(),
				Object:    server,
				Namespace: server.Namespace,
				Name:      server.Name,
			}, &router.ResponseWrapper{}))

			var updated v1.MCPServer
			require.NoError(t, client.Get(t.Context(), router.Key(server.Namespace, server.Name), &updated))
			assert.Equal(t, tt.expectedCatalogID, updated.Status.MCPCatalogID)
		})
	}
}

func TestSyncOAuthMetadataClearsMetadataWhenATunnelIsRequired(t *testing.T) {
	server := newMCPServer("tunnel-required")
	server.Spec.Manifest = types.MCPServerManifest{
		Runtime: types.RuntimeRemote,
		RemoteConfig: &types.RemoteRuntimeConfig{
			URL:            "https://mcp.example.com/mcp",
			TunnelRequired: true,
		},
	}
	// Metadata discovered before the entry required a tunnel came over the direct route.
	server.Status.OAuthMetadata = &v1.OAuthMetadata{AuthorizationServerURL: "https://auth.example.com"}

	client := newFakeClient(t, server)
	req := router.Request{
		Client:    client,
		Ctx:       t.Context(),
		Object:    server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}

	// A Handler without a session manager also proves nothing is contacted.
	require.NoError(t, (&Handler{}).SyncOAuthMetadata(req, &router.ResponseWrapper{}))

	var updated v1.MCPServer
	require.NoError(t, client.Get(t.Context(), router.Key(server.Namespace, server.Name), &updated))
	assert.Equal(t, &v1.OAuthMetadata{}, updated.Status.OAuthMetadata)
}

func newRemoteServer(name, tunnel, annotation string) *v1.MCPServer {
	server := newMCPServer(name)
	server.Spec.Manifest.Runtime = types.RuntimeRemote
	server.Spec.Manifest.RemoteConfig = &types.RemoteRuntimeConfig{URL: oauthRouteTestURL, TunnelName: tunnel}
	if annotation != "" {
		server.Annotations = map[string]string{v1.MCPServerOAuthRouteAnnotation: annotation}
	}
	return server
}

func seedOAuthToken(t *testing.T, gateway *gatewayclient.Client, userID, mcpID string) {
	t.Helper()
	require.NoError(t, gateway.ReplaceMCPOAuthToken(t.Context(), userID, mcpID, oauthRouteTestURL, "", &oauth2.Config{ClientID: "client"},
		&oauth2.Token{AccessToken: "token", Expiry: time.Now().Add(time.Hour)}))
}

func hasOAuthToken(t *testing.T, gateway *gatewayclient.Client, userID, mcpID string) bool {
	t.Helper()
	token, err := gateway.GetMCPOAuthToken(t.Context(), userID, mcpID, oauthRouteTestURL)
	if err != nil {
		return false
	}
	return token != nil
}

// clearOAuthGrants runs the handler against the server stored in client and returns the stored result.
func clearOAuthGrants(ctx context.Context, t *testing.T, gateway *gatewayclient.Client, client kclient.WithWatch, name string) (*v1.MCPServer, error) {
	t.Helper()
	var server v1.MCPServer
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: "default", Name: name}, &server))
	err := (&Handler{gatewayClient: gateway}).ClearOAuthGrantsOnRouteChange(router.Request{
		Client:    client,
		Ctx:       ctx,
		Object:    &server,
		Namespace: server.Namespace,
		Name:      server.Name,
	}, &router.ResponseWrapper{})
	var stored v1.MCPServer
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: "default", Name: name}, &stored))
	return &stored, err
}

func setTunnel(t *testing.T, client kclient.Client, name, tunnel string) {
	t.Helper()
	var server v1.MCPServer
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: "default", Name: name}, &server))
	server.Spec.Manifest.RemoteConfig.TunnelName = tunnel
	require.NoError(t, client.Update(t.Context(), &server))
}

// TestClearOAuthGrantsKeepsGrantAuthorizedBeforeRouteIsRecorded checks that a conflict recording the route does not
// repeat the clear: a grant authorized through the new route after the clear, made just before another write to the
// server, is kept.
func TestClearOAuthGrantsKeepsGrantAuthorizedBeforeRouteIsRecorded(t *testing.T) {
	gateway := newTestGatewayClient(t)
	base := newFakeClient(t, newRemoteServer("server", "t1", "direct"))
	seedOAuthToken(t, gateway, "user", "server")
	client := &writeBeforeUpdateClient{WithWatch: base, before: func() {
		seedOAuthToken(t, gateway, "user", "server")
		var server v1.MCPServer
		require.NoError(t, base.Get(t.Context(), kclient.ObjectKey{Namespace: "default", Name: "server"}, &server))
		server.Status.DeploymentStatus = "Available"
		require.NoError(t, base.Status().Update(t.Context(), &server))
	}}

	stored, err := clearOAuthGrants(t.Context(), t, gateway, client, "server")
	require.NoError(t, err)

	assert.Equal(t, "t1", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.True(t, hasOAuthToken(t, gateway, "user", "server"))
}

// TestClearOAuthGrantsClearsAgainWhenRouteRevertsBeforeItIsRecorded checks a route that changes back while the new one
// is being recorded. The route the grants were cleared for is still recorded, so the next reconcile sees the revert as
// a change and clears the grant authorized through the route in between.
func TestClearOAuthGrantsClearsAgainWhenRouteRevertsBeforeItIsRecorded(t *testing.T) {
	gateway := newTestGatewayClient(t)
	base := newFakeClient(t, newRemoteServer("server", "t1", "direct"))
	client := &writeBeforeUpdateClient{WithWatch: base, before: func() {
		seedOAuthToken(t, gateway, "user", "server")
		setTunnel(t, base, "server", "")
	}}

	stored, err := clearOAuthGrants(t.Context(), t, gateway, client, "server")
	require.NoError(t, err)
	assert.Equal(t, "t1", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.True(t, hasOAuthToken(t, gateway, "user", "server"))

	stored, err = clearOAuthGrants(t.Context(), t, gateway, base, "server")
	require.NoError(t, err)
	assert.Equal(t, "direct", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.False(t, hasOAuthToken(t, gateway, "user", "server"))
}

// TestClearOAuthGrantsWithoutARecordComparesWithTheCatalogEntryRoute checks a server's first reconcile after upgrade,
// when it has no recorded route. A tunnel that catalog sync adopted from an assignment before then is a change from the
// direct route its Git entry defines, so grants obtained directly are cleared. A tunnel the entry names itself is not.
func TestClearOAuthGrantsWithoutARecordComparesWithTheCatalogEntryRoute(t *testing.T) {
	for _, tt := range []struct {
		name        string
		entryTunnel string
		noEntry     bool
		wantCleared bool
	}{
		{
			name:        "adopted tunnel",
			wantCleared: true,
		},
		{
			name:        "entry names the tunnel",
			entryTunnel: "t1",
		},
		{
			name:    "entry missing",
			noEntry: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newTestGatewayClient(t)
			server := newRemoteServer("server", "t1", "")
			server.Spec.MCPServerCatalogEntryName = "entry"
			objects := []kclient.Object{server}
			if !tt.noEntry {
				objects = append(objects, &v1.MCPServerCatalogEntry{
					Name:      "entry",
					Namespace: "default",
					Spec: v1.MCPServerCatalogEntrySpec{Manifest: types.MCPServerCatalogEntryManifest{
						Runtime:      types.RuntimeRemote,
						RemoteConfig: &types.RemoteCatalogConfig{FixedURL: oauthRouteTestURL, TunnelName: tt.entryTunnel},
					}},
				})
			}
			client := newFakeClient(t, objects...)
			seedOAuthToken(t, gateway, "user", "server")

			stored, err := clearOAuthGrants(t.Context(), t, gateway, client, "server")
			require.NoError(t, err)

			assert.Equal(t, "t1", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
			assert.Equal(t, !tt.wantCleared, hasOAuthToken(t, gateway, "user", "server"))
		})
	}
}

func TestClearOAuthGrantsRecordsRouteWithoutClearing(t *testing.T) {
	gateway := newTestGatewayClient(t)
	client := newFakeClient(t, newRemoteServer("server", "t1", ""))
	seedOAuthToken(t, gateway, "user", "server")

	stored, err := clearOAuthGrants(t.Context(), t, gateway, client, "server")
	require.NoError(t, err)

	assert.Equal(t, "t1", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.True(t, hasOAuthToken(t, gateway, "user", "server"))
}

func TestClearOAuthGrantsOnTunnelChange(t *testing.T) {
	gateway := newTestGatewayClient(t)
	server := newRemoteServer("server", "t1", "direct")
	server.Spec.VMCPID = "vmcp"
	server.Spec.VMCPComponentID = "component"
	instance := &v1.MCPServerInstance{ObjectMeta: newMCPServer("instance").ObjectMeta}
	instance.Spec.MCPServerName = "server"
	otherInstance := &v1.MCPServerInstance{ObjectMeta: newMCPServer("other-instance").ObjectMeta}
	otherInstance.Spec.MCPServerName = "other-server"
	client := newFakeClient(t, server, instance, otherInstance)

	preconfigured := vmcpconfig.PreconfiguredOAuthMCPID("vmcp", "component")
	seedOAuthToken(t, gateway, "user", "server")
	seedOAuthToken(t, gateway, "user", "instance")
	seedOAuthToken(t, gateway, "owner", preconfigured)
	seedOAuthToken(t, gateway, "user", "other-instance")

	stored, err := clearOAuthGrants(t.Context(), t, gateway, client, "server")
	require.NoError(t, err)

	assert.Equal(t, "t1", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.False(t, hasOAuthToken(t, gateway, "user", "server"))
	assert.False(t, hasOAuthToken(t, gateway, "user", "instance"))
	// The vMCP controller owns the preconfigured grant.
	assert.True(t, hasOAuthToken(t, gateway, "owner", preconfigured))
	assert.True(t, hasOAuthToken(t, gateway, "user", "other-instance"))
}

// TestClearOAuthGrantsFindsConnectionsMissingFromCache checks that connections are read from storage. A connection
// created moments before the route change can be missing from the controller's cache; once the new route is recorded
// the handler stops looking, so a grant it missed would stay usable on the new tunnel.
func TestClearOAuthGrantsFindsConnectionsMissingFromCache(t *testing.T) {
	gateway := newTestGatewayClient(t)
	instance := &v1.MCPServerInstance{ObjectMeta: newMCPServer("instance").ObjectMeta}
	instance.Spec.MCPServerName = "server"
	// The cache has not seen the connection yet; storage has.
	client := newFakeClientWithLists(t, func(ctx context.Context, c kclient.WithWatch, list kclient.ObjectList, uncached bool, opts ...kclient.ListOption) error {
		if _, ok := list.(*v1.MCPServerInstanceList); ok && !uncached {
			return nil
		}
		return c.List(ctx, list, opts...)
	}, newRemoteServer("server", "t1", "direct"), instance)
	seedOAuthToken(t, gateway, "user", "instance")

	stored, err := clearOAuthGrants(t.Context(), t, gateway, client, "server")
	require.NoError(t, err)

	assert.Equal(t, "t1", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.False(t, hasOAuthToken(t, gateway, "user", "instance"))
}

func TestClearOAuthGrantsSkipsUnchangedRoute(t *testing.T) {
	tests := []struct {
		name       string
		tunnel     string
		annotation string
	}{
		{
			name:       "direct",
			tunnel:     "",
			annotation: "direct",
		},
		{
			name:       "tunnel",
			tunnel:     "t1",
			annotation: "t1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newTestGatewayClient(t)
			client := newFakeClient(t, newRemoteServer("server", tt.tunnel, tt.annotation))
			seedOAuthToken(t, gateway, "user", "server")

			stored, err := clearOAuthGrants(t.Context(), t, gateway, client, "server")
			require.NoError(t, err)

			assert.Equal(t, tt.annotation, stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
			assert.True(t, hasOAuthToken(t, gateway, "user", "server"))
		})
	}
}

func TestClearOAuthGrantsSkipsNonRemoteServer(t *testing.T) {
	gateway := newTestGatewayClient(t)
	client := newFakeClient(t, newMCPServer("server"))

	stored, err := clearOAuthGrants(t.Context(), t, gateway, client, "server")
	require.NoError(t, err)

	assert.NotContains(t, stored.Annotations, v1.MCPServerOAuthRouteAnnotation)
}

func TestClearOAuthGrantsOnReturnToEarlierTunnel(t *testing.T) {
	gateway := newTestGatewayClient(t)
	client := newFakeClient(t, newRemoteServer("server", "t2", "t1"))

	seedOAuthToken(t, gateway, "user", "server")
	stored, err := clearOAuthGrants(t.Context(), t, gateway, client, "server")
	require.NoError(t, err)
	assert.Equal(t, "t2", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.False(t, hasOAuthToken(t, gateway, "user", "server"))

	setTunnel(t, client, "server", "t1")
	seedOAuthToken(t, gateway, "user", "server")
	stored, err = clearOAuthGrants(t.Context(), t, gateway, client, "server")
	require.NoError(t, err)
	assert.Equal(t, "t1", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.False(t, hasOAuthToken(t, gateway, "user", "server"))
}

func TestClearOAuthGrantsKeepsAnnotationWhenDeleteFails(t *testing.T) {
	gateway := newTestGatewayClient(t)
	client := newFakeClient(t, newRemoteServer("server", "t1", "direct"))
	seedOAuthToken(t, gateway, "user", "server")

	// A canceled context fails the gateway delete.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stored, err := clearOAuthGrants(ctx, t, gateway, client, "server")
	require.Error(t, err)
	assert.Equal(t, "direct", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.True(t, hasOAuthToken(t, gateway, "user", "server"))

	stored, err = clearOAuthGrants(t.Context(), t, gateway, client, "server")
	require.NoError(t, err)
	assert.Equal(t, "t1", stored.Annotations[v1.MCPServerOAuthRouteAnnotation])
	assert.False(t, hasOAuthToken(t, gateway, "user", "server"))
}

func (c *writeBeforeUpdateClient) Update(ctx context.Context, obj kclient.Object, opts ...kclient.UpdateOption) error {
	if !c.done {
		c.done = true
		c.before()
	}
	return c.WithWatch.Update(ctx, obj, opts...)
}
