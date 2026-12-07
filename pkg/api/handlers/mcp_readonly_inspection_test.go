package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

func TestAdminReadonlyInspectionDoesNotDeployStoppedServers(t *testing.T) {
	for _, role := range []types.Role{types.RoleBasic | types.RoleAdminReadonly, types.RoleBasic | types.RoleAdminReadonly | types.RoleAuditor, types.RoleBasic | types.RoleAuditor} {
		t.Run(strconv.Itoa(int(role)), func(t *testing.T) {
			const webhookID = "mwhv1inspection"
			server := &v1.MCPServer{
				Name:      system.MCPServerPrefix + "inspection",
				Namespace: system.DefaultNamespace,
				Spec: v1.MCPServerSpec{
					UserID:       "another-user",
					MCPCatalogID: system.DefaultCatalog,
					Manifest: types.MCPServerManifest{
						Runtime:             types.RuntimeContainerized,
						ContainerizedConfig: &types.ContainerizedRuntimeConfig{Image: "example.com/mcp:test", Port: 8080},
					},
				},
			}
			systemServer := &v1.SystemMCPServer{
				Name:      system.SystemMCPServerPrefix + webhookID,
				Namespace: system.DefaultNamespace,
				UID:       "inspection-uid",
				Spec: v1.SystemMCPServerSpec{
					Manifest: types.SystemMCPServerManifest{
						Runtime:             types.RuntimeContainerized,
						ContainerizedConfig: &types.ContainerizedRuntimeConfig{Image: "example.com/validator:test", Port: 8080},
						// A required value with no credential stored for it. Checking whether the server is configured
						// reveals its credentials and would fail the request, so read-only inspection must skip it.
						Config: []types.MCPConfig{{
							Key:       "VALIDATOR_TOKEN",
							Required:  true,
							Sensitive: true,
						}},
					},
				},
			}
			webhook := &v1.MCPWebhookValidation{
				Name:      webhookID,
				Namespace: system.DefaultNamespace,
			}
			manager, storage, gateway := newVMCPActionSessionManagerWithScheme(t, inspectionScheme(t), server, systemServer, webhook)
			mcpHandler := &MCPHandler{mcpSessionManager: manager}
			systemHandler := &SystemMCPServerHandler{mcpSessionManager: manager}
			webhookHandler := &MCPWebhookValidationHandler{mcpSessionManager: manager}
			for _, endpoint := range []struct {
				name    string
				handler func(api.Context) error
			}{
				{
					name:    "server details",
					handler: mcpHandler.GetServerDetails,
				},
				{
					name:    "server logs",
					handler: mcpHandler.StreamServerLogs,
				},
				{
					name:    "system server details",
					handler: systemHandler.GetDetails,
				},
				{
					name:    "system server logs",
					handler: systemHandler.Logs,
				},
				{
					name:    "webhook validator details",
					handler: webhookHandler.GetDetails,
				},
				{
					name:    "webhook validator logs",
					handler: webhookHandler.Logs,
				},
			} {
				t.Run(endpoint.name, func(t *testing.T) {
					request := httptest.NewRequest(http.MethodGet, "/", nil)
					request.SetPathValue("mcp_server_id", server.Name)
					request.SetPathValue("id", systemServer.Name)
					request.SetPathValue("mcp_webhook_validation_id", webhookID)
					err := endpoint.handler(api.Context{
						Request:        request,
						ResponseWriter: httptest.NewRecorder(),
						Storage:        storage,
						GatewayClient:  gateway,
						User: &kuser.DefaultInfo{
							UID:    "readonly-user",
							Groups: role.Groups(),
						},
					})
					httpErr, ok := errors.AsType[*types.ErrHTTP](err)
					require.True(t, ok, "expected HTTP stopped-server error, got %v", err)
					require.Equal(t, http.StatusConflict, httpErr.Code)
					require.Equal(t, "MCP server is not running", httpErr.Message)

					var deployments appsv1.DeploymentList
					require.NoError(t, storage.List(t.Context(), &deployments))
					require.Empty(t, deployments.Items)
				})
			}
		})
	}
}

