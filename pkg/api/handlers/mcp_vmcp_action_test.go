package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/controller/handlers/mcpserverinstance"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/principal/principaltest"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	storageServices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/rest"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type recordingMCPAuthChecker struct {
	server   v1.MCPServer
	config   mcp.ServerConfig
	oauthURL string
}

type recordingMCPServerTrigger struct {
	keys []string
}

// vmcpActionInitialEventsClient supplies the watch-list behavior that the
// Kubernetes API server provides but controller-runtime's fake watch omits.
type vmcpActionInitialEventsClient struct {
	kclient.WithWatch
}

func TestLaunchServerVMCPUsesDeclaredComponentsOnly(t *testing.T) {
	const (
		vmcpID      = "vmcp1launch"
		userID      = "2001"
		componentID = "component-a"
	)
	vmcp, instance, component, unrelated := vmcpActionObjects(vmcpID, userID, componentID)
	manager, storage, _ := newVMCPActionSessionManager(t, vmcp, instance, component, unrelated)

	req := httptest.NewRequest(http.MethodPost, "/api/vmcps/"+vmcpID+"/launch", nil)
	req.SetPathValue("vmcp_id", vmcpID)
	err := (&MCPHandler{mcpSessionManager: manager}).LaunchServer(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        req,
		Storage:        storage,
		User:           testUser(userID),
	})
	require.NoError(t, err)
}

func TestGetOAuthURLVMCPResolvesAggregateConfiguration(t *testing.T) {
	const (
		vmcpID      = "vmcp1oauth-url"
		userID      = "2003"
		componentID = "component-a"
	)
	vmcp, instance, component, unrelated := vmcpActionObjects(vmcpID, userID, componentID)
	manager, storage, _ := newVMCPActionSessionManager(t, vmcp, instance, component, unrelated)
	checker := newRecordingMCPAuthChecker("https://oauth.example/authorize")

	req := httptest.NewRequest(http.MethodGet, "/api/vmcps/"+vmcpID+"/oauth-url", nil)
	req.SetPathValue("vmcp_id", vmcpID)
	recorder := httptest.NewRecorder()
	err := (&MCPHandler{
		mcpSessionManager: manager,
		mcpOAuthChecker:   checker,
	}).GetOAuthURL(api.Context{
		ResponseWriter: recorder,
		Request:        req,
		Storage:        storage,
		User:           testUser(userID),
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, vmcpID, checker.server.Name)
	assert.Equal(t, types.RuntimeVMCP, checker.server.Spec.Manifest.Runtime)
	assert.Equal(t, types.RuntimeVMCP, checker.config.Runtime)
	assert.Len(t, checker.config.Components, 1)
	assert.Equal(t, component.Name, checker.config.Components[0].Name)

	var response map[string]string
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, "https://oauth.example/authorize", response["oauthURL"])
}

