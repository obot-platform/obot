package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	mmmcpconfig "github.com/obot-platform/mmmcp/config"
	"github.com/obot-platform/nah/pkg/name"
	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/utils"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"k8s.io/apimachinery/pkg/watch"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

type fakeWithWatch struct {
	kclient.Client // controller-runtime fake for Get/List/Create etc.
	watcher        *watch.FakeWatcher
}

func TestComputeK8sSettingsHashUsesServerSpecificResources(t *testing.T) {
	baseSettings := v1.K8sSettingsSpec{
		RuntimeClassName: new("runtime-class"),
	}
	resourceSettings := *baseSettings.DeepCopy()
	resourceSettings.Resources = &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("128Mi"),
		},
	}
	baseHash := ComputeK8sSettingsHash(
		baseSettings,
		nil,
		types.RuntimeNPX,
		nil,
	)
	if got := ComputeK8sSettingsHash(
		resourceSettings,
		nil,
		types.RuntimeNPX,
		nil,
	); got == baseHash {
		t.Fatalf("regular server hash = %s, want it to differ when default resources are set", got)
	}

	remoteBaseHash := ComputeK8sSettingsHash(
		baseSettings,
		nil,
		types.RuntimeRemote,
		nil,
	)
	if got := ComputeK8sSettingsHash(
		resourceSettings,
		nil,
		types.RuntimeRemote,
		nil,
	); got != remoteBaseHash {
		t.Fatalf("remote server hash = %s, want %s", got, remoteBaseHash)
	}

	serverResources := &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("768Mi"),
		},
	}
	if got := ComputeK8sSettingsHash(
		baseSettings,
		serverResources,
		types.RuntimeNPX,
		nil,
	); got == baseHash {
		t.Fatalf("server-specific resources hash = %s, want it to differ from default resource hash", got)
	}
}

func TestComputeK8sSettingsHashUsesSettingsResourceMaximums(t *testing.T) {
	baseHash := ComputeK8sSettingsHash(
		v1.K8sSettingsSpec{},
		nil,
		types.RuntimeNPX,
		nil,
	)
	cappedHash := ComputeK8sSettingsHash(
		v1.K8sSettingsSpec{
			MaxCPURequest:    new(resource.MustParse("5m")),
			MaxMemoryRequest: new(resource.MustParse("128Mi")),
		},
		nil,
		types.RuntimeNPX,
		nil,
	)
	if cappedHash == baseHash {
		t.Fatalf("capped hash = %s, want it to differ from uncapped implicit defaults", cappedHash)
	}
}

func TestLaunchFilterReconcilesK8sResources(t *testing.T) {
	ctx := t.Context()
	filter := &v1.MCPWebhookValidation{Name: system.MCPWebhookValidationPrefix + "-filter", Namespace: system.DefaultNamespace}
	filter.Spec.Manifest.SystemMCPServerManifest = &types.SystemMCPServerManifest{
		Runtime: types.RuntimeContainerized,
		ContainerizedConfig: &types.ContainerizedRuntimeConfig{
			Image: "example.com/filter:v1",
			Port:  8080,
			Path:  "/mcp",
		},
	}
	server := v1.SystemMCPServer{
		Name:      system.SystemMCPServerPrefix + filter.Name,
		Namespace: filter.Namespace,
		Spec: v1.SystemMCPServerSpec{
			WebhookValidationName: filter.Name,
			Manifest:              FilterServerManifest(filter, ""),
		},
	}
	filterConfig, missing, err := SystemServerToServerConfig(server, server.ValidConnectURLs("https://obot.example"), "", nil)
	require.NoError(t, err)
	require.Empty(t, missing)

	settings := &v1.K8sSettings{
		Name:      system.K8sSettingsName,
		Namespace: system.DefaultNamespace,
	}
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, appsv1.AddToScheme(scheme))
	require.NoError(t, v1.AddToScheme(scheme))
	client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(settings).Build()
	backend := &kubernetesBackend{
		client:           client,
		cachedClient:     client,
		obotClient:       client,
		mcpNamespace:     "obot-mcp",
		mcpClusterDomain: "cluster.local",
		deploymentCache:  make(map[string]*kubernetesDeploymentCacheEntry),
	}
	manager := &SessionManager{backend: backend}

	regularConfig := filterConfig
	regularConfig.MCPServerName = "mcp-regular"
	regularConfig.SystemMCPServer = false
	for _, config := range []ServerConfig{filterConfig, regularConfig} {
		objects, err := backend.k8sObjects(ctx, config)
		require.NoError(t, err)
		for _, obj := range objects {
			deployment, ok := obj.(*appsv1.Deployment)
			if !ok {
				continue
			}
			require.NoError(t, client.Create(ctx, deployment))
			deployment.Status = appsv1.DeploymentStatus{
				Replicas:          1,
				UpdatedReplicas:   1,
				ReadyReplicas:     1,
				AvailableReplicas: 1,
			}
			require.NoError(t, client.Status().Update(ctx, deployment))
		}

		podName := config.MCPServerName + "-pod"
		require.NoError(t, client.Create(ctx, &corev1.Pod{
			Name:              podName,
			Namespace:         backend.mcpNamespace,
			Labels:            map[string]string{"app": config.MCPServerName},
			CreationTimestamp: metav1.Now(),
			Status:            corev1.PodStatus{Phase: corev1.PodRunning},
		}))
		backend.setDeploymentCache(config.MCPServerName, kubernetesDeploymentCacheEntry{
			hash:    serverID(config) + utils.Digest(config.Files),
			podName: podName,
		})
	}

	getDeployment := func(config ServerConfig) appsv1.Deployment {
		t.Helper()
		var deployment appsv1.Deployment
		require.NoError(t, client.Get(ctx, kclient.ObjectKey{Name: config.MCPServerName, Namespace: backend.mcpNamespace}, &deployment))
		return deployment
	}

	const settingsHash = "obot.ai/k8s-settings-hash"
	initial := getDeployment(filterConfig)
	initialRegular := getDeployment(regularConfig)
	require.Equal(t, resource.MustParse("200Mi"), initial.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory])
	require.Empty(t, initial.Spec.Template.Spec.Containers[0].Resources.Limits)

	settings.Spec.Resources = &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")},
	}
	require.NoError(t, client.Update(ctx, settings))
	_, err = manager.LaunchServer(ctx, filterConfig)
	require.NoError(t, err)
	updated := getDeployment(filterConfig)
	require.Equal(t, resource.MustParse("512Mi"), updated.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory], "reconciling a running filter must apply the new memory request")
	require.Equal(t, resource.MustParse("1Gi"), updated.Spec.Template.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory])
	require.NotEqual(t, initial.Annotations[settingsHash], updated.Annotations[settingsHash])
	require.Equal(t, ComputeK8sSettingsHash(settings.Spec, nil, filterConfig.Runtime, nil), updated.Annotations[settingsHash])
	require.Equal(t, updated.Annotations[settingsHash], updated.Spec.Template.Annotations[settingsHash])

	_, err = manager.LaunchServer(ctx, filterConfig)
	require.NoError(t, err)
	require.Equal(t, updated.ResourceVersion, getDeployment(filterConfig).ResourceVersion, "unchanged settings must not trigger another deployment update")

	_, err = manager.LaunchServer(ctx, regularConfig)
	require.NoError(t, err)
	require.Equal(t, initialRegular, getDeployment(regularConfig), "regular MCP servers should wait for an explicit redeploy")

	settings.Spec.Resources.Limits = nil
	require.NoError(t, client.Update(ctx, settings))
	_, err = manager.LaunchServer(ctx, filterConfig)
	require.NoError(t, err)
	withoutLimit := getDeployment(filterConfig)
	require.Empty(t, withoutLimit.Spec.Template.Spec.Containers[0].Resources.Limits, "removing a platform limit must clear it from the running filter")
	require.Equal(t, resource.MustParse("512Mi"), withoutLimit.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory])
	require.NotEqual(t, updated.Annotations[settingsHash], withoutLimit.Annotations[settingsHash])

	settings.Spec.Resources = nil
	require.NoError(t, client.Update(ctx, settings))
	_, err = manager.LaunchServer(ctx, filterConfig)
	require.NoError(t, err)
	reset := getDeployment(filterConfig)
	require.Equal(t, initial.Annotations[settingsHash], reset.Annotations[settingsHash])
	require.Equal(t, initial.Spec.Template.Spec.Containers[0].Resources, reset.Spec.Template.Spec.Containers[0].Resources)

	settings.Spec.MaxMemoryRequest = new(resource.MustParse("128Mi"))
	require.NoError(t, client.Update(ctx, settings))
	_, err = manager.LaunchServer(ctx, filterConfig)
	require.NoError(t, err)
	capped := getDeployment(filterConfig)
	require.Equal(t, resource.MustParse("128Mi"), capped.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory])
	require.NotEqual(t, reset.Annotations[settingsHash], capped.Annotations[settingsHash])
}