// TestAdminReadonlyInspectionDoesNotConnectToVMCPs checks that a vMCP ID given to the server details and logs routes
// does not create the caller's connection to that vMCP. It also shows that read-only inspection does not resolve the
// server as an action, which is what would refresh another user's server's last request time.
func TestAdminReadonlyInspectionDoesNotConnectToVMCPs(t *testing.T) {
	const vmcpID = "vmcp1inspection"
	vmcp := &v1.VMCP{
		ObjectMeta: objectMetaForVMCPActionTest(vmcpID),
		Spec: v1.VMCPSpec{
			UserID: "another-user",
			Manifest: types.VMCPManifest{
				DisplayName: "Another user's vMCP",
				Profiles: []types.VMCPProfile{{
					Subjects:    []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}},
					Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
				}},
			},
		},
	}
	manager, storage, gateway := newVMCPActionSessionManager(t, vmcp)
	handler := &MCPHandler{mcpSessionManager: manager}

	for _, role := range []types.Role{types.RoleBasic | types.RoleAdminReadonly, types.RoleBasic | types.RoleAuditor} {
		for _, endpoint := range []struct {
			name    string
			handler func(api.Context) error
		}{
			{
				name:    "details",
				handler: handler.GetServerDetails,
			},
			{
				name:    "logs",
				handler: handler.StreamServerLogs,
			},
		} {
			t.Run(strconv.Itoa(int(role))+"/"+endpoint.name, func(t *testing.T) {
				request := httptest.NewRequest(http.MethodGet, "/", nil)
				request.SetPathValue("mcp_server_id", vmcpID)
				err := endpoint.handler(api.Context{
					Request:        request,
					ResponseWriter: httptest.NewRecorder(),
					Storage:        storage,
					GatewayClient:  gateway,
					User: &kuser.DefaultInfo{
						UID:    "readonly-user",
						Groups: role.Groups(),
					},
				})
				require.True(t, apierrors.IsNotFound(err), "expected not found, got %v", err)

				var instances v1.VMCPInstanceList
				require.NoError(t, storage.List(t.Context(), &instances))
				require.Empty(t, instances.Items)
			})
		}
	}
}