func TestClearOAuthCredentialsVMCPUsesDeclaredRemoteComponents(t *testing.T) {
	const (
		vmcpID      = "vmcp1clear-oauth"
		userID      = "2004"
		componentID = "component-a"
	)
	vmcp, instance, component, unrelated := vmcpActionObjects(vmcpID, userID, componentID)
	manager, storage, gatewayClient := newVMCPActionSessionManager(t, vmcp, instance, component, unrelated)
	trigger := &recordingMCPServerTrigger{}

	req := httptest.NewRequest(http.MethodDelete, "/api/vmcps/"+vmcpID+"/oauth", nil)
	req.SetPathValue("vmcp_id", vmcpID)
	recorder := httptest.NewRecorder()
	err := (&MCPHandler{
		mcpSessionManager: manager,
		controllerBackend: trigger,
	}).ClearOAuthCredentials(api.Context{
		ResponseWriter: recorder,
		Request:        req,
		Storage:        storage,
		GatewayClient:  gatewayClient,
		User:           testUser(userID),
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, recorder.Code)
	assert.Equal(t, []string{component.Name}, trigger.keys)
}

func TestClearOAuthCredentialsVMCPComponentOnlyClearsThatComponent(t *testing.T) {
	const (
		vmcpID      = "vmcp1clear-component-oauth"
		userID      = "2005"
		componentID = "component-a"
		otherID     = "component-b"
	)
	vmcp, instance, component, unrelated := vmcpActionObjects(vmcpID, userID, componentID)
	otherComponent := vmcp.Spec.Manifest.Components[0]
	otherComponent.ID = otherID
	otherComponent.Name = otherID
	otherComponent.MCPServerCatalogEntryID = "entry-b"
	vmcp.Spec.Manifest.Components = append(vmcp.Spec.Manifest.Components, otherComponent)
	other := component.DeepCopy()
	other.Name = "ms1component-b"
	other.Spec.VMCPComponentID = otherID
	other.Spec.Manifest.Name = otherID
	other.Spec.Manifest.RemoteConfig = &types.RemoteRuntimeConfig{URL: "https://other.example.com/mcp"}
	syncedVMCPInstance(instance, vmcp)
	manager, storage, gatewayClient := newVMCPActionSessionManager(t, vmcp, instance, component, other, unrelated)

	for _, server := range []*v1.MCPServer{component, other} {
		require.NoError(t, gatewayClient.ReplaceMCPOAuthToken(t.Context(), userID, server.Name, server.Spec.Manifest.RemoteConfig.URL, "", "", &oauth2.Config{}, &oauth2.Token{AccessToken: "token-" + server.Name}))
	}

	clearComponent := func(componentID string) (*recordingMCPServerTrigger, error) {
		trigger := &recordingMCPServerTrigger{}
		req := httptest.NewRequest(http.MethodDelete, "/api/vmcps/"+vmcpID+"/components/"+componentID+"/oauth", nil)
		req.SetPathValue("vmcp_id", vmcpID)
		req.SetPathValue("component_id", componentID)
		recorder := httptest.NewRecorder()
		err := (&MCPHandler{
			mcpSessionManager: manager,
			controllerBackend: trigger,
		}).ClearOAuthCredentials(api.Context{
			ResponseWriter: recorder,
			Request:        req,
			Storage:        storage,
			GatewayClient:  gatewayClient,
			User:           testUser(userID),
		})
		if err == nil {
			assert.Equal(t, http.StatusNoContent, recorder.Code)
		}
		return trigger, err
	}

	authenticatedComponents := func() []string {
		req := httptest.NewRequest(http.MethodGet, "/api/vmcps/"+vmcpID+"/oauth-status", nil)
		req.SetPathValue("vmcp_id", vmcpID)
		recorder := httptest.NewRecorder()
		require.NoError(t, (&MCPHandler{mcpSessionManager: manager}).GetVMCPOAuthStatus(api.Context{
			ResponseWriter: recorder,
			Request:        req,
			Storage:        storage,
			GatewayClient:  gatewayClient,
			User:           testUser(userID),
		}))
		var status vmcpOAuthStatus
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &status))
		return status.AuthenticatedComponents
	}
	assert.ElementsMatch(t, []string{componentID, otherID}, authenticatedComponents())

	trigger, err := clearComponent(otherID)
	require.NoError(t, err)
	assert.Equal(t, []string{componentID}, authenticatedComponents())
	assert.Equal(t, []string{other.Name}, trigger.keys)

	_, err = gatewayClient.GetMCPOAuthToken(t.Context(), userID, other.Name, other.Spec.Manifest.RemoteConfig.URL, "")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	token, err := gatewayClient.GetMCPOAuthToken(t.Context(), userID, component.Name, component.Spec.Manifest.RemoteConfig.URL, "")
	require.NoError(t, err)
	assert.Equal(t, "token-"+component.Name, token.AccessToken)

	_, err = clearComponent("missing")
	var httpErr *types.ErrHTTP
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusNotFound, httpErr.Code)
}