func TestMCPContainerResourcesAppliesServerOverridesWithRequestDefaults(t *testing.T) {
	serverResources := &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("512Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("1"),
		},
	}
	resources := mcpContainerResources(serverResources, types.RuntimeNPX, v1.K8sSettingsSpec{})

	if got, want := resources.Requests[corev1.ResourceMemory], resource.MustParse("512Mi"); got.Cmp(want) != 0 {
		t.Fatalf("memory request = %s, want %s", got.String(), want.String())
	}
	if got, want := resources.Requests[corev1.ResourceCPU], defaultCPURequest; got.Cmp(want) != 0 {
		t.Fatalf("cpu request = %s, want %s", got.String(), want.String())
	}
	if got, want := resources.Limits[corev1.ResourceCPU], resource.MustParse("1"); got.Cmp(want) != 0 {
		t.Fatalf("cpu limit = %s, want %s", got.String(), want.String())
	}
}

func TestEffectiveDefaultMCPResourceRequirements(t *testing.T) {
	t.Run("uses built-in defaults when no K8s resources are configured", func(t *testing.T) {
		defaults := EffectiveDefaultMCPResourceRequirements(v1.K8sSettingsSpec{})

		if got, want := defaults.Requests[corev1.ResourceCPU], defaultCPURequest; got.Cmp(want) != 0 {
			t.Fatalf("cpu request = %s, want %s", got.String(), want.String())
		}
		if got, want := defaults.Requests[corev1.ResourceMemory], defaultMCPMemoryRequest; got.Cmp(want) != 0 {
			t.Fatalf("memory request = %s, want %s", got.String(), want.String())
		}
		if len(defaults.Limits) != 0 {
			t.Fatalf("limits = %#v, want none", defaults.Limits)
		}
	})

	t.Run("uses configured MCP resources and adds missing CPU request", func(t *testing.T) {
		defaults := EffectiveDefaultMCPResourceRequirements(v1.K8sSettingsSpec{
			Resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
			},
		})

		if got, want := defaults.Requests[corev1.ResourceCPU], defaultCPURequest; got.Cmp(want) != 0 {
			t.Fatalf("cpu request = %s, want %s", got.String(), want.String())
		}
		if got, want := defaults.Requests[corev1.ResourceMemory], resource.MustParse("512Mi"); got.Cmp(want) != 0 {
			t.Fatalf("memory request = %s, want %s", got.String(), want.String())
		}
		if got, want := defaults.Limits[corev1.ResourceMemory], resource.MustParse("1Gi"); got.Cmp(want) != 0 {
			t.Fatalf("memory limit = %s, want %s", got.String(), want.String())
		}
	})
}

func TestMCPContainerResourcesAppliesServerCPURequestWithMemoryDefault(t *testing.T) {
	serverResources := &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("250m"),
		},
	}
	resources := mcpContainerResources(serverResources, types.RuntimeNPX, v1.K8sSettingsSpec{})

	if got, want := resources.Requests[corev1.ResourceCPU], resource.MustParse("250m"); got.Cmp(want) != 0 {
		t.Fatalf("cpu request = %s, want %s", got.String(), want.String())
	}
	if got, want := resources.Requests[corev1.ResourceMemory], defaultMCPMemoryRequest; got.Cmp(want) != 0 {
		t.Fatalf("memory request = %s, want %s", got.String(), want.String())
	}
}

func TestReplaceHostWithServiceFQDN(t *testing.T) {
	tests := []struct {
		name        string
		serviceFQDN string
		inputURL    string
		expectedURL string
	}{
		{
			name:        "replace localhost with service FQDN",
			serviceFQDN: "obot.obot-system.svc.cluster.local",
			inputURL:    "http://localhost:8080/oauth/token",
			expectedURL: "http://obot.obot-system.svc.cluster.local/oauth/token",
		},
		{
			name:        "replace external domain with service FQDN",
			serviceFQDN: "obot.obot-system.svc.cluster.local",
			inputURL:    "https://obot.example.com/oauth/token",
			expectedURL: "http://obot.obot-system.svc.cluster.local/oauth/token",
		},
		{
			name:        "preserve path with multiple segments",
			serviceFQDN: "obot.obot-system.svc.cluster.local",
			inputURL:    "http://localhost:8080/api/v1/oauth/token",
			expectedURL: "http://obot.obot-system.svc.cluster.local/api/v1/oauth/token",
		},
		{
			name:        "handle URL with no path",
			serviceFQDN: "obot.obot-system.svc.cluster.local",
			inputURL:    "http://localhost:8080",
			expectedURL: "http://obot.obot-system.svc.cluster.local",
		},
		{
			name:        "handle URL with query string",
			serviceFQDN: "obot.obot-system.svc.cluster.local",
			inputURL:    "http://localhost:8080/oauth/token?foo=bar",
			expectedURL: "http://obot.obot-system.svc.cluster.local/oauth/token?foo=bar",
		},
		{
			name:        "empty service FQDN returns original URL",
			serviceFQDN: "",
			inputURL:    "http://localhost:8080/oauth/token",
			expectedURL: "http://localhost:8080/oauth/token",
		},
		{
			name:        "empty URL returns empty string",
			serviceFQDN: "obot.obot-system.svc.cluster.local",
			inputURL:    "",
			expectedURL: "",
		},
		{
			name:        "malformed URL without scheme returns original",
			serviceFQDN: "obot.obot-system.svc.cluster.local",
			inputURL:    "localhost:8080/oauth/token",
			expectedURL: "localhost:8080/oauth/token",
		},
		{
			name:        "custom cluster domain",
			serviceFQDN: "obot.obot-system.svc.custom.domain",
			inputURL:    "http://localhost:8080/oauth/token",
			expectedURL: "http://obot.obot-system.svc.custom.domain/oauth/token",
		},
		{
			name:        "handle root path",
			serviceFQDN: "obot.obot-system.svc.cluster.local",
			inputURL:    "http://localhost:8080/",
			expectedURL: "http://obot.obot-system.svc.cluster.local/",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := &kubernetesBackend{
				serviceFQDN: tt.serviceFQDN,
			}
			result := k.transformObotHostname(tt.inputURL)
			if result != tt.expectedURL {
				t.Errorf("replaceHostWithServiceFQDN() = %v, want %v", result, tt.expectedURL)
			}
		})
	}
}

func TestNewKubernetesBackend_ServiceFQDN(t *testing.T) {
	tests := []struct {
		name             string
		serviceName      string
		serviceNamespace string
		clusterDomain    string
		expectedFQDN     string
	}{
		{
			name:             "constructs FQDN with all values",
			serviceName:      "obot",
			serviceNamespace: "obot-system",
			clusterDomain:    "cluster.local",
			expectedFQDN:     "obot.obot-system.svc.cluster.local",
		},
		{
			name:             "custom cluster domain",
			serviceName:      "obot",
			serviceNamespace: "default",
			clusterDomain:    "my-cluster.local",
			expectedFQDN:     "obot.default.svc.my-cluster.local",
		},
		{
			name:             "empty service name results in empty FQDN",
			serviceName:      "",
			serviceNamespace: "obot-system",
			clusterDomain:    "cluster.local",
			expectedFQDN:     "",
		},
		{
			name:             "empty service namespace results in empty FQDN",
			serviceName:      "obot",
			serviceNamespace: "",
			clusterDomain:    "cluster.local",
			expectedFQDN:     "",
		},
		{
			name:             "both empty results in empty FQDN",
			serviceName:      "",
			serviceNamespace: "",
			clusterDomain:    "cluster.local",
			expectedFQDN:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backend := newKubernetesBackend(
				0,
				true,
				nil,
				nil,
				nil,
				nil,
				Options{
					ServiceName:      tt.serviceName,
					ServiceNamespace: tt.serviceNamespace,
					MCPClusterDomain: tt.clusterDomain,
				},
				ValidationOptions{},
			)
			k := backend.(*kubernetesBackend)
			if k.serviceFQDN != tt.expectedFQDN {
				t.Errorf("newKubernetesBackend() serviceFQDN = %v, want %v", k.serviceFQDN, tt.expectedFQDN)
			}
		})
	}
}