// TestAdminReadonlyInspectionResolvesConnections checks that the server details and logs routes accept a connection
// to a multi-user server and inspect it read-only through the server it connects to. The caller's own connection to a
// shared server they don't own does not let them start it.
func TestAdminReadonlyInspectionResolvesConnections(t *testing.T) {
	const (
		readerID                   = "readonly-user"
		otherInstance              = system.MCPServerInstancePrefix + "other"
		readerInstance             = system.MCPServerInstancePrefix + "reader"
		otherInstanceOnOwnedServer = system.MCPServerInstancePrefix + "other-on-owned"
	)
	server := &v1.MCPServer{
		Name:      system.MCPServerPrefix + "shared",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerSpec{
			MCPCatalogID: system.DefaultCatalog,
			Manifest: types.MCPServerManifest{
				Runtime:             types.RuntimeContainerized,
				ContainerizedConfig: &types.ContainerizedRuntimeConfig{Image: "example.com/mcp:test", Port: 8080},
			},
		},
	}
	// The shared component records its vMCP's creator as its UserID, which doesn't make the creator its owner: after
	// demotion, they inspect it as any read-only administrator does, only while it runs, and never through another
	// user's connection.
	ownedServer := server.DeepCopy()
	ownedServer.Name = system.MCPServerPrefix + "owned"
	ownedServer.Spec.UserID = readerID
	ownedServer.Spec.VMCPID = system.VMCPPrefix + "shared"
	ownedServer.Spec.VMCPComponentID = "echo"

	instances := []*v1.MCPServerInstance{
		{
			Name:      otherInstance,
			Namespace: system.DefaultNamespace,
			Spec: v1.MCPServerInstanceSpec{
				UserID:        "another-user",
				MCPServerName: server.Name,
			},
		},
		{
			Name:      readerInstance,
			Namespace: system.DefaultNamespace,
			Spec: v1.MCPServerInstanceSpec{
				UserID:        readerID,
				MCPServerName: server.Name,
			},
		},
		{
			Name:      otherInstanceOnOwnedServer,
			Namespace: system.DefaultNamespace,
			Spec: v1.MCPServerInstanceSpec{
				UserID:          "another-user",
				MCPServerName:   ownedServer.Name,
				VMCPInstanceID:  system.VMCPInstancePrefix + "other",
				VMCPComponentID: ownedServer.Spec.VMCPComponentID,
			},
		},
	}
	manager, storage, gateway := newVMCPActionSessionManagerWithScheme(t, inspectionScheme(t), server, ownedServer, instances[0], instances[1], instances[2])
	handler := &MCPHandler{mcpSessionManager: manager}

	for _, role := range []types.Role{types.RoleBasic | types.RoleAdminReadonly, types.RoleBasic | types.RoleAuditor} {
		for _, endpoint := range []struct {
			name    string
			handler func(api.Context) error
		}{
			{
				name:    "details",
				handler: handler.GetServerDetails,
			},
			{
				name:    "logs",
				handler: handler.StreamServerLogs,
			},
		} {
			call := func(id string) error {
				request := httptest.NewRequest(http.MethodGet, "/", nil)
				request.SetPathValue("mcp_server_id", id)
				return endpoint.handler(api.Context{
					Request:        request,
					ResponseWriter: httptest.NewRecorder(),
					Storage:        storage,
					GatewayClient:  gateway,
					User: &kuser.DefaultInfo{
						UID:    readerID,
						Groups: role.Groups(),
					},
				})
			}

			for _, connection := range []struct {
				name       string
				id         string
				wantStatus int
			}{
				{
					name:       "another user's connection",
					id:         otherInstance,
					wantStatus: http.StatusConflict,
				},
				{
					name:       "own connection",
					id:         readerInstance,
					wantStatus: http.StatusConflict,
				},
				{
					name:       "another user's connection to a deployment the reader created",
					id:         otherInstanceOnOwnedServer,
					wantStatus: http.StatusConflict,
				},
			} {
				t.Run(strconv.Itoa(int(role))+"/"+endpoint.name+"/"+connection.name, func(t *testing.T) {
					err := call(connection.id)
					httpErr, ok := errors.AsType[*types.ErrHTTP](err)
					require.True(t, ok, "expected HTTP error, got %v", err)
					require.Equal(t, connection.wantStatus, httpErr.Code)

					var deployments appsv1.DeploymentList
					require.NoError(t, storage.List(t.Context(), &deployments))
					require.Empty(t, deployments.Items)
				})
			}
		}
	}
}

// The shared storage scheme uses metadata-only lists for Kubernetes deployments.
// These tests need typed Kubernetes reads as well as Obot resources.
func inspectionScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, v1.AddToScheme(scheme))
	require.NoError(t, appsv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	return scheme
}

func TestPassiveSystemInspectionRejectsDisabledServers(t *testing.T) {
	server := v1.SystemMCPServer{
		Spec: v1.SystemMCPServerSpec{
			Manifest: types.SystemMCPServerManifest{
				Enabled: new(false),
			},
		},
	}

	req := api.Context{
		User: &kuser.DefaultInfo{Groups: (types.RoleBasic | types.RoleAdminReadonly).Groups()},
	}
	// Inspection must check enabled state before touching the backend or credential store.
	_, detailsErr := systemServerDetails(req, nil, server)
	_, logsErr := systemServerLogs(req, nil, server)
	for _, err := range []error{detailsErr, logsErr} {
		httpErr, ok := errors.AsType[*types.ErrHTTP](err)
		require.True(t, ok)
		require.Equal(t, http.StatusBadRequest, httpErr.Code)
		require.Equal(t, "system MCP server is not enabled", httpErr.Message)
	}
}