// TestVMCPOAuthEndpointsWithAComponentMissingARequiredTunnel checks that a component that requires a tunnel it does
// not have, whose connection is refused, does not fail the OAuth status or reset of the vMCP's other components, and
// that a reset still deletes the token it saved before it required the tunnel.
func TestVMCPOAuthEndpointsWithAComponentMissingARequiredTunnel(t *testing.T) {
	const (
		vmcpID      = "vmcp1tunnel-required-oauth"
		userID      = "2006"
		componentID = "component-a"
		tunneledID  = "component-tunneled"
	)
	vmcp, instance, component, unrelated := vmcpActionObjects(vmcpID, userID, componentID)
	tunneledComponent := vmcp.Spec.Manifest.Components[0]
	tunneledComponent.ID = tunneledID
	tunneledComponent.Name = tunneledID
	tunneledComponent.MCPServerCatalogEntryID = "entry-tunneled"
	vmcp.Spec.Manifest.Components = append(vmcp.Spec.Manifest.Components, tunneledComponent)
	tunneled := component.DeepCopy()
	tunneled.Name = "ms1component-tunneled"
	tunneled.Spec.VMCPComponentID = tunneledID
	tunneled.Spec.Manifest.Name = tunneledID
	tunneled.Spec.Manifest.RemoteConfig = &types.RemoteRuntimeConfig{URL: "http://10.0.0.5/mcp", TunnelRequired: true}
	syncedVMCPInstance(instance, vmcp)
	manager, storage, gatewayClient := newVMCPActionSessionManager(t, vmcp, instance, component, tunneled, unrelated)

	// The tunneled component's token was saved over the direct route, before the entry required a tunnel.
	for _, server := range []*v1.MCPServer{component, tunneled} {
		require.NoError(t, gatewayClient.ReplaceMCPOAuthToken(t.Context(), userID, server.Name, server.Spec.Manifest.RemoteConfig.URL, "", "", &oauth2.Config{}, &oauth2.Token{AccessToken: "token-" + server.Name}))
	}

	statusReq := httptest.NewRequest(http.MethodGet, "/api/vmcps/"+vmcpID+"/oauth-status", nil)
	statusReq.SetPathValue("vmcp_id", vmcpID)
	statusRecorder := httptest.NewRecorder()
	require.NoError(t, (&MCPHandler{mcpSessionManager: manager}).GetVMCPOAuthStatus(api.Context{
		ResponseWriter: statusRecorder,
		Request:        statusReq,
		Storage:        storage,
		GatewayClient:  gatewayClient,
		User:           testUser(userID),
	}))
	var status vmcpOAuthStatus
	require.NoError(t, json.Unmarshal(statusRecorder.Body.Bytes(), &status))
	assert.Equal(t, []string{componentID}, status.AuthenticatedComponents)

	clearOAuth := func(path string, componentID string) []string {
		trigger := &recordingMCPServerTrigger{}
		req := httptest.NewRequest(http.MethodDelete, path, nil)
		req.SetPathValue("vmcp_id", vmcpID)
		if componentID != "" {
			req.SetPathValue("component_id", componentID)
		}
		recorder := httptest.NewRecorder()
		require.NoError(t, (&MCPHandler{
			mcpSessionManager: manager,
			controllerBackend: trigger,
		}).ClearOAuthCredentials(api.Context{
			ResponseWriter: recorder,
			Request:        req,
			Storage:        storage,
			GatewayClient:  gatewayClient,
			User:           testUser(userID),
		}))
		assert.Equal(t, http.StatusNoContent, recorder.Code)
		return trigger.keys
	}
	tokenExists := func(server *v1.MCPServer) bool {
		_, err := gatewayClient.GetMCPOAuthToken(t.Context(), userID, server.Name, server.Spec.Manifest.RemoteConfig.URL, "")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false
		}
		require.NoError(t, err)
		return true
	}

	assert.Equal(t, []string{tunneled.Name}, clearOAuth("/api/vmcps/"+vmcpID+"/components/"+tunneledID+"/oauth", tunneledID))
	assert.False(t, tokenExists(tunneled))
	assert.True(t, tokenExists(component))

	assert.ElementsMatch(t, []string{component.Name, tunneled.Name}, clearOAuth("/api/vmcps/"+vmcpID+"/oauth", ""))
	assert.False(t, tokenExists(component))
}