func TestK8sObjects_DoesNotCreateShimContainer(t *testing.T) {
	k := newTestKubernetesBackend(t, &v1.K8sSettings{
		Name: system.K8sSettingsName, Namespace: system.DefaultNamespace,
		Spec: v1.K8sSettingsSpec{
			Resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("250m"),
					corev1.ResourceMemory: resource.MustParse("512Mi"),
				},
			},
		},
	})

	objs, err := k.k8sObjects(t.Context(), ServerConfig{
		Runtime:              types.RuntimeContainerized,
		MCPServerName:        "standard-server",
		MCPServerDisplayName: "Standard Server",
		UserID:               "user-1",
		OwnerUserID:          "user-2",
		ContainerImage:       "ghcr.io/obot-platform/mcp-images/stdio-wrapper:main",
		ContainerPort:        8080,
		ContainerPath:        "/mcp",
		Command:              "server",
		Args:                 []string{"run"},
		Resources: &corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("1Gi"),
			},
		},
	})
	if err != nil {
		t.Fatalf("k8sObjects() error = %v", err)
	}

	dep := findDeployment(t, objs, "standard-server")
	if len(dep.Spec.Template.Spec.Containers) != 1 {
		t.Fatalf("container count = %d, want 1", len(dep.Spec.Template.Spec.Containers))
	}
	if dep.Spec.Template.Spec.Containers[0].Name != "mcp" {
		t.Fatalf("container name = %q, want mcp", dep.Spec.Template.Spec.Containers[0].Name)
	}
}

func TestK8sObjects_RuntimesWithoutDeploymentsCreateNoObjects(t *testing.T) {
	for _, runtime := range []types.Runtime{types.RuntimeRemote, types.RuntimeVMCP, types.RuntimeBuiltin} {
		t.Run(string(runtime), func(t *testing.T) {
			k := newTestKubernetesBackend(t)

			objs, err := k.k8sObjects(t.Context(), ServerConfig{
				Runtime:              runtime,
				MCPServerName:        "test-server",
				MCPServerDisplayName: "Test Server",
				UserID:               "user-1",
				OwnerUserID:          "user-2",
			})
			if err != nil {
				t.Fatalf("k8sObjects() error = %v", err)
			}
			if len(objs) != 0 {
				t.Fatalf("object count = %d, want 0", len(objs))
			}
		})
	}
}

func TestK8sObjects_UVXAndNPXUseMMMCP(t *testing.T) {
	for _, runtime := range []types.Runtime{types.RuntimeUVX, types.RuntimeNPX} {
		t.Run(string(runtime), func(t *testing.T) {
			k := newTestKubernetesBackend(t)

			objs, err := k.k8sObjects(t.Context(), ServerConfig{
				Runtime:              runtime,
				MCPServerName:        "test-server",
				MCPServerDisplayName: "Test Server",
				UserID:               "user-1",
				OwnerUserID:          "user-2",
				Command:              strings.ToLower(string(runtime)),
				Args:                 []string{"example"},
				Env:                  []string{"TOKEN=secret"},
				StartupTimeout:       2 * time.Minute,
			})
			if err != nil {
				t.Fatalf("k8sObjects() error = %v", err)
			}

			configSecret := findSecret(t, objs, name.SafeConcatName("test-server", "mcp", "config"))
			if got := string(configSecret.Data["MMMCP_META_ENV"]); got != "TOKEN" {
				t.Fatalf("MMMCP_META_ENV = %q, want TOKEN", got)
			}

			container := findContainer(t, findDeployment(t, objs, "test-server"), "mcp")
			if container.Image != "ghcr.io/obot-platform/mmmcp:main" {
				t.Fatalf("container image = %q, want mmmcp base image", container.Image)
			}
			if got, want := strings.Join(container.Args, " "), "--listen :8099 --config /config/mmmcp.yaml"; got != want {
				t.Fatalf("container args = %q, want %q", got, want)
			}
			if container.ReadinessProbe == nil || container.ReadinessProbe.TCPSocket == nil {
				t.Fatal("mmmcp container does not have a TCP readiness probe")
			}

			runSecret := findSecret(t, objs, name.SafeConcatName("test-server", "mcp", "run"))
			data, ok := runSecret.Data["mmmcp.yaml"]
			if !ok {
				t.Fatalf("mmmcp.yaml missing from run secret: %#v", runSecret.Data)
			}
			cfg, err := mmmcpconfig.Load(data, mmmcpconfig.LoadOptions{LookupEnv: func(string) (string, bool) { return "", false }})
			if err != nil {
				t.Fatalf("generated mmmcp config is invalid: %v\n%s", err, data)
			}
			if len(cfg.Servers) != 1 || cfg.Servers[0].Command != strings.ToLower(string(runtime)) || strings.Join(cfg.Servers[0].Args, " ") != "example" || cfg.Servers[0].Env["TOKEN"] != "secret" || cfg.Servers[0].Timeout != 2*time.Minute {
				t.Fatalf("unexpected mmmcp config: %#v", cfg)
			}
		})
	}
}

func TestK8sObjects_ServicePorts(t *testing.T) {
	tests := []struct {
		name                   string
		expectedHTTPPortTarget intstr.IntOrString
	}{
		{
			name:                   "standard containerized server routes http service port to mcp container",
			expectedHTTPPortTarget: intstr.FromString("mcp"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := newTestKubernetesBackend(t)
			objs, err := k.k8sObjects(t.Context(), ServerConfig{
				Runtime:              types.RuntimeContainerized,
				MCPServerName:        "test-server",
				MCPServerDisplayName: "Test Server",
				UserID:               "user-1",
				OwnerUserID:          "user-2",
				ContainerImage:       "ghcr.io/obot-platform/mcp-images/stdio-wrapper:main",
				ContainerPort:        8080,
				ContainerPath:        "/mcp",
				Command:              "server",
				Args:                 []string{"run"},
			})
			if err != nil {
				t.Fatalf("k8sObjects() error = %v", err)
			}

			service := findService(t, objs, "test-server")
			assertServicePort(t, service, "http", 80, tt.expectedHTTPPortTarget)
			assertServicePort(t, service, "mcp", 8080, intstr.FromString("mcp"))
		})
	}
}

