package vmcp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	storageservices "github.com/obot-platform/obot/pkg/storage/services"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	oauthRouteURL = "https://remote.example.com/mcp"
)

func newOAuthRouteGateway(t *testing.T) *gatewayclient.Client {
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

func remoteComponent(id, tunnel string) types.VMCPComponent {
	return types.VMCPComponent{
		ID: id,
		CatalogEntry: types.MCPServerCatalogEntrySnapshot{Manifest: types.MCPServerCatalogEntryManifest{
			Runtime:      types.RuntimeRemote,
			RemoteConfig: &types.RemoteCatalogConfig{FixedURL: oauthRouteURL, TunnelName: tunnel},
		}},
	}
}

func oauthRouteVMCP(t *testing.T, routes map[string]string, components ...types.VMCPComponent) *v1.VMCP {
	t.Helper()
	vmcp := &v1.VMCP{
		Name:      "vmcp",
		Namespace: "default",
		Spec:      v1.VMCPSpec{Manifest: types.VMCPManifest{Components: components}},
	}
	if routes != nil {
		data, err := json.Marshal(routes)
		require.NoError(t, err)
		vmcp.Annotations = map[string]string{v1.VMCPOAuthRoutesAnnotation: string(data)}
	}
	return vmcp
}

func seedGrant(t *testing.T, gateway *gatewayclient.Client, componentID string) {
	t.Helper()
	require.NoError(t, gateway.ReplaceMCPOAuthToken(t.Context(), "owner", vmcpconfig.PreconfiguredOAuthMCPID("vmcp", componentID), oauthRouteURL, "",
		&oauth2.Config{ClientID: "client"}, &oauth2.Token{AccessToken: "token", Expiry: time.Now().Add(time.Hour)}))
}

func hasGrant(t *testing.T, gateway *gatewayclient.Client, componentID string) bool {
	t.Helper()
	token, err := gateway.GetMCPOAuthToken(t.Context(), "owner", vmcpconfig.PreconfiguredOAuthMCPID("vmcp", componentID), oauthRouteURL)
	return err == nil && token != nil
}

// clearGrantsOnRouteChange runs the handler on the stored vMCP and returns the routes it then records.
func clearGrantsOnRouteChange(ctx context.Context, t *testing.T, gateway *gatewayclient.Client, client kclient.WithWatch) (map[string]string, error) {
	t.Helper()
	var vmcp v1.VMCP
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: "default", Name: "vmcp"}, &vmcp))
	err := (&Handler{oauthTokens: gateway}).ClearPreconfiguredOAuthOnRouteChange(router.Request{
		Client:    client,
		Ctx:       ctx,
		Object:    &vmcp,
		Namespace: vmcp.Namespace,
		Name:      vmcp.Name,
	}, &router.ResponseWrapper{})
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: "default", Name: "vmcp"}, &vmcp))
	raw, ok := vmcp.Annotations[v1.VMCPOAuthRoutesAnnotation]
	if !ok {
		return nil, err
	}
	var routes map[string]string
	require.NoError(t, json.Unmarshal([]byte(raw), &routes))
	return routes, err
}

func setComponentTunnel(t *testing.T, client kclient.Client, componentID, tunnel string) {
	t.Helper()
	var vmcp v1.VMCP
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: "default", Name: "vmcp"}, &vmcp))
	for i := range vmcp.Spec.Manifest.Components {
		if vmcp.Spec.Manifest.Components[i].ID == componentID {
			vmcp.Spec.Manifest.Components[i].CatalogEntry.Manifest.RemoteConfig.TunnelName = tunnel
		}
	}
	require.NoError(t, client.Update(t.Context(), &vmcp))
}

func newOAuthRouteClient(vmcp *v1.VMCP) kclient.WithWatch {
	return fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(vmcp).Build()
}

func TestClearPreconfiguredOAuthRecordsRoutesWithoutClearing(t *testing.T) {
	tests := []struct {
		name   string
		routes map[string]string
	}{
		{
			name: "no annotation",
		},
		{
			name:   "component not recorded",
			routes: map[string]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newOAuthRouteGateway(t)
			client := newOAuthRouteClient(oauthRouteVMCP(t, tt.routes, remoteComponent("a", "t1"), remoteComponent("b", "")))
			seedGrant(t, gateway, "a")
			seedGrant(t, gateway, "b")

			routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
			require.NoError(t, err)

			assert.Equal(t, map[string]string{"a": "t1", "b": "direct"}, routes)
			assert.True(t, hasGrant(t, gateway, "a"))
			assert.True(t, hasGrant(t, gateway, "b"))
		})
	}
}