func TestClearOAuthCredentialsVMCPComponentClearsTokenFromPreviousURL(t *testing.T) {
	const (
		vmcpID      = "vmcp1clear-moved-oauth"
		userID      = "2006"
		componentID = "component-a"
	)
	vmcp, instance, component, unrelated := vmcpActionObjects(vmcpID, userID, componentID)
	manager, storage, gatewayClient := newVMCPActionSessionManager(t, vmcp, instance, component, unrelated)

	// The user authenticated before the component's URL changed. Token lookups
	// still fall back to this token, so the reset must remove it too.
	require.NoError(t, gatewayClient.ReplaceMCPOAuthToken(t.Context(), userID, component.Name, "https://old.example.com/mcp", "", "", &oauth2.Config{}, &oauth2.Token{AccessToken: "old-token"}))
	_, err := gatewayClient.GetMCPOAuthToken(t.Context(), userID, component.Name, component.Spec.Manifest.RemoteConfig.URL, "")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodDelete, "/api/vmcps/"+vmcpID+"/components/"+componentID+"/oauth", nil)
	req.SetPathValue("vmcp_id", vmcpID)
	req.SetPathValue("component_id", componentID)
	recorder := httptest.NewRecorder()
	require.NoError(t, (&MCPHandler{
		mcpSessionManager: manager,
		controllerBackend: &recordingMCPServerTrigger{},
	}).ClearOAuthCredentials(api.Context{
		ResponseWriter: recorder,
		Request:        req,
		Storage:        storage,
		GatewayClient:  gatewayClient,
		User:           testUser(userID),
	}))
	assert.Equal(t, http.StatusNoContent, recorder.Code)

	_, err = gatewayClient.GetMCPOAuthToken(t.Context(), userID, component.Name, component.Spec.Manifest.RemoteConfig.URL, "")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestAggregateComponentServersForActionVMCPUsesServerConfigComponents(t *testing.T) {
	declared := &v1.MCPServer{
		ObjectMeta: objectMetaForVMCPActionTest("ms1declared"),
	}
	unrelated := &v1.MCPServer{
		ObjectMeta: objectMetaForVMCPActionTest("ms1unrelated"),
	}
	storage := clientfake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithObjects(declared, unrelated).
		Build()

	server := v1.MCPServer{
		ObjectMeta: objectMetaForVMCPActionTest("vmcp1aggregate"),
		Spec: v1.MCPServerSpec{
			Manifest: types.MCPServerManifest{
				Runtime: types.RuntimeVMCP,
			},
		},
	}
	serverConfig := mcp.ServerConfig{
		Runtime:    types.RuntimeVMCP,
		Components: []mcp.ComponentServer{{Name: declared.Name}},
	}

	components, err := (&MCPHandler{}).aggregateComponentServersForAction(
		api.Context{
			Request: httptest.NewRequest(http.MethodGet, "/", nil),
			Storage: storage,
		},
		server,
		serverConfig,
	)
	require.NoError(t, err)
	require.Len(t, components, 1)
	assert.Equal(t, declared.Name, components[0].Name)
}

func newRecordingMCPAuthChecker(oauthURL string) *recordingMCPAuthChecker {
	return &recordingMCPAuthChecker{oauthURL: oauthURL}
}

func (c *recordingMCPAuthChecker) CheckForMCPToolAuth(req api.Context, server v1.MCPServer, config mcp.ServerConfig, userID, mcpID, authRequestID string) (string, error) {
	return c.CheckForMCPAuth(req, server, config, userID, mcpID, authRequestID)
}

func (c *recordingMCPAuthChecker) CheckForMCPAuth(_ api.Context, server v1.MCPServer, config mcp.ServerConfig, _, _, _ string) (string, error) {
	c.server = server
	c.config = config
	return c.oauthURL, nil
}