func TestK8sObjects_MCPContainerResources(t *testing.T) {
	tests := []struct {
		name              string
		server            ServerConfig
		settings          *v1.K8sSettings
		wantCPURequest    string
		wantMemoryRequest string
		wantMemoryLimit   string
	}{
		{
			name: "default requests 200Mi memory",
			server: ServerConfig{
				Runtime: types.RuntimeContainerized,
			},
			wantMemoryRequest: "200Mi",
		},
		{
			name: "implicit defaults are capped by maximums",
			server: ServerConfig{
				Runtime: types.RuntimeContainerized,
			},
			settings: &v1.K8sSettings{
				Name: system.K8sSettingsName, Namespace: system.DefaultNamespace,
				Spec: v1.K8sSettingsSpec{
					MaxCPURequest:    new(resource.MustParse("5m")),
					MaxMemoryRequest: new(resource.MustParse("128Mi")),
				},
			},
			wantCPURequest:    "5m",
			wantMemoryRequest: "128Mi",
		},
		{
			name: "uvx runtime uses standard MCP resources",
			server: ServerConfig{
				Runtime: types.RuntimeUVX,
			},
			wantMemoryRequest: "200Mi",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := newTestKubernetesBackend(t)
			if tt.settings != nil {
				scheme := runtime.NewScheme()
				if err := v1.AddToScheme(scheme); err != nil {
					t.Fatalf("AddToScheme() error = %v", err)
				}
				k.obotClient = fake.NewClientBuilder().WithScheme(scheme).WithObjects(tt.settings).Build()
			}

			server := tt.server
			server.MCPServerName = "test-server"
			server.MCPServerDisplayName = "Test Server"
			server.UserID = "user-1"
			server.OwnerUserID = "user-2"
			server.ContainerImage = "ghcr.io/obot-platform/mcp-images/stdio-wrapper:main"
			server.ContainerPort = 8080
			server.ContainerPath = "/mcp"
			server.Command = "server"
			server.Args = []string{"run"}

			objs, err := k.k8sObjects(t.Context(), server)
			if err != nil {
				t.Fatalf("k8sObjects() error = %v", err)
			}

			container := findContainer(t, findDeployment(t, objs, "test-server"), "mcp")
			memoryRequest := container.Resources.Requests[corev1.ResourceMemory]
			if memoryRequest.String() != tt.wantMemoryRequest {
				t.Fatalf("memory request = %q, want %q", memoryRequest.String(), tt.wantMemoryRequest)
			}
			cpuRequest := container.Resources.Requests[corev1.ResourceCPU]
			wantCPURequest := tt.wantCPURequest
			if wantCPURequest == "" {
				wantCPURequest = "10m"
			}
			if cpuRequest.String() != wantCPURequest {
				t.Fatalf("CPU request = %q, want %q", cpuRequest.String(), wantCPURequest)
			}
			memoryLimit, hasMemoryLimit := container.Resources.Limits[corev1.ResourceMemory]
			if tt.wantMemoryLimit == "" && hasMemoryLimit {
				t.Fatalf("unexpected memory limit: %s", memoryLimit.String())
			}
			if tt.wantMemoryLimit != "" && (!hasMemoryLimit || memoryLimit.String() != tt.wantMemoryLimit) {
				t.Fatalf("memory limit = %q, want %q", memoryLimit.String(), tt.wantMemoryLimit)
			}
		})
	}
}

func TestK8sObjectsUsesStoredMaximums(t *testing.T) {
	storedMaximum := resource.MustParse("20m")
	settings := &v1.K8sSettings{
		Name:      system.K8sSettingsName,
		Namespace: system.DefaultNamespace,
		Spec:      v1.K8sSettingsSpec{MaxCPURequest: &storedMaximum},
	}
	k := newTestKubernetesBackend(t, settings)
	server := testK8sServerConfig()

	objects, err := k.k8sObjects(t.Context(), server)
	if err != nil {
		t.Fatalf("k8sObjects() error = %v", err)
	}

	deployment := findDeployment(t, objects, server.MCPServerName)
	container := findContainer(t, deployment, "mcp")
	if got := container.Resources.Requests[corev1.ResourceCPU]; got.Cmp(defaultCPURequest) != 0 {
		t.Fatalf("CPU request = %s, want stored-settings result %s", got.String(), defaultCPURequest.String())
	}

	wantHash := ComputeK8sSettingsHash(
		settings.Spec,
		server.Resources,
		server.Runtime,
		nil,
	)
	if got := deployment.Annotations["obot.ai/k8s-settings-hash"]; got != wantHash {
		t.Fatalf("K8s settings hash = %q, want %q", got, wantHash)
	}
}

func TestAnalyzePodStatus(t *testing.T) {
	tests := []struct {
		name            string
		pod             corev1.Pod
		server          ServerConfig
		wantRetryable   bool
		wantErr         error
		wantErrContains string
	}{
		{
			name: "running mcp container remains retryable",
			pod: corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: "mcp",
						},
					},
				},
			},
			wantRetryable:   true,
			wantErrContains: "pod in phase Running",
		},
		{
			name: "image pull backoff is retryable image pull",
			pod: corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: "mcp",
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"},
							},
						},
					},
				},
			},
			wantRetryable:   true,
			wantErr:         ErrImagePullFailed,
			wantErrContains: "ImagePullBackOff",
		},
		{
			name: "unschedulable pod remains retryable under pull/scheduling budget",
			pod: corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					Conditions: []corev1.PodCondition{
						{
							Type:   corev1.PodScheduled,
							Status: corev1.ConditionFalse,
							Reason: corev1.PodReasonUnschedulable,
						},
					},
				},
			},
			wantRetryable:   true,
			wantErr:         ErrPodSchedulingFailed,
			wantErrContains: "unschedulable",
		},
		{
			name: "crash loop fails permanently",
			pod: corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name: "mcp",
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off restarting failed container"},
							},
						},
					},
				},
			},
			wantErr:         ErrPodCrashLoopBackOff,
			wantErrContains: "back-off restarting failed container",
		},
		{
			name: "failed phase fails health check timeout",
			pod: corev1.Pod{
				Status: corev1.PodStatus{
					Phase:   corev1.PodFailed,
					Message: "pod failed",
				},
			},
			wantErr:         ErrHealthCheckTimeout,
			wantErrContains: "pod failed",
		},
		{
			name: "succeeded phase fails health check timeout",
			pod: corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodSucceeded,
				},
			},
			wantErr:         ErrHealthCheckTimeout,
			wantErrContains: "pod succeeded and exited",
		},
		{
			name: "repeated terminated errors fail crash loop",
			pod: corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name:         "mcp",
							RestartCount: 4,
							State: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"},
							},
						},
					},
				},
			},
			wantErr:         ErrPodCrashLoopBackOff,
			wantErrContains: "repeatedly crashing",
		},
		{
			name: "evicted pod fails scheduling",
			pod: corev1.Pod{
				Status: corev1.PodStatus{
					Phase:   corev1.PodPending,
					Reason:  "Evicted",
					Message: "node had disk pressure",
				},
			},
			wantErr:         ErrPodSchedulingFailed,
			wantErrContains: "node had disk pressure",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			retryable, err := analyzePodStatus(t.Context(), &tt.pod, tt.server, &podHealthCheckState{})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("analyzePodStatus() error = %v, want %v", err, tt.wantErr)
				}
			} else if tt.wantErrContains == "" && err != nil {
				t.Fatalf("analyzePodStatus() error = %v, want nil", err)
			}
			if retryable != tt.wantRetryable {
				t.Fatalf("analyzePodStatus() retryable = %v, want %v", retryable, tt.wantRetryable)
			}
			if tt.wantErrContains != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErrContains)) {
				t.Fatalf("analyzePodStatus() error = %q, want to contain %q", err, tt.wantErrContains)
			}
		})
	}
}

func TestGetNewestPodSkipsTerminatingPods(t *testing.T) {
	now := metav1.Now()
	oldPod := corev1.Pod{
		Name:              "old",
		CreationTimestamp: metav1.NewTime(now.Add(-time.Minute)),
		DeletionTimestamp: &now,
	}
	newPod := corev1.Pod{
		Name:              "new",
		CreationTimestamp: now,
	}
	terminatingPod := corev1.Pod{
		Name:              "newest-terminating",
		CreationTimestamp: metav1.NewTime(now.Add(time.Minute)),
		DeletionTimestamp: &now,
	}
	for _, tt := range []struct {
		name string
		pods []corev1.Pod
		want string
	}{
		{
			name: "no pods",
		},
		{
			name: "replacement not created yet",
			pods: []corev1.Pod{oldPod},
		},
		{
			name: "replacement created",
			pods: []corev1.Pod{oldPod, newPod},
			want: "new",
		},
		{
			name: "newest pod is terminating",
			pods: []corev1.Pod{newPod, terminatingPod},
			want: "new",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pod, err := getNewestPod(tt.pods)
			if tt.want == "" {
				if err == nil || pod != nil {
					t.Fatalf("getNewestPod() = %v, %v, want no eligible pod", pod, err)
				}
				return
			}
			if err != nil || pod == nil || pod.Name != tt.want {
				t.Fatalf("getNewestPod() = %v, %v, want %s", pod, err, tt.want)
			}
		})
	}
}

