package vmcp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/nah/pkg/untriggered"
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
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	oauthRouteURL = "https://remote.example.com/mcp"
)

// writeBeforeUpdateClient runs before, once, just ahead of the first update, so that update conflicts the way it would
// after another writer's change.
type writeBeforeUpdateClient struct {
	kclient.WithWatch
	before func()
	done   bool
}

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

// newOAuthRouteClient builds a fake controller client that, like the controller's, accepts nah's untriggered wrappers.
func newOAuthRouteClient(vmcp *v1.VMCP, objects ...kclient.Object) kclient.WithWatch {
	return fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(append(objects, vmcp)...).
		WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c kclient.WithWatch, key kclient.ObjectKey, obj kclient.Object, opts ...kclient.GetOption) error {
			return c.Get(ctx, key, untriggered.Unwrap(obj).(kclient.Object), opts...)
		}}).
		Build()
}

// TestClearPreconfiguredOAuthKeepsGrantAuthorizedBeforeRoutesAreRecorded checks that a conflict recording the routes
// does not repeat the clear: a grant authorized through the new route after the clear, whose status write caused the
// conflict, is kept.
func TestClearPreconfiguredOAuthKeepsGrantAuthorizedBeforeRoutesAreRecorded(t *testing.T) {
	gateway := newOAuthRouteGateway(t)
	base := newOAuthRouteClient(oauthRouteVMCP(t, map[string]string{"remote": "direct"}, remoteComponent("remote", "t1")))
	seedGrant(t, gateway, "remote")
	client := &writeBeforeUpdateClient{WithWatch: base, before: func() {
		seedGrant(t, gateway, "remote")
		var vmcp v1.VMCP
		require.NoError(t, base.Get(t.Context(), kclient.ObjectKey{Namespace: "default", Name: "vmcp"}, &vmcp))
		vmcp.Labels = map[string]string{"written": "true"}
		require.NoError(t, base.Update(t.Context(), &vmcp))
	}}

	routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"remote": "t1"}, routes)
	assert.True(t, hasGrant(t, gateway, "remote"))
}

// TestClearPreconfiguredOAuthClearsAgainWhenRouteRevertsBeforeItIsRecorded checks a route that changes back while the
// new one is being recorded. The routes the grant was cleared for are still recorded, so the next reconcile sees the
// revert as a change and clears the grant authorized through the route in between.
func TestClearPreconfiguredOAuthClearsAgainWhenRouteRevertsBeforeItIsRecorded(t *testing.T) {
	gateway := newOAuthRouteGateway(t)
	base := newOAuthRouteClient(oauthRouteVMCP(t, map[string]string{"remote": "direct"}, remoteComponent("remote", "t1")))
	client := &writeBeforeUpdateClient{WithWatch: base, before: func() {
		seedGrant(t, gateway, "remote")
		setComponentTunnel(t, base, "remote", "")
	}}

	routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"remote": "t1"}, routes)
	assert.True(t, hasGrant(t, gateway, "remote"))

	routes, err = clearGrantsOnRouteChange(t.Context(), t, gateway, base)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"remote": "direct"}, routes)
	assert.False(t, hasGrant(t, gateway, "remote"))
}

// TestClearPreconfiguredOAuthWithoutARecordComparesWithTheCatalogEntryRoute checks a vMCP's first reconcile after
// upgrade, when it has no recorded routes. A tunnel that catalog sync adopted from an assignment before then is a change
// from the direct route the component's Git entry defines, so a grant obtained directly is cleared. A tunnel the entry
// names itself is not.
func TestClearPreconfiguredOAuthWithoutARecordComparesWithTheCatalogEntryRoute(t *testing.T) {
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
			gateway := newOAuthRouteGateway(t)
			component := remoteComponent("remote", "t1")
			component.MCPServerCatalogEntryID = "entry"
			var objects []kclient.Object
			if !tt.noEntry {
				objects = append(objects, &v1.MCPServerCatalogEntry{
					Name:      "entry",
					Namespace: "default",
					Spec: v1.MCPServerCatalogEntrySpec{Manifest: types.MCPServerCatalogEntryManifest{
						Runtime:      types.RuntimeRemote,
						RemoteConfig: &types.RemoteCatalogConfig{FixedURL: oauthRouteURL, TunnelName: tt.entryTunnel},
					}},
				})
			}
			client := newOAuthRouteClient(oauthRouteVMCP(t, nil, component), objects...)
			seedGrant(t, gateway, "remote")

			routes, err := clearGrantsOnRouteChange(t.Context(), t, gateway, client)
			require.NoError(t, err)

			assert.Equal(t, map[string]string{"remote": "t1"}, routes)
			assert.Equal(t, !tt.wantCleared, hasGrant(t, gateway, "remote"))
		})
	}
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

// TestClearPreconfiguredOAuthSkipsWriteWithNothingToRecord checks that a vMCP with no recorded routes is not written
// when none of its components can hold a grant, such as a new vMCP with only local components or a personal vMCP. The
// write would be one more right after creation, which an API update racing it gets as a conflict.
func TestClearPreconfiguredOAuthSkipsWriteWithNothingToRecord(t *testing.T) {
	local := types.VMCPComponent{
		ID:           "a",
		CatalogEntry: types.MCPServerCatalogEntrySnapshot{Manifest: types.MCPServerCatalogEntryManifest{Runtime: types.RuntimeNPX}},
	}
	personal := oauthRouteVMCP(t, nil, remoteComponent("a", "t1"))
	personal.Spec.UserID = "user"
	for _, tt := range []struct {
		name string
		vmcp *v1.VMCP
	}{
		{
			name: "only local components",
			vmcp: oauthRouteVMCP(t, nil, local),
		},
		{
			name: "personal vMCP",
			vmcp: personal,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := newOAuthRouteClient(tt.vmcp)
			var before v1.VMCP
			require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(tt.vmcp), &before))

			_, err := clearGrantsOnRouteChange(t.Context(), t, newOAuthRouteGateway(t), client)
			require.NoError(t, err)

			var after v1.VMCP
			require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(tt.vmcp), &after))
			assert.Equal(t, before.ResourceVersion, after.ResourceVersion, "the vMCP was written")
			assert.NotContains(t, after.Annotations, v1.VMCPOAuthRoutesAnnotation)
		})
	}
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

func (c *writeBeforeUpdateClient) Update(ctx context.Context, obj kclient.Object, opts ...kclient.UpdateOption) error {
	if !c.done {
		c.done = true
		c.before()
	}
	return c.WithWatch.Update(ctx, obj, opts...)
}