func vmcpActionObjects(vmcpID, userID, componentID string) (*v1.VMCP, *v1.VMCPInstance, *v1.MCPServer, *v1.MCPServer) {
	vmcp := &v1.VMCP{
		ObjectMeta: objectMetaForVMCPActionTest(vmcpID),
		Spec: v1.VMCPSpec{
			Manifest: types.VMCPManifest{
				DisplayName: "Test vMCP",
				Components: []types.VMCPComponent{{
					ID:                      componentID,
					Name:                    "component-a",
					ForceSingleUser:         true,
					MCPCatalogID:            system.DefaultCatalog,
					MCPServerCatalogEntryID: "entry-a",
				}},
				Profiles: []types.VMCPProfile{{
					Subjects:    []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}},
					Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
				}},
			},
		},
	}
	instance := &v1.VMCPInstance{
		ObjectMeta: objectMetaForVMCPActionTest(system.VMCPInstancePrefix + "action-instance"),
		Spec: v1.VMCPInstanceSpec{
			Manifest: types.VMCPInstanceManifest{VMCPID: vmcpID},
			UserID:   userID,
		},
	}
	component := &v1.MCPServer{
		ObjectMeta: objectMetaForVMCPActionTest("ms1component-a"),
		Spec: v1.MCPServerSpec{
			VMCPInstanceID:  instance.Name,
			VMCPComponentID: componentID,
			Manifest: types.MCPServerManifest{
				Name:         "component-a",
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteRuntimeConfig{URL: "https://component.example.com/mcp"},
			},
		},
	}
	// This server shares the instance but is not declared by the vMCP. Its
	// invalid runtime configuration makes accidental list-all behavior fail
	// loudly.
	unrelated := &v1.MCPServer{
		ObjectMeta: objectMetaForVMCPActionTest("ms1unrelated"),
		Spec: v1.MCPServerSpec{
			VMCPInstanceID:  instance.Name,
			VMCPComponentID: "unrelated",
			Manifest: types.MCPServerManifest{
				Name:      "unrelated",
				Runtime:   types.RuntimeNPX,
				NPXConfig: &types.NPXRuntimeConfig{},
			},
		},
	}
	return vmcp, syncedVMCPInstance(instance, vmcp), component, unrelated
}

// syncedVMCPInstance records the configuration check the VMCPInstance controller
// performs for an instance without saved configuration. Call it again after
// changing the vMCP's components.
func syncedVMCPInstance(instance *v1.VMCPInstance, vmcp *v1.VMCP) *v1.VMCPInstance {
	enabled := vmcpconfig.EnabledComponents(principaltest.AsUser(&kuser.DefaultInfo{UID: instance.Spec.UserID}), *vmcp, vmcpconfig.ComponentsForInstance(*vmcp, *instance))
	instance.Status.ConfigurationCheckHash = vmcpconfig.ConfigurationCheckHash(enabled, "")
	return instance
}

func (r *recordingMCPServerTrigger) Trigger(_ context.Context, _ schema.GroupVersionKind, key string, _ time.Duration) error {
	r.keys = append(r.keys, key)
	return nil
}

func newVMCPActionSessionManager(t *testing.T, objects ...kclient.Object) (*mcp.SessionManager, kclient.WithWatch, *gatewayclient.Client) {
	t.Helper()
	return newVMCPActionSessionManagerWithScheme(t, storagescheme.Scheme, objects...)
}