func TestAnalyzePodStatusCommandRuntimeHealthCheck(t *testing.T) {
	tests := []struct {
		name              string
		runtime           types.Runtime
		podIP             string
		statusCode        int
		requestErr        error
		wantCalls         int
		wantRetryable     bool
		wantHealthFailure bool
	}{
		{
			name:          "connection failure returns to deployment watch after one attempt",
			runtime:       types.RuntimeNPX,
			podIP:         "10.0.0.7",
			requestErr:    io.EOF,
			wantCalls:     1,
			wantRetryable: true,
		},
		{
			name:          "503 returns to deployment watch after one attempt",
			runtime:       types.RuntimeUVX,
			podIP:         "10.0.0.7",
			statusCode:    http.StatusServiceUnavailable,
			wantCalls:     1,
			wantRetryable: true,
		},
		{
			name:          "425 returns to deployment watch after one attempt",
			runtime:       types.RuntimeNPX,
			podIP:         "10.0.0.7",
			statusCode:    http.StatusTooEarly,
			wantCalls:     1,
			wantRetryable: true,
		},
		{
			name:              "NPX fails immediately on health check 500",
			runtime:           types.RuntimeNPX,
			podIP:             "10.0.0.7",
			statusCode:        http.StatusInternalServerError,
			wantCalls:         1,
			wantHealthFailure: true,
		},
		{
			name:              "UVX fails immediately on health check 500",
			runtime:           types.RuntimeUVX,
			podIP:             "10.0.0.7",
			statusCode:        http.StatusInternalServerError,
			wantCalls:         1,
			wantHealthFailure: true,
		},
		{
			name:          "successful command health check remains retryable",
			runtime:       types.RuntimeNPX,
			podIP:         "10.0.0.7",
			statusCode:    http.StatusOK,
			wantCalls:     1,
			wantRetryable: true,
		},
		{
			name:          "containerized runtime skips pod health check",
			runtime:       types.RuntimeContainerized,
			podIP:         "10.0.0.7",
			statusCode:    http.StatusInternalServerError,
			wantRetryable: true,
		},
		{
			name:          "command runtime without pod IP skips health check",
			runtime:       types.RuntimeNPX,
			statusCode:    http.StatusInternalServerError,
			wantRetryable: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				calls  int
				gotURL string
			)
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				gotURL = req.URL.String()
				if calls == 1 && tt.requestErr != nil {
					return nil, tt.requestErr
				}
				statusCode := tt.statusCode
				if calls > 1 {
					// Let an accidental retry finish so the call-count assertion reports it.
					statusCode = http.StatusOK
				}
				return &http.Response{
					StatusCode: statusCode,
					Body:       io.NopCloser(strings.NewReader("tool discovery failed")),
					Header:     make(http.Header),
					Request:    req,
				}, nil
			})}

			retryable, err := analyzePodStatusWithClient(t.Context(), &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					PodIP: tt.podIP,
				},
			}, ServerConfig{
				Runtime:     tt.runtime,
				HealthzPath: "/healthz",
			}, client, &podHealthCheckState{})

			if retryable != tt.wantRetryable {
				t.Fatalf("analyzePodStatusWithClient() retryable = %v, want %v", retryable, tt.wantRetryable)
			}
			if tt.requestErr != nil && !errors.Is(err, tt.requestErr) {
				t.Fatalf("analyzePodStatusWithClient() error = %v, want %v", err, tt.requestErr)
			}
			if errors.Is(err, ErrHealthCheckFailed) != tt.wantHealthFailure {
				t.Fatalf("analyzePodStatusWithClient() error = %v, want health failure %v", err, tt.wantHealthFailure)
			}
			if tt.wantHealthFailure && !strings.Contains(err.Error(), "tool discovery failed") {
				t.Fatalf("analyzePodStatusWithClient() error = %q, want response body", err)
			}
			if calls != tt.wantCalls {
				t.Fatalf("health check calls = %d, want %d", calls, tt.wantCalls)
			}
			if tt.wantCalls > 0 && gotURL != "http://10.0.0.7:8099/healthz" {
				t.Fatalf("health check URL = %q, want %q", gotURL, "http://10.0.0.7:8099/healthz")
			}
		})
	}
}

func TestAnalyzePodStatusServiceUnavailableGracePeriod(t *testing.T) {
	pod := &corev1.Pod{
		UID: "original",
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: "10.0.0.7",
		},
	}
	server := ServerConfig{
		Runtime:     types.RuntimeNPX,
		HealthzPath: "/healthz",
	}
	var health podHealthCheckState
	statusCode := http.StatusServiceUnavailable
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: statusCode,
			Body:       io.NopCloser(strings.NewReader("tool discovery failed")),
			Request:    req,
		}, nil
	})}
	probe := func(wantFailure bool) {
		t.Helper()
		retryable, err := analyzePodStatusWithClient(t.Context(), pod, server, client, &health)
		if retryable == wantFailure || errors.Is(err, ErrHealthCheckFailed) != wantFailure {
			t.Fatalf("probe = (%v, %v), want health failure %v", retryable, err, wantFailure)
		}
		if wantFailure && !strings.Contains(err.Error(), "tool discovery failed") {
			t.Fatalf("probe error = %v, want response body", err)
		}
	}

	probe(false)
	first := health.firstServiceUnavailable
	if first.IsZero() {
		t.Fatal("first 503 did not start grace period")
	}
	probe(false)
	if health.firstServiceUnavailable != first {
		t.Fatal("repeated 503 restarted grace period")
	}
	health.firstServiceUnavailable = time.Now().Add(-serviceUnavailableGracePeriod - time.Second)
	probe(true)

	// A replacement pod gets its own grace period, even at the same IP.
	pod.UID = "replacement"
	probe(false)
	if time.Since(health.firstServiceUnavailable) > serviceUnavailableGracePeriod {
		t.Fatal("replacement pod inherited expired grace period")
	}

	for _, code := range []int{http.StatusTooEarly, http.StatusOK} {
		health.firstServiceUnavailable = time.Now().Add(-serviceUnavailableGracePeriod - time.Second)
		statusCode = code
		probe(false)
		if !health.firstServiceUnavailable.IsZero() {
			t.Fatalf("status %d did not reset grace period", code)
		}
		statusCode = http.StatusServiceUnavailable
		probe(false)
	}
}

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func (f *fakeWithWatch) Watch(_ context.Context, _ kclient.ObjectList, _ ...kclient.ListOption) (watch.Interface, error) {
	return f.watcher, nil
}

func TestUpdatedMCPPodName_SucceededPodFailsImmediately(t *testing.T) {
	tests := []struct {
		name            string
		wantErrContains string
	}{
		{
			name:            "succeeded pod fails immediately",
			wantErrContains: "pod succeeded and exited",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := appsv1.AddToScheme(scheme); err != nil {
				t.Fatalf("AddToScheme(appsv1) error = %v", err)
			}
			if err := corev1.AddToScheme(scheme); err != nil {
				t.Fatalf("AddToScheme(corev1) error = %v", err)
			}

			deployment := &appsv1.Deployment{
				Name:      "test-server",
				Namespace: "obot-mcp",
				Status: appsv1.DeploymentStatus{
					ObservedGeneration: 1,
					UpdatedReplicas:    1,
				},
			}
			pod := &corev1.Pod{
				Name:              "test-server-pod",
				Namespace:         "obot-mcp",
				CreationTimestamp: metav1.Now(),
				Labels: map[string]string{
					"app": "test-server",
				},
				Status: corev1.PodStatus{
					Phase: corev1.PodSucceeded,
				},
			}

			watcher := watch.NewFake()
			// Copy before the client builder, which writes to the objects it is given, runs alongside the goroutine.
			added := deployment.DeepCopy()
			go func() {
				watcher.Add(added)
				watcher.Stop()
			}()

			client := &fakeWithWatch{
				Client:  fake.NewClientBuilder().WithScheme(scheme).WithObjects(deployment, pod).Build(),
				watcher: watcher,
			}

			k := &kubernetesBackend{
				client:       client,
				cachedClient: client,
				mcpNamespace: "obot-mcp",
			}

			_, _, err := k.updatedMCPPodName(t.Context(), "http://mcp.example.com", "test-server", ServerConfig{
				Runtime:        types.RuntimeRemote,
				StartupTimeout: time.Second,
			}, "", "")
			if !errors.Is(err, ErrHealthCheckTimeout) {
				t.Fatalf("updatedMCPPodName() error = %v, want %v", err, ErrHealthCheckTimeout)
			}
			if !strings.Contains(err.Error(), tt.wantErrContains) {
				t.Fatalf("updatedMCPPodName() error = %q, want to contain %q", err, tt.wantErrContains)
			}
		})
	}
}