func TestClearPreconfiguredOAuthOnRouteChange(t *testing.T) {
	gateway := newOAuthRouteGateway(t)
	client := newOAuthRouteClient(oauthRouteVMCP(t, map[string]string{"a": "direct", "b": "t1", "removed": "t1"},
		remoteComponent("a", "t1"), remoteComponent("b", "t1")))
	seedGrant(t, gateway, "a")
	seedGrant(t, gateway, "b")

	routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"a": "t1", "b": "t1"}, routes)
	assert.False(t, hasGrant(t, gateway, "a"))
	assert.True(t, hasGrant(t, gateway, "b"))
}

func TestClearPreconfiguredOAuthClearsSingleUserComponent(t *testing.T) {
	gateway := newOAuthRouteGateway(t)
	component := remoteComponent("a", "t2")
	component.ForceSingleUser = true
	vmcp := oauthRouteVMCP(t, map[string]string{"a": "t1"}, component)
	require.False(t, vmcpconfig.IsMultiUser(component))
	client := newOAuthRouteClient(vmcp)
	seedGrant(t, gateway, "a")

	routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"a": "t2"}, routes)
	assert.False(t, hasGrant(t, gateway, "a"))
}

func TestClearPreconfiguredOAuthSkipsUnchangedRoutes(t *testing.T) {
	gateway := newOAuthRouteGateway(t)
	client := newOAuthRouteClient(oauthRouteVMCP(t, map[string]string{"a": "t1", "b": "direct"}, remoteComponent("a", "t1"), remoteComponent("b", "")))
	seedGrant(t, gateway, "a")
	seedGrant(t, gateway, "b")

	routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"a": "t1", "b": "direct"}, routes)
	assert.True(t, hasGrant(t, gateway, "a"))
	assert.True(t, hasGrant(t, gateway, "b"))
}

func TestClearPreconfiguredOAuthOnReturnToEarlierTunnel(t *testing.T) {
	gateway := newOAuthRouteGateway(t)
	client := newOAuthRouteClient(oauthRouteVMCP(t, map[string]string{"a": "t1"}, remoteComponent("a", "t2")))

	seedGrant(t, gateway, "a")
	routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "t2"}, routes)
	assert.False(t, hasGrant(t, gateway, "a"))

	setComponentTunnel(t, client, "a", "t1")
	seedGrant(t, gateway, "a")
	routes, err = clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "t1"}, routes)
	assert.False(t, hasGrant(t, gateway, "a"))
}

func TestClearPreconfiguredOAuthWhenComponentLeavesAndReturnsToRemote(t *testing.T) {
	gateway := newOAuthRouteGateway(t)
	local := types.VMCPComponent{
		ID:           "a",
		CatalogEntry: types.MCPServerCatalogEntrySnapshot{Manifest: types.MCPServerCatalogEntryManifest{Runtime: types.RuntimeNPX}},
	}
	client := newOAuthRouteClient(oauthRouteVMCP(t, map[string]string{"a": "t1"}, local))
	seedGrant(t, gateway, "a")

	// Becoming local is a route change, so the grant authorized through t1 is deleted.
	routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "none"}, routes)
	assert.False(t, hasGrant(t, gateway, "a"))

	// A grant left behind while it is local is deleted when it becomes remote again through another tunnel.
	var vmcp v1.VMCP
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKey{Namespace: "default", Name: "vmcp"}, &vmcp))
	vmcp.Spec.Manifest.Components[0] = remoteComponent("a", "t2")
	require.NoError(t, client.Update(t.Context(), &vmcp))
	seedGrant(t, gateway, "a")
	routes, err = clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "t2"}, routes)
	assert.False(t, hasGrant(t, gateway, "a"))
}

func TestClearPreconfiguredOAuthRecordsNewLocalComponentWithoutClearing(t *testing.T) {
	gateway := newOAuthRouteGateway(t)
	local := types.VMCPComponent{
		ID:           "a",
		CatalogEntry: types.MCPServerCatalogEntrySnapshot{Manifest: types.MCPServerCatalogEntryManifest{Runtime: types.RuntimeNPX}},
	}
	client := newOAuthRouteClient(oauthRouteVMCP(t, map[string]string{}, local))
	seedGrant(t, gateway, "a")

	routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "none"}, routes)
	assert.True(t, hasGrant(t, gateway, "a"))
}

func TestClearPreconfiguredOAuthKeepsRoutesWhenDeleteFails(t *testing.T) {
	gateway := newOAuthRouteGateway(t)
	client := newOAuthRouteClient(oauthRouteVMCP(t, map[string]string{"a": "direct"}, remoteComponent("a", "t1")))
	seedGrant(t, gateway, "a")

	// A canceled context fails the gateway delete.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	routes, err := clearGrantsOnRouteChange(ctx, t, gateway, client)
	require.Error(t, err)
	assert.Equal(t, map[string]string{"a": "direct"}, routes)
	assert.True(t, hasGrant(t, gateway, "a"))

	routes, err = clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "t1"}, routes)
	assert.False(t, hasGrant(t, gateway, "a"))
}
