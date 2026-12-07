package mcpgateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/client-go/rest"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// vmcpInitialEventsClient replays the listed objects on each watch, as a server
// honoring SendInitialEvents does, so the vMCP waits see the existing objects.
type vmcpInitialEventsClient struct{ kclient.WithWatch }

func (c *vmcpInitialEventsClient) Watch(ctx context.Context, list kclient.ObjectList, opts ...kclient.ListOption) (watch.Interface, error) {
	options := &kclient.ListOptions{}
	options.ApplyOptions(opts)
	options.Raw = nil
	if err := c.List(ctx, list, options); err != nil {
		return nil, err
	}
	objects, err := meta.ExtractList(list)
	if err != nil {
		return nil, err
	}
	w := watch.NewRaceFreeFake()
	for _, object := range objects {
		w.Add(object)
	}
	return w, nil
}

func TestEnsureServerIsDeployedAsksForMissingVMCPConfiguration(t *testing.T) {
	const userID = "42"
	vmcp := &v1.VMCP{
		Name:      "vmcp1hostname",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			UserID: userID,
			Manifest: types.VMCPManifest{
				Components: []types.VMCPComponent{{ID: "component", Name: "GitMCP", ForceSingleUser: true}},
				Profiles: []types.VMCPProfile{{
					Subjects:    []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}},
					Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
				}},
			},
		},
	}
	instance := &v1.VMCPInstance{
		Name:      "vmcpi1hostname",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPInstanceSpec{
			UserID:     userID,
			LegacySlug: "ms1legacy",
			Manifest:   types.VMCPInstanceManifest{VMCPID: vmcp.Name},
		},
	}
	// Record the configuration check the VMCPInstance controller performs, so the gateway
	// does not wait for it.
	enabled := vmcpconfig.EnabledComponents(&user.DefaultInfo{UID: userID}, *vmcp, vmcpconfig.ComponentsForInstance(*vmcp, *instance))
	instance.Status.ConfigurationCheckHash = vmcpconfig.ConfigurationCheckHash(enabled, "")
	component := &v1.MCPServer{
		Name:      "ms1component",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerSpec{
			UserID:          userID,
			VMCPInstanceID:  instance.Name,
			VMCPComponentID: "component",
			Manifest: types.MCPServerManifest{
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteRuntimeConfig{Hostname: "gitmcp.io"},
			},
		},
	}

	for _, test := range []struct {
		name          string
		id            string
		groups        []string
		missing       []string
		wantConfigure bool
	}{
		{
			name:          "vMCP instance ID",
			id:            instance.Name,
			missing:       []string{vmcpconfig.ConfigurationKey("component", "__url")},
			wantConfigure: true,
		},
		{
			name:          "legacy slug",
			id:            instance.Spec.LegacySlug,
			missing:       []string{vmcpconfig.ConfigurationKey("component", "__url")},
			wantConfigure: true,
		},
		{
			// The composite defers the component's authorization and links the user to
			// Obot to configure the vMCP instead.
			name:    "Claude environment",
			id:      instance.Name,
			groups:  []string{types.GroupClaudeEnvironment},
			missing: []string{vmcpconfig.ConfigurationKey("component", "__url")},
		},
		{
			name: "configured connection",
			id:   instance.Name,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			current := instance.DeepCopy()
			current.Status.MissingRequiredConfiguration = test.missing
			storage := &vmcpInitialEventsClient{WithWatch: fake.NewClientBuilder().
				WithScheme(scheme.Scheme).
				WithObjects(vmcp.DeepCopy(), current, component.DeepCopy()).
				WithIndex(&v1.VMCP{}, "spec.legacySlug", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCP).Spec.LegacySlug} }).
				WithIndex(&v1.VMCPInstance{}, "spec.legacySlug", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.LegacySlug} }).
				WithIndex(&v1.VMCPInstance{}, "spec.userID", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.UserID} }).
				WithIndex(&v1.VMCPInstance{}, "spec.manifest.vmcpID", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.Manifest.VMCPID} }).
				WithIndex(&v1.MCPServer{}, "spec.vmcpID", func(obj kclient.Object) []string { return []string{obj.(*v1.MCPServer).Spec.VMCPID} }).
				WithIndex(&v1.MCPServer{}, "spec.vmcpInstanceID", func(obj kclient.Object) []string { return []string{obj.(*v1.MCPServer).Spec.VMCPInstanceID} }).
				WithIndex(&v1.MCPServerInstance{}, "spec.vmcpInstanceID", func(obj kclient.Object) []string { return []string{obj.(*v1.MCPServerInstance).Spec.VMCPInstanceID} }).
				Build()}
			gateway := newLocalAgentAuditLogTestGatewayClient(t)
			manager, err := mcp.NewSessionManager(t.Context(), false, false, mcp.NewGlobalTokenStore(gateway), nil, "https://obot.example", 8080,
				mcp.Options{MCPRuntimeBackend: mcp.RuntimeBackendKubernetes, MCPNamespace: "mcp"}, nil,
				&rest.Config{Host: "http://kubernetes.invalid"}, storage, storage, storage, gateway, system.DefaultNamespace, nil, nil, nil)
			require.NoError(t, err)

			request := httptest.NewRequest(http.MethodPost, "https://obot.example/mcp-connect/"+test.id, nil)
			request.SetPathValue("mcp_id", test.id)
			recorder := httptest.NewRecorder()
			req := api.Context{
				Request:        request,
				ResponseWriter: recorder,
				APIBaseURL:     "https://obot.example/api",
				Storage:        storage,
				GatewayClient:  gateway,
				User:           &user.DefaultInfo{UID: userID, Groups: append([]string{types.GroupAuthenticated}, test.groups...)},
			}

			serverConfig, err := (&Handler{mcpSessionManager: manager}).ensureServerIsDeployed(req)
			if test.wantConfigure {
				require.ErrorIs(t, err, errMCPServerRequiresConfiguration)
				require.Equal(t, http.StatusUnauthorized, recorder.Code)
				require.Equal(t, mcpAuthChallenge(req), recorder.Header().Get("WWW-Authenticate"))
				require.Contains(t, recorder.Body.String(), "requires configuration")
				return
			}
			require.NoError(t, err)
			require.Equal(t, types.RuntimeVMCP, serverConfig.Runtime)
			require.Equal(t, instance.Name, serverConfig.MCPServerName)
			require.Len(t, serverConfig.Components, 1)
			require.Empty(t, recorder.Body.String())
		})
	}
}