func TestUpdatedMCPPodName_ContainerStartupDeadlineExceeded(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme(appsv1) error = %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme(corev1) error = %v", err)
	}

	now := time.Now()
	deployment := &appsv1.Deployment{
		Name:      "test-server",
		Namespace: "obot-mcp",
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 1,
			UpdatedReplicas:    1,
		},
	}
	pod := &corev1.Pod{
		Name:              "test-server-pod",
		Namespace:         "obot-mcp",
		CreationTimestamp: metav1.NewTime(now.Add(-time.Minute)),
		Labels: map[string]string{
			"app": "test-server",
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "mcp",
				State: corev1.ContainerState{
					Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(now.Add(-2 * time.Second))},
				},
			}},
		},
	}

	watcher := watch.NewFake()

	go func() {
		watcher.Add(&appsv1.Deployment{
			Name: "test-server", Namespace: "obot-mcp",
		})
		watcher.Stop()
	}()

	client := &fakeWithWatch{
		Client:  fake.NewClientBuilder().WithScheme(scheme).WithObjects(deployment, pod).Build(),
		watcher: watcher,
	}

	k := &kubernetesBackend{
		client:       client,
		cachedClient: client,
		mcpNamespace: "obot-mcp",
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	_, _, err := k.updatedMCPPodName(ctx, "http://mcp.example.com", "test-server", ServerConfig{
		Runtime:        types.RuntimeRemote,
		StartupTimeout: time.Second,
	}, "", "")
	if !errors.Is(err, ErrHealthCheckTimeout) {
		t.Fatalf("updatedMCPPodName() error = %v, want %v", err, ErrHealthCheckTimeout)
	}
}

func TestK8sObjects_ManagedImagePullSecrets(t *testing.T) {
	managedSecrets := []v1.ImagePullSecret{
		{
			Name:      "managed-b",
			Namespace: system.DefaultNamespace,
			Spec:      v1.ImagePullSecretSpec{Enabled: true},
		},
		{
			Name:      "disabled",
			Namespace: system.DefaultNamespace,
			Spec:      v1.ImagePullSecretSpec{Enabled: false},
		},
		{
			Name:      "managed-a",
			Namespace: system.DefaultNamespace,
			Spec:      v1.ImagePullSecretSpec{Enabled: true},
		},
	}

	objs := make([]kclient.Object, 0, len(managedSecrets))
	for i := range managedSecrets {
		objs = append(objs, &managedSecrets[i])
	}
	k := newTestKubernetesBackend(t, objs...)

	objs, err := k.k8sObjects(t.Context(), ServerConfig{
		Runtime:              types.RuntimeContainerized,
		MCPServerName:        "test-server",
		MCPServerDisplayName: "Test Server",
		UserID:               "user-1",
		OwnerUserID:          "user-2",
		ContainerImage:       "ghcr.io/obot-platform/mcp-images/stdio-wrapper:main",
		ContainerPort:        8080,
		ContainerPath:        "/mcp",
		Command:              "server",
		Args:                 []string{"run"},
	})
	if err != nil {
		t.Fatalf("k8sObjects() error = %v", err)
	}

	dep := findDeployment(t, objs, "test-server")
	assertImagePullSecrets(t, dep, []string{"managed-a", "managed-b"})

	expectedHash := ComputeK8sSettingsHash(
		v1.K8sSettingsSpec{},
		nil,
		types.RuntimeContainerized,
		[]string{"managed-b", "managed-a"},
	)
	if dep.Annotations["obot.ai/k8s-settings-hash"] != expectedHash {
		t.Fatalf("k8s settings hash = %q, want %q", dep.Annotations["obot.ai/k8s-settings-hash"], expectedHash)
	}
}

func TestK8sObjects_StaticImagePullSecretsOverrideManaged(t *testing.T) {
	k := newTestKubernetesBackend(t,
		&v1.ImagePullSecret{
			Name: "managed", Namespace: system.DefaultNamespace,
			Spec: v1.ImagePullSecretSpec{Enabled: true},
		},
	)
	k.imagePullSecrets = []string{"static-b", "static-a", "static-a"}

	objs, err := k.k8sObjects(t.Context(), ServerConfig{
		Runtime:              types.RuntimeContainerized,
		MCPServerName:        "test-server",
		MCPServerDisplayName: "Test Server",
		UserID:               "user-1",
		OwnerUserID:          "user-2",
		ContainerImage:       "ghcr.io/obot-platform/mcp-images/stdio-wrapper:main",
		ContainerPort:        8080,
		ContainerPath:        "/mcp",
		Command:              "server",
		Args:                 []string{"run"},
	})
	if err != nil {
		t.Fatalf("k8sObjects() error = %v", err)
	}

	dep := findDeployment(t, objs, "test-server")
	assertImagePullSecrets(t, dep, []string{"static-a", "static-b"})
}

func TestRestartServerAddsManagedImagePullSecretsToFreshDeployment(t *testing.T) {
	k := newTestKubernetesBackend(t,
		&v1.K8sSettings{
			Name: system.K8sSettingsName, Namespace: system.DefaultNamespace,
			Spec: v1.K8sSettingsSpec{},
		},
	)
	server := ServerConfig{
		Runtime:              types.RuntimeContainerized,
		MCPServerName:        "test-server",
		MCPServerDisplayName: "Test Server",
		UserID:               "user-1",
		OwnerUserID:          "user-2",
		ContainerImage:       "ghcr.io/obot-platform/mcp-images/stdio-wrapper:main",
		ContainerPort:        8080,
		ContainerPath:        "/mcp",
		Command:              "server",
		Args:                 []string{"run"},
	}

	objs, err := k.k8sObjects(t.Context(), server)
	if err != nil {
		t.Fatalf("k8sObjects() error = %v", err)
	}
	dep := findDeployment(t, objs, "test-server")

	runtimeScheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(runtimeScheme); err != nil {
		t.Fatalf("AddToScheme() error = %v", err)
	}
	if err := corev1.AddToScheme(runtimeScheme); err != nil {
		t.Fatalf("AddToScheme() error = %v", err)
	}
	k.client = fake.NewClientBuilder().WithScheme(runtimeScheme).WithObjects(dep).Build()

	if err := k.obotClient.Create(t.Context(), &v1.ImagePullSecret{
		Name: "managed", Namespace: system.DefaultNamespace,
		Spec: v1.ImagePullSecretSpec{Enabled: true},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if err := k.restartServer(t.Context(), server); err != nil {
		t.Fatalf("restartServer() error = %v", err)
	}

	var updated appsv1.Deployment
	if err := k.client.Get(t.Context(), kclient.ObjectKey{Name: "test-server", Namespace: "obot-mcp"}, &updated); err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	assertImagePullSecrets(t, &updated, []string{"managed"})
}

func TestRestartServerAppliesAffinityToExistingDeployment(t *testing.T) {
	desiredAffinity := &corev1.Affinity{
		PodAntiAffinity: &corev1.PodAntiAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
				Weight: 100,
				PodAffinityTerm: corev1.PodAffinityTerm{
					LabelSelector: &metav1.LabelSelector{
						MatchExpressions: []metav1.LabelSelectorRequirement{{
							Key:      "mcp-user-id",
							Operator: metav1.LabelSelectorOpExists,
						}},
					},
					TopologyKey: "kubernetes.io/hostname",
				},
			}},
		},
	}

	tests := []struct {
		name             string
		existingAffinity *corev1.Affinity
	}{
		{
			name:             "deployment without affinity",
			existingAffinity: nil,
		},
		{
			name: "deployment with different affinity",
			existingAffinity: &corev1.Affinity{
				NodeAffinity: &corev1.NodeAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
						NodeSelectorTerms: []corev1.NodeSelectorTerm{{
							MatchExpressions: []corev1.NodeSelectorRequirement{{
								Key:      "disktype",
								Operator: corev1.NodeSelectorOpIn,
								Values:   []string{"ssd"},
							}},
						}},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := newTestKubernetesBackend(t,
				&v1.K8sSettings{
					Name: system.K8sSettingsName, Namespace: system.DefaultNamespace,
					Spec: v1.K8sSettingsSpec{Affinity: desiredAffinity},
				},
			)
			server := testK8sServerConfig()

			objs, err := k.k8sObjects(t.Context(), server)
			if err != nil {
				t.Fatalf("k8sObjects() error = %v", err)
			}
			// Simulate a deployment created before the affinity setting was configured.
			dep := findDeployment(t, objs, server.MCPServerName)
			dep.Spec.Template.Spec.Affinity = tt.existingAffinity

			runtimeScheme := runtime.NewScheme()
			if err := appsv1.AddToScheme(runtimeScheme); err != nil {
				t.Fatalf("AddToScheme() error = %v", err)
			}
			k.client = fake.NewClientBuilder().WithScheme(runtimeScheme).WithObjects(dep).Build()

			if err := k.restartServer(t.Context(), server); err != nil {
				t.Fatalf("restartServer() error = %v", err)
			}

			var updated appsv1.Deployment
			if err := k.client.Get(t.Context(), kclient.ObjectKey{Name: server.MCPServerName, Namespace: "obot-mcp"}, &updated); err != nil {
				t.Fatalf("Get() error = %v", err)
			}
			if !affinityMatches(updated.Spec.Template.Spec.Affinity, desiredAffinity) {
				t.Fatalf("affinity = %s, want %s", mustJSON(updated.Spec.Template.Spec.Affinity), mustJSON(desiredAffinity))
			}
		})
	}
}