func newVMCPActionSessionManagerWithScheme(t *testing.T, scheme *runtime.Scheme, objects ...kclient.Object) (*mcp.SessionManager, kclient.WithWatch, *gatewayclient.Client) {
	t.Helper()

	storageClient := &vmcpActionInitialEventsClient{WithWatch: clientfake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&v1.MCPServerInstance{}).
		WithIndex(&v1.MCPServerInstance{}, "spec.mcpServerName", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerInstance).Spec.MCPServerName}
		}).
		WithIndex(&v1.MCPServerInstance{}, "spec.userID", func(obj kclient.Object) []string {
			return []string{obj.(*v1.MCPServerInstance).Spec.UserID}
		}).
		WithIndex(&v1.MCPServerInstance{}, "spec.vmcpInstanceID", func(obj kclient.Object) []string { return []string{obj.(*v1.MCPServerInstance).Spec.VMCPInstanceID} }).
		WithIndex(&v1.MCPServer{}, "spec.vmcpID", func(obj kclient.Object) []string { return []string{obj.(*v1.MCPServer).Spec.VMCPID} }).
		WithIndex(&v1.VMCPInstance{}, "spec.userID", func(obj kclient.Object) []string {
			return []string{obj.(*v1.VMCPInstance).Spec.UserID}
		}).
		WithIndex(&v1.VMCPInstance{}, "spec.manifest.vmcpID", func(obj kclient.Object) []string {
			return []string{obj.(*v1.VMCPInstance).Spec.Manifest.VMCPID}
		}).
		WithIndex(&v1.MCPServer{}, "spec.vmcpInstanceID", func(obj kclient.Object) []string {
			server := obj.(*v1.MCPServer)
			if server.Spec.VMCPInstanceID == "" {
				return nil
			}
			return []string{server.Spec.VMCPInstanceID}
		}).
		WithObjects(objects...).
		Build()}

	services, err := storageServices.New(storageServices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	gatewayDatabase, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, gatewayDatabase.AutoMigrate())
	gatewayClient := gatewayclient.New(t.Context(), gatewayDatabase, storageClient, nil, nil, time.Hour, 100, 90, 90, 90, false)
	t.Cleanup(func() { require.NoError(t, gatewayClient.Close()) })

	manager, err := mcp.NewSessionManager(
		t.Context(),
		false,
		false,
		nil,
		nil,
		"https://obot.example.com",
		8080,
		mcp.Options{
			MCPNamespace:      "obot-mcp",
			MCPRuntimeBackend: mcp.RuntimeBackendKubernetes,
		},
		nil,
		&rest.Config{Host: "https://127.0.0.1"},
		storageClient,
		storageClient,
		storageClient,
		gatewayClient,
		system.DefaultNamespace,
		nil,
		nil,
		nil,
	)
	require.NoError(t, err)
	return manager, storageClient, gatewayClient
}

func (c *vmcpActionInitialEventsClient) Watch(ctx context.Context, list kclient.ObjectList, opts ...kclient.ListOption) (watch.Interface, error) {
	upstream, err := c.WithWatch.Watch(ctx, list, opts...)
	if err != nil {
		return nil, err
	}

	initialList := list.DeepCopyObject().(kclient.ObjectList)
	listOptions := &kclient.ListOptions{}
	listOptions.ApplyOptions(opts)
	listOptions.Raw = nil
	if err := c.List(ctx, initialList, listOptions); err != nil {
		upstream.Stop()
		return nil, err
	}
	objects, err := meta.ExtractList(initialList)
	if err != nil {
		upstream.Stop()
		return nil, err
	}

	result := make(chan watch.Event)
	proxy := watch.NewProxyWatcher(result)
	go func() {
		defer close(result)
		defer upstream.Stop()
		for _, object := range objects {
			select {
			case result <- watch.Event{Type: watch.Added, Object: object}:
			case <-proxy.StopChan():
				return
			}
		}
		for {
			select {
			case event, ok := <-upstream.ResultChan():
				if !ok {
					return
				}
				select {
				case result <- event:
				case <-proxy.StopChan():
					return
				}
			case <-proxy.StopChan():
				return
			}
		}
	}()
	return proxy, nil
}

func objectMetaForVMCPActionTest(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: system.DefaultNamespace}
}