func TestStrategicMergePatchReplacesImagePullSecrets(t *testing.T) {
	dep := &appsv1.Deployment{
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					ImagePullSecrets: []corev1.LocalObjectReference{{Name: "old-secret"}},
				},
			},
		},
	}
	original, err := json.Marshal(dep)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	patch, err := json.Marshal(map[string]any{
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"imagePullSecrets": []map[string]any{
						{"$patch": "replace"},
						{"name": "new-secret"},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	patched, err := strategicpatch.StrategicMergePatch(original, patch, appsv1.Deployment{})
	if err != nil {
		t.Fatalf("StrategicMergePatch() error = %v", err)
	}

	var updated appsv1.Deployment
	if err := json.Unmarshal(patched, &updated); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}

	assertImagePullSecrets(t, &updated, []string{"new-secret"})
}

func TestResourcesMatchIgnoresExtraActualKeys(t *testing.T) {
	actual := corev1.ResourceRequirements{
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:              resource.MustParse("1"),
			corev1.ResourceMemory:           resource.MustParse("1Gi"),
			corev1.ResourceEphemeralStorage: resource.MustParse("1Gi"),
		},
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:              resource.MustParse("500m"),
			corev1.ResourceMemory:           resource.MustParse("512Mi"),
			corev1.ResourceEphemeralStorage: resource.MustParse("1Gi"),
		},
	}
	desired := &corev1.ResourceRequirements{
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("1"),
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("512Mi"),
		},
	}

	if !resourcesMatch(actual, desired) {
		t.Fatal("expected resources with extra actual ephemeral-storage keys to match")
	}

	desired.Requests[corev1.ResourceMemory] = resource.MustParse("1Gi")
	if resourcesMatch(actual, desired) {
		t.Fatal("expected differing desired memory request to fail")
	}
}

func TestTolerationsMatchIgnoresExtraActualTolerations(t *testing.T) {
	actual := []corev1.Toleration{
		{
			Key:      "kubernetes.io/arch",
			Operator: corev1.TolerationOpEqual,
			Value:    "amd64",
			Effect:   corev1.TaintEffectNoSchedule,
		},
	}

	if !tolerationsMatch(actual, nil) {
		t.Fatal("expected extra actual tolerations to match empty desired tolerations")
	}

	desired := []corev1.Toleration{
		{
			Key:      "workload",
			Operator: corev1.TolerationOpEqual,
			Value:    "mcp",
			Effect:   corev1.TaintEffectNoSchedule,
		},
	}
	if tolerationsMatch(actual, desired) {
		t.Fatal("expected missing desired toleration to fail")
	}

	actual = append(actual, desired[0])
	if !tolerationsMatch(actual, desired) {
		t.Fatal("expected desired toleration plus extra actual toleration to match")
	}
}

func newTestKubernetesBackend(t *testing.T, objs ...kclient.Object) *kubernetesBackend {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme() error = %v", err)
	}

	clientBuilder := fake.NewClientBuilder().WithScheme(scheme)
	if len(objs) > 0 {
		clientBuilder = clientBuilder.WithObjects(objs...)
	}

	return &kubernetesBackend{
		baseImage:    "ghcr.io/obot-platform/mmmcp:main",
		mcpNamespace: "obot-mcp",
		obotClient:   clientBuilder.Build(),
	}
}

func testK8sServerConfig() ServerConfig {
	return ServerConfig{
		Runtime:              types.RuntimeContainerized,
		MCPServerName:        "test-server",
		MCPServerDisplayName: "Test Server",
		UserID:               "user-1",
		OwnerUserID:          "user-2",
		ContainerImage:       "ghcr.io/obot-platform/mcp-images/stdio-wrapper:main",
		ContainerPort:        8080,
		ContainerPath:        "/mcp",
		Command:              "server",
		Args:                 []string{"run"},
	}
}

func findSecret(t *testing.T, objs []kclient.Object, secretName string) *corev1.Secret {
	t.Helper()

	for _, obj := range objs {
		secret, ok := obj.(*corev1.Secret)
		if ok && secret.Name == secretName {
			return secret
		}
	}

	t.Fatalf("secret %q not found", secretName)
	return nil
}

func findService(t *testing.T, objs []kclient.Object, serviceName string) *corev1.Service {
	t.Helper()

	for _, obj := range objs {
		service, ok := obj.(*corev1.Service)
		if ok && service.Name == serviceName {
			return service
		}
	}

	t.Fatalf("service %q not found", serviceName)
	return nil
}

func findDeployment(t *testing.T, objs []kclient.Object, deploymentName string) *appsv1.Deployment {
	t.Helper()

	for _, obj := range objs {
		dep, ok := obj.(*appsv1.Deployment)
		if ok && dep.Name == deploymentName {
			return dep
		}
	}

	t.Fatalf("deployment %q not found", deploymentName)
	return nil
}

func findContainer(t *testing.T, deployment *appsv1.Deployment, containerName string) corev1.Container {
	t.Helper()

	for _, container := range deployment.Spec.Template.Spec.Containers {
		if container.Name == containerName {
			return container
		}
	}

	t.Fatalf("container %q not found", containerName)
	return corev1.Container{}
}

func assertServicePort(t *testing.T, service *corev1.Service, portName string, port int32, targetPort intstr.IntOrString) {
	t.Helper()

	for _, servicePort := range service.Spec.Ports {
		if servicePort.Name == portName {
			if servicePort.Port != port {
				t.Fatalf("service port %q port = %d, want %d", portName, servicePort.Port, port)
			}
			if servicePort.TargetPort != targetPort {
				t.Fatalf("service port %q targetPort = %v, want %v", portName, servicePort.TargetPort, targetPort)
			}
			return
		}
	}

	t.Fatalf("service port %q not found", portName)
}

func assertImagePullSecrets(t *testing.T, dep *appsv1.Deployment, expected []string) {
	t.Helper()

	actual := make([]string, 0, len(dep.Spec.Template.Spec.ImagePullSecrets))
	for _, ref := range dep.Spec.Template.Spec.ImagePullSecrets {
		actual = append(actual, ref.Name)
	}

	if strings.Join(actual, ",") != strings.Join(expected, ",") {
		t.Fatalf("image pull secrets = %v, want %v", actual, expected)
	}
}