func TestSharedVMCPConnectionsPreserveSameUserConfiguration(t *testing.T) {
	vmcp, first, server, _ := vmcpActionObjects("vmcp1shared", "1", "one")
	vmcp.Spec.Manifest.Components[0].ForceSingleUser = false
	header := types.MCPConfig{Key: "TOKEN", Name: "X-Token", Required: true, Usage: types.Header}
	vmcp.Spec.Manifest.Components[0].CatalogEntry.Manifest.RemoteConfig = &types.RemoteCatalogConfig{}
	fixedHeader := types.MCPConfig{Key: "FIXED", Required: true, Usage: types.Header}
	vmcp.Spec.Manifest.Components[0].CatalogEntry.Manifest.Config = []types.MCPConfig{header, fixedHeader}
	vmcp.Spec.Manifest.Components[0].Configuration = []types.VMCPConfigurationPolicy{
		{Key: "TOKEN", Policy: types.VMCPConfigurationPolicyUserAllowed},
		{Key: "FIXED", Policy: types.VMCPConfigurationPolicyFixed},
	}
	server.Spec.VMCPInstanceID = ""
	server.Spec.VMCPID = vmcp.Name
	// The server owner's credential context differs from the connecting user's.
	server.Spec.UserID = ""
	server.Spec.Manifest.Config = []types.MCPConfig{header}
	syncedVMCPInstance(first, vmcp)
	second := first.DeepCopy()
	second.Name = "vmcpi1second"
	manager, storage, credentials := newVMCPActionSessionManager(t, vmcp, first, second, server)
	require.NoError(t, credentials.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: server.CredentialContext(""),
		Name:    server.Name,
		Secrets: map[string]string{"FIXED": "fixed-value"},
	}))
	connections := []*v1.MCPServerInstance{}
	for _, instance := range []*v1.VMCPInstance{first, second} {
		require.NoError(t, credentials.UpsertCredential(t.Context(), gatewaytypes.Credential{
			Context: vmcpconfig.InstanceConfigurationCredentialContext(instance.Name),
			Name:    vmcpconfig.ConfigurationCredentialName(),
			Secrets: map[string]string{vmcpconfig.ConfigurationKey("one", "TOKEN"): "token-" + instance.Name},
		}))
		connection := &v1.MCPServerInstance{
			Name: system.MCPServerInstancePrefix + instance.Name, Namespace: instance.Namespace,
			Spec: v1.MCPServerInstanceSpec{UserID: instance.Spec.UserID, MCPServerName: server.Name, VMCPInstanceID: instance.Name, VMCPComponentID: "one"},
		}
		require.NoError(t, storage.Create(t.Context(), connection))
		require.NoError(t, mcpserverinstance.New(credentials).SyncVMCPConfiguration(router.Request{Ctx: t.Context(), Client: storage, Namespace: instance.Namespace, Object: connection}, nil))
		connections = append(connections, connection)
	}
	var previousScope string
	for _, i := range []int{0, 1, 0} {
		instance := []*v1.VMCPInstance{first, second}[i]
		cfg, err := manager.ServerConfigForVMCP(t.Context(), instance.Name, principaltest.AsUser(&kuser.DefaultInfo{UID: instance.Spec.UserID}))
		require.NoError(t, err)
		require.Equal(t, instance.Name, cfg.MCPServerName)
		require.Equal(t, connections[i].Name, cfg.Components[0].ConnectID())
		require.Equal(t, system.LocalMCPConnectURL(connections[i].Name, 8080), mcp.MMMCPConfig(cfg, nil).Servers[0].URL)
		id, resolved, componentConfig, err := manager.ServerForActionWithConnectID(t.Context(), connections[i].Name, principaltest.AsUser(&kuser.DefaultInfo{UID: instance.Spec.UserID}))
		require.NoError(t, err)
		require.Equal(t, connections[i].Name, id)
		require.Equal(t, server.Name, resolved.Name)
		require.Contains(t, componentConfig.PassthroughHeaderValues, "token-"+instance.Name)
		require.Contains(t, componentConfig.Headers, "FIXED=fixed-value")
		if previousScope != "" {
			require.Equal(t, previousScope, componentConfig.Scope)
		}
		previousScope = componentConfig.Scope
	}
	_, _, _, err := manager.ServerForActionWithConnectID(t.Context(), connections[0].Name, principaltest.AsUser(&kuser.DefaultInfo{UID: "other"}))
	require.Error(t, err)

	// Revoking the policy must remove projected secrets, including values cached in Config.
	vmcp.Spec.Manifest.Components[0].Configuration[0].Policy = types.VMCPConfigurationPolicyFixed
	require.NoError(t, storage.Update(t.Context(), vmcp))
	require.NoError(t, mcpserverinstance.New(credentials).SyncVMCPConfiguration(router.Request{Ctx: t.Context(), Client: storage, Namespace: first.Namespace, Object: connections[0]}, nil))
	projected, err := credentials.RevealCredential(t.Context(), []string{MCPServerInstanceCredentialContext(*connections[0])}, connections[0].Name)
	require.NoError(t, err)
	require.Empty(t, projected.Secrets)
	require.Empty(t, connections[0].Spec.Config)
}