func TestAdditionalDeploymentRequests(t *testing.T) {
	k := newTestKubernetesBackend(t)
	containerized := testK8sServerConfig()
	npx := testK8sServerConfig()
	npx.Runtime = types.RuntimeNPX

	tests := []struct {
		name           string
		desired        *appsv1.Deployment
		existing       *appsv1.Deployment
		expectedMemory string
		expectedCPU    string
	}{
		{
			name:           "new deployment needs full request",
			desired:        testDeployment(t, k, withTestRequests(containerized, "2Gi", "1")),
			existing:       nil,
			expectedMemory: "2Gi",
			expectedCPU:    "1",
		},
		{
			name:           "unchanged deployment needs nothing",
			desired:        simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "2Gi", "1"))),
			existing:       withPods(simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "2Gi", "1")))),
			expectedMemory: "0",
			expectedCPU:    "0",
		},
		{
			name:           "unchanged npx deployment with probe needs nothing",
			desired:        simulateServerDefaults(testDeployment(t, k, withTestRequests(npx, "2Gi", "1"))),
			existing:       withPods(simulateServerDefaults(testDeployment(t, k, withTestRequests(npx, "2Gi", "1")))),
			expectedMemory: "0",
			expectedCPU:    "0",
		},
		{
			name:           "unchanged deployment without pods needs full request",
			desired:        simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "2Gi", "1"))),
			existing:       simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "2Gi", "1"))),
			expectedMemory: "2Gi",
			expectedCPU:    "1",
		},
		{
			name:           "unchanged deployment with stuck rollout needs full request",
			desired:        simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "2Gi", "1"))),
			existing:       withStuckRollout(withPods(simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "2Gi", "1"))))),
			expectedMemory: "2Gi",
			expectedCPU:    "1",
		},
		{
			name:           "unchanged deployment with unobserved spec needs full request",
			desired:        simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "2Gi", "1"))),
			existing:       withUnobservedSpec(withPods(simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "2Gi", "1"))))),
			expectedMemory: "2Gi",
			expectedCPU:    "1",
		},
		{
			name:           "changed rolling update deployment needs full request",
			desired:        simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "3Gi", "1"))),
			existing:       withPods(simulateServerDefaults(testDeployment(t, k, withTestRequests(containerized, "2Gi", "1")))),
			expectedMemory: "3Gi",
			expectedCPU:    "1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			memory, cpu := additionalDeploymentRequests(tt.desired, tt.existing)
			assertRequests(t, memory, cpu, tt.expectedMemory, tt.expectedCPU)
		})
	}
}

func TestAdditionalRequestsForDeploy(t *testing.T) {
	npx := withTestRequests(testK8sServerConfig(), "2Gi", "1")
	npx.Runtime = types.RuntimeNPX

	tests := []struct {
		name           string
		existing       bool
		dryRunErr      error
		getErr         error
		expectedMemory string
		expectedCPU    string
	}{
		{
			name:           "no existing deployment needs full request",
			existing:       false,
			expectedMemory: "2Gi",
			expectedCPU:    "1",
		},
		{
			name:           "unchanged existing deployment compared with server defaults needs nothing",
			existing:       true,
			expectedMemory: "0",
			expectedCPU:    "0",
		},
		{
			name:           "failed dry run needs full request",
			existing:       true,
			dryRunErr:      errors.New("dry run failed"),
			expectedMemory: "2Gi",
			expectedCPU:    "1",
		},
		{
			name:           "failed get needs full request",
			existing:       true,
			getErr:         errors.New("get failed"),
			expectedMemory: "2Gi",
			expectedCPU:    "1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := newTestKubernetesBackend(t)
			desired := testDeployment(t, k, npx)

			scheme := runtime.NewScheme()
			if err := appsv1.AddToScheme(scheme); err != nil {
				t.Fatalf("AddToScheme() error = %v", err)
			}
			builder := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c kclient.WithWatch, key kclient.ObjectKey, obj kclient.Object, opts ...kclient.GetOption) error {
					if tt.getErr != nil {
						return tt.getErr
					}
					return c.Get(ctx, key, obj, opts...)
				},
				// The fake client doesn't apply server-side defaults, so simulate them on dry-run updates.
				Update: func(ctx context.Context, c kclient.WithWatch, obj kclient.Object, opts ...kclient.UpdateOption) error {
					if !slices.ContainsFunc(opts, func(o kclient.UpdateOption) bool { return o == kclient.DryRunAll }) {
						return c.Update(ctx, obj, opts...)
					}
					if tt.dryRunErr != nil {
						return tt.dryRunErr
					}
					dep := obj.(*appsv1.Deployment)
					simulateServerDefaults(dep).DeepCopyInto(dep)
					return nil
				},
			})
			if tt.existing {
				builder = builder.WithObjects(withPods(simulateServerDefaults(testDeployment(t, k, npx))))
			}
			k.client = builder.Build()

			memory, cpu := k.additionalRequestsForDeploy(t.Context(), desired)
			assertRequests(t, memory, cpu, tt.expectedMemory, tt.expectedCPU)
		})
	}
}

func testDeployment(t *testing.T, k *kubernetesBackend, server ServerConfig) *appsv1.Deployment {
	t.Helper()

	objs, err := k.k8sObjects(t.Context(), server)
	if err != nil {
		t.Fatalf("k8sObjects() error = %v", err)
	}
	for _, obj := range objs {
		if dep, ok := obj.(*appsv1.Deployment); ok {
			return dep
		}
	}
	t.Fatal("deployment not found")
	return nil
}

func withTestRequests(server ServerConfig, memory, cpu string) ServerConfig {
	server.Resources = &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse(memory),
			corev1.ResourceCPU:    resource.MustParse(cpu),
		},
	}
	return server
}

// simulateServerDefaults mimics fields the API server fills in when a deployment is stored.
func simulateServerDefaults(dep *appsv1.Deployment) *appsv1.Deployment {
	dep = dep.DeepCopy()
	if dep.Spec.Strategy.Type == "" {
		dep.Spec.Strategy.Type = appsv1.RollingUpdateDeploymentStrategyType
	}
	spec := &dep.Spec.Template.Spec
	spec.RestartPolicy = corev1.RestartPolicyAlways
	spec.DNSPolicy = corev1.DNSClusterFirst
	spec.TerminationGracePeriodSeconds = new(int64(30))
	for i := range spec.Containers {
		container := &spec.Containers[i]
		if container.ImagePullPolicy == "" {
			container.ImagePullPolicy = corev1.PullIfNotPresent
		}
		container.TerminationMessagePath = corev1.TerminationMessagePathDefault
		if probe := container.ReadinessProbe; probe != nil {
			probe.TimeoutSeconds = 1
			probe.PeriodSeconds = 10
			probe.SuccessThreshold = 1
			probe.FailureThreshold = 3
		}
	}
	return dep
}

// withPods marks the deployment as fully rolled out to its current pod template.
func withPods(dep *appsv1.Deployment) *appsv1.Deployment {
	dep.Generation = 1
	dep.Status.ObservedGeneration = 1
	dep.Status.Replicas = 1
	dep.Status.UpdatedReplicas = 1
	return dep
}

// withStuckRollout marks the deployment as having an old pod running but no pod for its current pod template.
func withStuckRollout(dep *appsv1.Deployment) *appsv1.Deployment {
	dep.Status.UpdatedReplicas = 0
	return dep
}

// withUnobservedSpec marks the deployment as having a spec the deployment controller hasn't observed yet.
func withUnobservedSpec(dep *appsv1.Deployment) *appsv1.Deployment {
	dep.Generation = dep.Status.ObservedGeneration + 1
	return dep
}

func assertRequests(t *testing.T, memory, cpu resource.Quantity, expectedMemory, expectedCPU string) {
	t.Helper()

	if memory.Cmp(resource.MustParse(expectedMemory)) != 0 {
		t.Fatalf("memory = %s, want %s", memory.String(), expectedMemory)
	}
	if cpu.Cmp(resource.MustParse(expectedCPU)) != 0 {
		t.Fatalf("cpu = %s, want %s", cpu.String(), expectedCPU)
	}
}
