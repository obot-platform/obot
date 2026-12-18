package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/obot-platform/nah/pkg/apply"
	"github.com/obot-platform/nah/pkg/name"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/imagepullsecrets"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/utils"
	"github.com/obot-platform/obot/pkg/wait"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ktypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// PSAPrivileged allows all pod configurations (no restrictions)
	PSAPrivileged PSAEnforceLevel = "privileged"
	// PSABaseline provides minimal restrictions that prevent known privilege escalations
	PSABaseline PSAEnforceLevel = "baseline"
	// PSARestricted heavily restricts pod configurations following security best practices
	PSARestricted PSAEnforceLevel = "restricted"

	// remoteDeploymentHash marks a deployment cache entry for a server last seen as remote or vMCP. It can never
	// equal a hosted server's hash (serverID + digest), so a hosted deploy always replaces it.
	remoteDeploymentHash = "remote"
)

var (
	remoteMemoryRequest     = resource.MustParse("100Mi")
	defaultMCPMemoryRequest = resource.MustParse("200Mi")
	defaultCPURequest       = resource.MustParse("10m")

	// ValidPSALevels contains all valid Pod Security Admission levels
	ValidPSALevels = []string{"privileged", "baseline", "restricted"}
)

// PSAEnforceLevel represents the Pod Security Admission enforce level
type PSAEnforceLevel string

type kubernetesBackend struct {
	clientset         *kubernetes.Clientset
	client            kclient.WithWatch
	cachedClient      kclient.WithWatch
	httpListenPort    int
	baseImage         string
	openAPIImage      string
	validationOptions ValidationOptions
	mcpNamespace      string
	mcpClusterDomain  string
	serviceFQDN       string
	imagePullSecrets  []string
	authEnabled       bool
	obotClient        kclient.Client
	deploymentCacheMu sync.RWMutex
	deploymentCache   map[string]*kubernetesDeploymentCacheEntry
}

type kubernetesDeploymentCacheEntry struct {
	hash    string
	podName string
	// hostHeader is the Host podName answered readiness to (see ServerConfig.HostHeader).
	hostHeader string
	// prunedScopes records the scopes whose leftover objects were pruned while the server was remote
	// (hash == remoteDeploymentHash). markRemotePruned adds to it after the entry is stored, so the entry is shared
	// safely through getDeploymentCache's pointer only because the set is a sync.Map. A pointer, so that entries
	// can be copied.
	prunedScopes *sync.Map
}

type podHealthCheckState struct {
	podUID                  ktypes.UID
	firstServiceUnavailable time.Time
}

func newKubernetesBackend(
	httpListenPort int,
	authEnabled bool,
	clientset *kubernetes.Clientset,
	client kclient.WithWatch,
	cachedClient kclient.WithWatch,
	obotClient kclient.WithWatch,
	opts Options,
	validationOptions ValidationOptions,
) backend {
	var serviceFQDN string
	if opts.ServiceName != "" && opts.ServiceNamespace != "" {
		serviceFQDN = fmt.Sprintf("%s.%s.svc.%s", opts.ServiceName, opts.ServiceNamespace, opts.MCPClusterDomain)
	}

	return &kubernetesBackend{
		clientset:         clientset,
		client:            client,
		cachedClient:      cachedClient,
		httpListenPort:    httpListenPort,
		baseImage:         opts.MCPBaseImage,
		openAPIImage:      opts.MCPOpenAPIImage,
		validationOptions: validationOptions,
		mcpNamespace:      opts.MCPNamespace,
		mcpClusterDomain:  opts.MCPClusterDomain,
		serviceFQDN:       serviceFQDN,
		authEnabled:       authEnabled,
		imagePullSecrets:  opts.MCPImagePullSecrets,
		obotClient:        obotClient,
		deploymentCache:   map[string]*kubernetesDeploymentCacheEntry{},
	}
}

func (k *kubernetesBackend) deployServer(ctx context.Context, server ServerConfig) error {
	// Generate the Kubernetes deployment objects.
	objs, err := k.k8sObjects(ctx, server)
	if err != nil {
		return fmt.Errorf("failed to generate kubernetes objects for server %s: %w", server.MCPServerName, err)
	}

	return k.deployServerObjects(ctx, server, objs)
}

func (k *kubernetesBackend) deployServerObjects(ctx context.Context, server ServerConfig, objs []kclient.Object) error {
	// Check capacity before deploying (fail-open if capacity can't be determined)
	if err := k.CheckCapacity(ctx, objs); err != nil {
		return err
	}

	// Cleanup old deployments if it exists. Notice the server.Scope as the owner sub-context,
	// which means that only objects with the same scope will be pruned.
	if err := apply.New(k.client).WithNamespace(k.mcpNamespace).WithOwnerSubContext(server.Scope).WithPruneTypes(
		new(corev1.Secret), new(appsv1.Deployment), new(corev1.Service), new(corev1.PersistentVolumeClaim),
	).Apply(ctx, nil, nil); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to cleanup old MCP deployment %s: %w", server.MCPServerName, err)
	}

	if err := apply.New(k.client).WithNamespace(k.mcpNamespace).WithOwnerSubContext(server.MCPServerName).WithPruneTypes(
		new(corev1.Secret), new(appsv1.Deployment), new(corev1.Service), new(corev1.PersistentVolumeClaim),
	).Apply(ctx, nil, objs...); err != nil {
		return fmt.Errorf("failed to create MCP deployment %s: %w", server.MCPServerName, err)
	}

	return nil
}

func (k *kubernetesBackend) ensureServerDeployment(ctx context.Context, server ServerConfig) (ServerConfig, error) {
	for i, component := range server.Components {
		component.URL = k.transformObotHostname(component.URL)
		server.Components[i] = component
	}

	for i, webhook := range server.Webhooks {
		webhook.URL = k.transformObotHostname(webhook.URL)
		server.Webhooks[i] = webhook
	}

	if DeploysNothing(server.Runtime) {
		if cached := k.getDeploymentCache(server.MCPServerName); cached != nil && cached.hash == remoteDeploymentHash {
			if _, ok := cached.prunedScopes.Load(server.Scope); ok {
				// The record is this replica's alone: another replica may have deployed the server as hosted since.
				// The informer cache answers without a LIST. Skip only when no Deployment is there; otherwise the
				// prune below removes it, since it has the same scope.
				var deployment appsv1.Deployment
				if err := k.cachedClient.Get(ctx, kclient.ObjectKey{Name: server.MCPServerName, Namespace: k.mcpNamespace}, &deployment); apierrors.IsNotFound(err) {
					return server, nil
				}
			}
		}
		// Remove any existing deployment for runtimes that deploy nothing: leftovers of the shim pods that remote
		// servers used to run behind, or of this server while it was hosted. Pruning lists every prune type
		// twice, so do it once per server and scope until the server is shut down or deployed as hosted.
		if err := k.deployServerObjects(ctx, server, nil); err != nil {
			return server, err
		}
		k.markRemotePruned(server.MCPServerName, server.Scope)
		return server, nil
	}
	// k8sObjects also resolves this image for direct deployServer calls.
	// Resolve it here so the deployment cache hashes the same image.
	if server.Runtime == types.RuntimeOpenAPI {
		server.ContainerImage = k.openAPIImage
	}

	// Also has the files so we update the dynamic files if we need to.
	serverConfigHash := serverID(server) + utils.Digest(server.Files)
	cachedDeployment := k.getDeploymentCache(server.MCPServerName)

	shouldDeploy := cachedDeployment == nil || cachedDeployment.hash != serverConfigHash
	if !shouldDeploy {
		var deployment appsv1.Deployment
		if err := k.cachedClient.Get(ctx, kclient.ObjectKey{Name: server.MCPServerName, Namespace: k.mcpNamespace}, &deployment); apierrors.IsNotFound(err) {
			shouldDeploy = true
		} else if err != nil {
			return ServerConfig{}, fmt.Errorf("failed to get deployment %s: %w", server.MCPServerName, err)
		} else if server.SystemMCPServer {
			// System servers reconcile platform settings automatically, even on a deployment cache hit.
			settings, err := k.readK8sSettings(ctx)
			if err != nil && !apierrors.IsNotFound(err) {
				return ServerConfig{}, fmt.Errorf("failed to get Kubernetes settings: %w", err)
			}
			if err := k.applyDeploymentSettings(ctx, server, settings, true); err != nil {
				return ServerConfig{}, err
			}
		}
	}

	if shouldDeploy {
		if err := validateDeployment(ctx, server, k.validationOptions); err != nil {
			return ServerConfig{}, err
		}

		slog.Info("Triggering redeploy for MCP server", "mcpServerName", server.MCPServerName)
		objs, err := k.k8sObjects(ctx, server)
		if err != nil {
			return ServerConfig{}, fmt.Errorf("failed to generate kubernetes objects for server %s: %w", server.MCPServerName, err)
		}

		if err := k.deployServerObjects(ctx, server, objs); err != nil {
			return ServerConfig{}, err
		}
	}

	u := fmt.Sprintf("http://%s.%s.svc.%s", server.MCPServerName, k.mcpNamespace, k.mcpClusterDomain)
	var previousPodName, previousHostHeader string
	if cachedDeployment != nil {
		previousPodName, previousHostHeader = cachedDeployment.podName, cachedDeployment.hostHeader
	}

	podName, hostHeader, err := k.updatedMCPPodName(ctx, u, server.MCPServerName, server, previousPodName, previousHostHeader)
	if err != nil {
		return ServerConfig{}, err
	}

	k.setDeploymentCache(server.MCPServerName, kubernetesDeploymentCacheEntry{
		hash:       serverConfigHash,
		podName:    podName,
		hostHeader: hostHeader,
	})

	fullURL := fmt.Sprintf("%s/%s", u, strings.TrimPrefix(server.ContainerPath, "/"))

	// Use the pod name as the scope, so we get a new session if the pod restarts. MCP sessions aren't persistent on the server side.
	return ServerConfig{
		URL:                     fullURL,
		Internal:                true,
		HostHeader:              hostHeader,
		MCPServerName:           server.MCPServerName,
		Audiences:               server.Audiences,
		AuditLogMetadata:        server.AuditLogMetadata,
		MCPServerNamespace:      server.MCPServerNamespace,
		MCPServerDisplayName:    server.MCPServerDisplayName,
		Scope:                   podName,
		UserID:                  server.UserID,
		OwnerUserID:             server.OwnerUserID,
		Runtime:                 types.RuntimeRemote,
		ContainerPort:           server.ContainerPort,
		ContainerPath:           server.ContainerPath,
		PassthroughHeaderNames:  server.PassthroughHeaderNames,
		Headers:                 server.hostedConnectionHeaders(),
		InjectObotHeaders:       server.hostedConnectionObotHeaders(),
		PassthroughHeaderValues: server.PassthroughHeaderValues,
		StartupTimeout:          server.StartupTimeout,
		Webhooks:                server.Webhooks,
	}, nil
}

func (k *kubernetesBackend) getServerDetails(ctx context.Context, id string) (types.MCPServerDetails, error) {
	var deployment appsv1.Deployment
	if err := k.cachedClient.Get(ctx, kclient.ObjectKey{Name: id, Namespace: k.mcpNamespace}, &deployment); err != nil {
		if apierrors.IsNotFound(err) {
			return types.MCPServerDetails{}, ErrServerNotRunning
		}

		return types.MCPServerDetails{}, fmt.Errorf("failed to get deployment %s: %w", id, err)
	}

	var (
		lastRestart types.Time
		pods        corev1.PodList
		podEvents   []corev1.Event
	)
	if err := k.cachedClient.List(ctx, &pods, kclient.InNamespace(k.mcpNamespace), kclient.MatchingLabels(deployment.Spec.Selector.MatchLabels)); err != nil {
		return types.MCPServerDetails{}, fmt.Errorf("failed to get pods: %w", err)
	}

	for _, pod := range pods.Items {
		if pod.Status.Phase == corev1.PodRunning {
			lastRestart = types.Time{Time: pod.CreationTimestamp.Time}
		}

		var eventList corev1.EventList
		if err := k.client.List(ctx, &eventList, kclient.InNamespace(k.mcpNamespace), kclient.MatchingFieldsSelector{
			Selector: fields.SelectorFromSet(map[string]string{
				"involvedObject.kind":      "Pod",
				"involvedObject.name":      pod.Name,
				"involvedObject.namespace": pod.Namespace,
			}),
		}); err != nil {
			return types.MCPServerDetails{}, fmt.Errorf("failed to get events: %w", err)
		}

		podEvents = append(podEvents, eventList.Items...)
	}

	var deploymentEvents corev1.EventList
	if err := k.client.List(ctx, &deploymentEvents, kclient.InNamespace(k.mcpNamespace), kclient.MatchingFieldsSelector{
		Selector: fields.SelectorFromSet(map[string]string{
			"involvedObject.kind":      "Deployment",
			"involvedObject.name":      deployment.Name,
			"involvedObject.namespace": deployment.Namespace,
		}),
	}); err != nil {
		return types.MCPServerDetails{}, fmt.Errorf("failed to get events: %w", err)
	}

	allEvents := append(deploymentEvents.Items, podEvents...)
	sort.Slice(allEvents, func(i, j int) bool {
		return allEvents[i].CreationTimestamp.Before(&allEvents[j].CreationTimestamp)
	})

	var mcpEvents []types.MCPServerEvent
	for _, event := range allEvents {
		mcpEvents = append(mcpEvents, types.MCPServerEvent{
			Time:         types.Time{Time: event.CreationTimestamp.Time},
			Reason:       event.Reason,
			Message:      event.Message,
			EventType:    event.Type,
			Action:       event.Action,
			Count:        event.Count,
			ResourceName: event.InvolvedObject.Name,
			ResourceKind: event.InvolvedObject.Kind,
		})
	}

	return types.MCPServerDetails{
		DeploymentName: deployment.Name,
		Namespace:      deployment.Namespace,
		LastRestart:    lastRestart,
		ReadyReplicas:  deployment.Status.ReadyReplicas,
		Replicas:       deployment.Status.Replicas,
		IsAvailable:    deployment.Status.ReadyReplicas > 0,
		Events:         mcpEvents,
	}, nil
}

func (k *kubernetesBackend) streamServerLogs(ctx context.Context, id string) (io.ReadCloser, error) {
	var deployment appsv1.Deployment
	if err := k.client.Get(ctx, kclient.ObjectKey{Name: id, Namespace: k.mcpNamespace}, &deployment); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("mcp server %s is not running", id)
		}

		return nil, fmt.Errorf("failed to get deployment %s: %w", id, err)
	}

	var pods corev1.PodList
	if err := k.client.List(ctx, &pods, kclient.InNamespace(k.mcpNamespace), kclient.MatchingLabels(deployment.Spec.Selector.MatchLabels)); err != nil {
		return nil, fmt.Errorf("failed to get pods: %w", err)
	}

	if len(pods.Items) == 0 {
		return nil, fmt.Errorf("no pods found for deployment %s", id)
	}

	tailLines := int64(100)
	logs, err := k.clientset.CoreV1().Pods(k.mcpNamespace).GetLogs(pods.Items[0].Name, &corev1.PodLogOptions{
		Follow:     true,
		Timestamps: true,
		TailLines:  &tailLines,
		Container:  "mcp",
	}).Stream(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get logs: %w", err)
	}

	return logs, nil
}

func (k *kubernetesBackend) remoteConfig(globalConfig RemoteMCPURLValidationConfig) (RemoteMCPURLValidationConfig, []string) {
	return globalConfig, []string{
		fmt.Sprintf("localhost:%d", k.httpListenPort),
		strings.TrimPrefix(k.serviceFQDN, "http://"), fmt.Sprintf("*.%s.svc.%s", k.mcpNamespace, k.mcpClusterDomain),
	}
}

// transformObotHostname replaces the host and port in a URL with the internal service FQDN.
func (k *kubernetesBackend) transformObotHostname(url string) string {
	if k.serviceFQDN == "" || url == "" {
		return url
	}

	// Parse the URL to extract the path
	_, rest, ok := strings.Cut(url, "://")
	if !ok {
		return url
	}

	// Find where the path starts (after host:port)
	_, path, ok := strings.Cut(rest, "/")
	if ok {
		path = "/" + path
	}

	// Reconstruct URL with service FQDN
	return fmt.Sprintf("http://%s%s", k.serviceFQDN, path)
}

func (k *kubernetesBackend) shutdownServer(ctx context.Context, id string, hardShutdown bool) error {
	prunedTypes := []kclient.Object{new(corev1.Secret), new(appsv1.Deployment), new(corev1.Service)}
	if hardShutdown {
		prunedTypes = append(prunedTypes, new(corev1.PersistentVolumeClaim))
	}
	if err := apply.New(k.client).WithNamespace(k.mcpNamespace).WithOwnerSubContext(id).WithPruneTypes(prunedTypes...).Apply(ctx, nil, nil); err != nil {
		return fmt.Errorf("failed to delete MCP deployment %s: %w", id, err)
	}

	k.deleteDeploymentCache(id)

	return nil
}

func (k *kubernetesBackend) k8sObjects(ctx context.Context, server ServerConfig) ([]kclient.Object, error) {
	if server.Runtime == types.RuntimeOpenAPI {
		server.ContainerImage = k.openAPIImage
	}
	if DeploysNothing(server.Runtime) {
		return nil, nil
	}

	if !k.authEnabled {
		server.Audiences = nil
	}

	var (
		command  []string
		objs     = make([]kclient.Object, 0, 5)
		image    = k.baseImage
		args     = []string{"--listen", fmt.Sprintf(":%d", defaultContainerPort), "--config", "/config/mmmcp.yaml"}
		port     = defaultContainerPort
		portName = "mcp"

		annotations = map[string]string{
			"mcp-server-display-name": server.MCPServerDisplayName,
			"mcp-server-scope":        server.MCPServerName,
			"mcp-user-id":             server.OwnerUserID,
		}

		fileMapping        = make(map[string]string, len(server.Files))
		secretEnvData      = make(map[string][]byte, len(server.Env)+10)
		secretVolumeData   = make(map[string][]byte, len(server.Files))
		nonDynamicFileData = make(map[string][]byte, len(server.Files))
		headerData         = make(map[string][]byte, len(server.Headers))
		metaEnv            = make([]string, 0, len(server.Env)+len(server.Files))
		err                error
	)

	if isHTTPContainerRuntime(server.Runtime) {
		port = server.ContainerPort
	}

	for _, file := range server.Files {
		filename := fmt.Sprintf("%s-%s", server.MCPServerName, file.EnvKey)
		secretVolumeData[filename] = []byte(file.Data)
		if !file.Dynamic {
			nonDynamicFileData[filename] = []byte(file.Data)
		}
		metaEnv = append(metaEnv, file.EnvKey)
		secretEnvData[file.EnvKey] = []byte("/files/" + filename)
		fileMapping[file.EnvKey] = "/files/" + filename
	}
	// Kubernetes limits the combined data of a Secret, not each individual file.
	var mountedFileBytes int
	for _, data := range secretVolumeData {
		mountedFileBytes += len(data)
	}
	if mountedFileBytes > corev1.MaxSecretSize {
		return nil, fmt.Errorf("combined mounted files exceed Kubernetes' 1 MiB Secret limit")
	}

	objs = append(objs, &corev1.Secret{
		Name:        name.SafeConcatName(server.MCPServerName, "mcp", "files"),
		Namespace:   k.mcpNamespace,
		Annotations: annotations,
		Data:        secretVolumeData,
	})

	for _, env := range server.Env {
		k, v, ok := strings.Cut(env, "=")
		if ok {
			metaEnv = append(metaEnv, k)
			secretEnvData[k] = []byte(v)
		}
	}
	for _, header := range server.Headers {
		k, v, ok := strings.Cut(header, "=")
		if ok {
			headerData[k] = []byte(v)
		}
	}

	if len(server.Args) > 0 {
		// Copy the args to avoid modifying the original slice.
		args := make([]string, len(server.Args))
		for i, arg := range server.Args {
			args[i] = expandEnvVars(arg, fileMapping, nil)
		}

		server.Args = args
	}

	secretEnvData["MMMCP_META_ENV"] = []byte(strings.Join(metaEnv, ","))

	// Resolved secretBinding values are merged into secretEnvData by the
	// caller (sm.ServerToServerConfig), so any rotation naturally bumps
	// this revision via utils.Digest(secretEnvData) - no separate term
	// needed.
	hashInput := map[string]any{
		"command":       server.Command,
		"args":          server.Args,
		"files":         nonDynamicFileData,
		"secretEnvData": secretEnvData,
		"headers":       headerData,
	}
	annotations["obot-revision"] = utils.Digest(hashInput)

	// Fetch K8s settings
	k8sSettings := k.getK8sSettings(ctx)

	mcpResources := mcpContainerResources(
		server.Resources,
		server.Runtime,
		k8sSettings,
	)

	effectiveImagePullSecrets, err := k.effectiveImagePullSecretNames(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get effective image pull secrets: %w", err)
	}

	annotations["obot.ai/k8s-settings-hash"] = ComputeK8sSettingsHash(
		k8sSettings,
		server.Resources,
		server.Runtime,
		effectiveImagePullSecrets,
	)

	// Get PSA enforce level for security context decisions
	psaLevel := GetPSAEnforceLevelFromSpec(k8sSettings)

	containers := make([]corev1.Container, 0, 1)

	if isHTTPContainerRuntime(server.Runtime) {
		if server.Command != "" {
			command = []string{expandEnvVars(server.Command, fileMapping, nil)}
		}

		image = expandEnvVars(server.ContainerImage, fileMapping, nil)
		args = server.Args
	}

	objs = append(objs, &corev1.Secret{
		Name:        name.SafeConcatName(server.MCPServerName, "mcp", "config"),
		Namespace:   k.mcpNamespace,
		Annotations: annotations,
		Data:        secretEnvData,
	})

	volumeMounts := []corev1.VolumeMount{
		{
			Name:      "files",
			MountPath: "/files",
		},
	}

	// This is the "real" MCP container.
	containers = append(containers, corev1.Container{
		Name:            "mcp",
		Image:           image,
		ImagePullPolicy: corev1.PullAlways,
		Ports: []corev1.ContainerPort{{
			Name:          portName,
			ContainerPort: int32(port),
		}},
		Resources:       mcpResources,
		SecurityContext: getContainerSecurityContext(psaLevel),
		Command:         command,
		Args:            args,
		EnvFrom: []corev1.EnvFromSource{{
			SecretRef: &corev1.SecretEnvSource{
				Name: name.SafeConcatName(server.MCPServerName, "mcp", "config"),
			},
		}},
		VolumeMounts: volumeMounts,
	})

	dep := &appsv1.Deployment{
		Name:        server.MCPServerName,
		Namespace:   k.mcpNamespace,
		Annotations: annotations,
		Labels: map[string]string{
			"app":         server.MCPServerName,
			"mcp-user-id": server.OwnerUserID,
		},
		Spec: appsv1.DeploymentSpec{
			ProgressDeadlineSeconds: new(int32(server.StartupTimeout.Seconds())),
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": server.MCPServerName,
				},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: annotations,
					Labels: map[string]string{
						"app":         server.MCPServerName,
						"mcp-user-id": server.OwnerUserID,
					},
				},
				Spec: corev1.PodSpec{
					Affinity:         k8sSettings.Affinity,
					Tolerations:      k8sSettings.Tolerations,
					RuntimeClassName: k8sSettings.RuntimeClassName,
					SecurityContext:  getPodSecurityContext(psaLevel),
					Volumes: func() []corev1.Volume {
						volumes := []corev1.Volume{
							{
								Name: "files",
								Secret: &corev1.SecretVolumeSource{
									SecretName: name.SafeConcatName(server.MCPServerName, "mcp", "files"),
								},
							},
						}

						if !isHTTPContainerRuntime(server.Runtime) {
							volumes = append(volumes, corev1.Volume{
								Name: "run-file",
								Secret: &corev1.SecretVolumeSource{
									SecretName: name.SafeConcatName(server.MCPServerName, "mcp", "run"),
								},
							})
						}

						return volumes
					}(),
					Containers: containers,
				},
			},
		},
	}

	objs = append(objs, dep)

	if !isHTTPContainerRuntime(server.Runtime) {
		// Configure mmmcp to expose the command-based MCP server over HTTP.
		mmmcpFileString, err := constructMCPServerMMMCPYAML(server, secretEnvData)
		if err != nil {
			return nil, fmt.Errorf("failed to construct mmmcp.yaml: %w", err)
		}

		objs = append(objs, &corev1.Secret{
			Name:        name.SafeConcatName(server.MCPServerName, "mcp", "run"),
			Namespace:   k.mcpNamespace,
			Annotations: annotations,
			Data: map[string][]byte{
				"mmmcp.yaml": mmmcpFileString,
			},
		})

		dep.Spec.Template.Spec.Containers[len(containers)-1].VolumeMounts = append(dep.Spec.Template.Spec.Containers[len(containers)-1].VolumeMounts, corev1.VolumeMount{
			Name:      "run-file",
			MountPath: "/config",
			ReadOnly:  true,
		})

		dep.Spec.Template.Spec.Containers[len(containers)-1].ReadinessProbe = &corev1.Probe{
			TCPSocket: &corev1.TCPSocketAction{
				Port: intstr.FromInt(port),
			},
		}
	} else if server.Runtime == types.RuntimeOpenAPI {
		dep.Spec.Template.Spec.Containers[len(containers)-1].ReadinessProbe = &corev1.Probe{
			HTTPGet: &corev1.HTTPGetAction{
				Path: server.HealthzPath,
				Port: intstr.FromInt(port),
			},
		}
	}

	for _, secret := range effectiveImagePullSecrets {
		dep.Spec.Template.Spec.ImagePullSecrets = append(dep.Spec.Template.Spec.ImagePullSecrets, corev1.LocalObjectReference{Name: secret})
	}

	servicePorts := []corev1.ServicePort{
		{
			Name:       "http",
			Port:       80,
			TargetPort: intstr.FromString(portName),
		},
	}
	if isHTTPContainerRuntime(server.Runtime) {
		// For HTTP container runtimes, expose the MCP server port for health checks.
		servicePorts = append(servicePorts, corev1.ServicePort{
			Name:       "mcp",
			Port:       8080,
			TargetPort: intstr.FromString(portName),
		})
	}

	objs = append(objs, &corev1.Service{
		Name:        server.MCPServerName,
		Namespace:   k.mcpNamespace,
		Annotations: annotations,
		Spec: corev1.ServiceSpec{
			Ports: servicePorts,
			Selector: map[string]string{
				"app": server.MCPServerName,
			},
			Type: corev1.ServiceTypeClusterIP,
		},
	})

	if server.ToolPreview {
		for _, obj := range objs {
			obj.SetLabels(withToolPreviewLabel(obj.GetLabels()))
		}
		dep.Spec.Template.Labels = withToolPreviewLabel(dep.Spec.Template.Labels)
	}

	return objs, nil
}

func withToolPreviewLabel(labels map[string]string) map[string]string {
	if labels == nil {
		labels = map[string]string{}
	}
	labels[ToolPreviewLabel] = "true"
	return labels
}

// listToolPreviewServers finds tool preview servers by every kind of object a server is made of, not
// only Deployments: an Obot restart while a server's objects are being applied or pruned can leave its
// Secrets or Service behind without a Deployment. Objects are grouped by the server they belong to,
// which apply records in the owner sub-context annotation, and a server is as old as its oldest object.
func (k *kubernetesBackend) listToolPreviewServers(ctx context.Context) ([]toolPreviewServer, error) {
	created := map[string]time.Time{}
	for _, gvk := range []schema.GroupVersionKind{
		appsv1.SchemeGroupVersion.WithKind("DeploymentList"),
		corev1.SchemeGroupVersion.WithKind("ServiceList"),
		corev1.SchemeGroupVersion.WithKind("SecretList"),
	} {
		// Metadata is all the sweep needs, and it keeps Secret data out of the response. Unlabelled
		// previews from earlier releases are only recognisable by name, so the list is not filtered.
		var objs metav1.PartialObjectMetadataList
		objs.SetGroupVersionKind(gvk)
		if err := k.client.List(ctx, &objs, kclient.InNamespace(k.mcpNamespace)); err != nil {
			return nil, fmt.Errorf("failed to list %s to find tool preview servers: %w", gvk.Kind, err)
		}

		for _, obj := range objs.Items {
			name := obj.Annotations[apply.LabelSubContext]
			if name == "" || !isToolPreviewServer(name, obj.Labels) {
				continue
			}
			if oldest, ok := created[name]; !ok || obj.CreationTimestamp.Time.Before(oldest) {
				created[name] = obj.CreationTimestamp.Time
			}
		}
	}

	servers := make([]toolPreviewServer, 0, len(created))
	for name, t := range created {
		servers = append(servers, toolPreviewServer{
			Name:    name,
			Created: t,
		})
	}
	slices.SortFunc(servers, func(a, b toolPreviewServer) int { return strings.Compare(a.Name, b.Name) })
	return servers, nil
}

// getNewestPod returns the most recently created non-terminating pod.
func getNewestPod(pods []corev1.Pod) (*corev1.Pod, error) {
	var newest *corev1.Pod
	for i := range pods {
		if !pods[i].DeletionTimestamp.IsZero() {
			continue
		}
		if newest == nil || pods[i].CreationTimestamp.After(newest.CreationTimestamp.Time) {
			newest = &pods[i]
		}
	}
	if newest == nil {
		return nil, fmt.Errorf("no non-terminating pods found")
	}

	return newest, nil
}

// analyzePodStatus examines a pod's status to determine if we should retry waiting for it
// or if we should fail immediately. Returns (shouldRetry, error).
func analyzePodStatus(ctx context.Context, pod *corev1.Pod, server ServerConfig, health *podHealthCheckState) (bool, error) {
	return analyzePodStatusWithClient(ctx, pod, server, &http.Client{Timeout: time.Second}, health)
}

func analyzePodStatusWithClient(ctx context.Context, pod *corev1.Pod, server ServerConfig, client *http.Client, health *podHealthCheckState) (bool, error) {
	if health.podUID != pod.UID {
		*health = podHealthCheckState{podUID: pod.UID}
	}
	// Check pod phase first
	switch pod.Status.Phase {
	case corev1.PodFailed:
		return false, fmt.Errorf("%w: pod is in Failed phase: %s", ErrHealthCheckTimeout, pod.Status.Message)
	case corev1.PodSucceeded:
		// This shouldn't happen for a long-running deployment, but if it does, it's an error
		return false, fmt.Errorf("%w: pod succeeded and exited", ErrHealthCheckTimeout)
	case corev1.PodUnknown:
		return false, fmt.Errorf("%w: pod is in Unknown phase", ErrHealthCheckTimeout)
	}

	// Check pod conditions for scheduling issues
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse {
			// Pod can't be scheduled - check if it's a transient issue
			if cond.Reason == corev1.PodReasonUnschedulable {
				// Unschedulable could be transient (e.g., waiting for autoscaler)
				return true, fmt.Errorf("%w: pod unschedulable: %s", ErrPodSchedulingFailed, cond.Message)
			}
		}
	}

	for _, cs := range pod.Status.ContainerStatuses {
		// Check if container is waiting
		if cs.State.Waiting != nil {
			waiting := cs.State.Waiting
			switch waiting.Reason {
			// Transient/recoverable states - should retry
			case "ContainerCreating", "PodInitializing":
				return true, fmt.Errorf("container %s is %s", cs.Name, waiting.Reason)

			// Image pull states - need to check if it's temporary or permanent
			case "ImagePullBackOff", "ErrImagePull":
				// ImagePullBackOff can be transient (network issues) but also permanent (bad image)
				// We'll treat it as retryable for now, but it will eventually hit max retries
				return true, fmt.Errorf("%w: container %s: %s - %s", ErrImagePullFailed, cs.Name, waiting.Reason, waiting.Message)

			// Permanent failures - should not retry
			case "CrashLoopBackOff":
				return false, fmt.Errorf("%w: container %s is in CrashLoopBackOff: %s", ErrPodCrashLoopBackOff, cs.Name, waiting.Message)
			case "InvalidImageName":
				return false, fmt.Errorf("%w: container %s has invalid image name: %s", ErrImagePullFailed, cs.Name, waiting.Message)
			case "CreateContainerConfigError", "CreateContainerError":
				return false, fmt.Errorf("%w: container %s failed to create: %s - %s", ErrPodConfigurationFailed, cs.Name, waiting.Reason, waiting.Message)
			case "RunContainerError":
				return false, fmt.Errorf("%w: container %s failed to run: %s", ErrPodConfigurationFailed, cs.Name, waiting.Message)
			}
		}

		// Check if container terminated with errors and has high restart count
		if cs.State.Terminated != nil && cs.State.Terminated.ExitCode != 0 {
			if cs.RestartCount > 3 {
				return false, fmt.Errorf("%w: container %s repeatedly crashing (exit code %d, %d restarts): %s",
					ErrPodCrashLoopBackOff, cs.Name, cs.State.Terminated.ExitCode, cs.RestartCount, cs.State.Terminated.Reason)
			}
		}
	}

	// Check if pod is being evicted
	if pod.Status.Reason == "Evicted" {
		return false, fmt.Errorf("%w: pod was evicted: %s", ErrPodSchedulingFailed, pod.Status.Message)
	}

	// Probe once so the deployment watch can observe a replacement pod after a transient failure.
	if pod.Status.PodIP != "" && (server.Runtime == types.RuntimeNPX || server.Runtime == types.RuntimeUVX) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s:%d%s", pod.Status.PodIP, defaultContainerPort, server.HealthzPath), http.NoBody)
		if err != nil {
			return false, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return true, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusServiceUnavailable {
			// Preserve older nanobot's permanent tool-discovery failure detection across watch callbacks.
			if health.firstServiceUnavailable.IsZero() {
				health.firstServiceUnavailable = time.Now()
			} else if time.Since(health.firstServiceUnavailable) > serviceUnavailableGracePeriod {
				return false, fmt.Errorf("%w: service unavailable: %s", ErrHealthCheckFailed, body)
			}
		} else {
			health.firstServiceUnavailable = time.Time{}
		}
		if resp.StatusCode == http.StatusInternalServerError {
			return false, fmt.Errorf("%w: internal server error: %s", ErrHealthCheckFailed, body)
		}
		if err != nil {
			return true, err
		}
	}
	// Default: pod is in Pending or Running but not ready yet - should retry
	return true, fmt.Errorf("pod in phase %s, waiting for containers to be ready", pod.Status.Phase)
}

// updatedMCPPodName also returns the Host the pod answered readiness to: previousHostHeader when the pod is unchanged
// and readiness is skipped.
func (k *kubernetesBackend) updatedMCPPodName(ctx context.Context, url, id string, server ServerConfig, previousPodName, previousHostHeader string) (string, string, error) {
	// Wait for the deployment to be ready, checking pod status on each update to fail fast on permanent errors.
	var (
		totalWatchDur time.Duration
		watchAttempt  int
		err           error
		lastErr       error
		health        podHealthCheckState
	)

	const watchTimeout = 5 * time.Second
	start := time.Now()
	for ; totalWatchDur < server.StartupTimeout; totalWatchDur, watchAttempt = time.Since(start), watchAttempt+1 {
		_, err := wait.For(ctx, k.client, &appsv1.Deployment{Name: id, Namespace: k.mcpNamespace},
			func(dep *appsv1.Deployment) (bool, error) {
				if dep.Generation == dep.Status.ObservedGeneration && dep.Status.Replicas == 1 && dep.Status.UpdatedReplicas == 1 && dep.Status.ReadyReplicas == 1 && dep.Status.AvailableReplicas == 1 {
					return true, nil
				}

				// Deployment not ready yet - check pod status for early failure detection.
				var pods corev1.PodList
				if listErr := k.client.List(ctx, &pods, &kclient.ListOptions{
					Namespace: k.mcpNamespace,
					LabelSelector: labels.SelectorFromSet(map[string]string{
						"app": id,
					}),
				}); listErr != nil {
					slog.Warn("failed to list MCP pods for status check", "id", id, "error", listErr)
					return false, nil // Keep waiting; listing failure is transient
				}

				if len(pods.Items) == 0 {
					return false, nil // No pods yet, keep waiting
				}

				newestPod, err := getNewestPod(pods.Items)
				if err != nil {
					return false, nil // Keep waiting
				}

				shouldRetry, podErr := analyzePodStatus(ctx, newestPod, server, &health)
				if !shouldRetry {
					// Permanent failure - return the error with the appropriate type already wrapped
					slog.Debug("pod in non-retryable state", "id", id, "attempt", watchAttempt+1, "error", podErr)
					return false, podErr
				}

				return false, nil // Keep waiting.
			},
			wait.Option{Timeout: min(watchTimeout, max(server.StartupTimeout-totalWatchDur, time.Second))},
		)
		if err == nil {
			break
		}

		// Errors from pod analysis or explicit deadlines are authoritative; retry only watch-level failures.
		if errors.Is(err, context.DeadlineExceeded) {
			return "", "", fmt.Errorf("%w: timeout waiting for deployment readiness", ErrHealthCheckTimeout)
		}
		if errors.Is(err, ErrHealthCheckTimeout) ||
			errors.Is(err, ErrPodCrashLoopBackOff) ||
			errors.Is(err, ErrImagePullFailed) ||
			errors.Is(err, ErrPodSchedulingFailed) ||
			errors.Is(err, ErrPodConfigurationFailed) ||
			errors.Is(err, ErrHealthCheckFailed) ||
			errors.Is(err, context.Canceled) {
			return "", "", err
		}

		lastErr = err
		slog.Debug("retrying MCP deployment watch after error", "id", id, "attempt", watchAttempt+1, "error", err)
	}
	if totalWatchDur >= server.StartupTimeout {
		return "", "", fmt.Errorf("%w after %d watch retries: %v", ErrHealthCheckTimeout, watchAttempt, lastErr)
	}

	// Deployment is ready. Get the pod name that is currently running.
	var (
		pods    corev1.PodList
		podName string
	)
	if err = k.client.List(ctx, &pods, &kclient.ListOptions{
		Namespace: k.mcpNamespace,
		LabelSelector: labels.SelectorFromSet(map[string]string{
			"app": id,
		}),
	}); err != nil {
		return "", "", fmt.Errorf("failed to list MCP pods: %w", err)
	}

	var newestCreatedTime metav1.Time
	for _, p := range pods.Items {
		if p.DeletionTimestamp.IsZero() && p.CreationTimestamp.After(newestCreatedTime.Time) && p.Status.Phase == corev1.PodRunning {
			podName = p.Name
			newestCreatedTime = p.CreationTimestamp
		}
	}

	if podName == "" {
		return "", "", fmt.Errorf("%w: deployment ready but no running pods found", ErrHealthCheckTimeout)
	}

	if podName == previousPodName {
		return podName, previousHostHeader, nil
	}

	hostHeader, err := ensureServerReady(ctx, url, server)
	if err != nil {
		return "", "", fmt.Errorf("failed to ensure MCP server is ready: %w", err)
	}

	return podName, hostHeader, nil
}

func (k *kubernetesBackend) getDeploymentCache(mcpServerName string) *kubernetesDeploymentCacheEntry {
	k.deploymentCacheMu.RLock()
	defer k.deploymentCacheMu.RUnlock()

	return k.deploymentCache[mcpServerName]
}

func (k *kubernetesBackend) setDeploymentCache(mcpServerName string, entry kubernetesDeploymentCacheEntry) {
	k.deploymentCacheMu.Lock()
	defer k.deploymentCacheMu.Unlock()

	k.deploymentCache[mcpServerName] = &entry
}

// markRemotePruned records that the leftover objects of a remote or vMCP server were pruned for scope. A hosted
// entry is replaced, since the server is no longer hosted.
func (k *kubernetesBackend) markRemotePruned(mcpServerName, scope string) {
	k.deploymentCacheMu.Lock()
	defer k.deploymentCacheMu.Unlock()

	cached := k.deploymentCache[mcpServerName]
	if cached == nil || cached.hash != remoteDeploymentHash {
		cached = &kubernetesDeploymentCacheEntry{hash: remoteDeploymentHash, prunedScopes: new(sync.Map)}
		k.deploymentCache[mcpServerName] = cached
	}
	// Under deploymentCacheMu, so the scope can't be added to an entry a hosted deploy has just replaced.
	cached.prunedScopes.Store(scope, struct{}{})
}

func (k *kubernetesBackend) deleteDeploymentCache(mcpServerName string) {
	k.deploymentCacheMu.Lock()
	defer k.deploymentCacheMu.Unlock()

	delete(k.deploymentCache, mcpServerName)
}

func mcpContainerResources(serverSpecificResources *corev1.ResourceRequirements, runtime types.Runtime, k8sSettings v1.K8sSettingsSpec) corev1.ResourceRequirements {
	maximums := EffectiveResourceMaximums(k8sSettings, ResourceMaximums{})
	return mcpContainerResourcesWithMaximums(serverSpecificResources, runtime, k8sSettings, maximums)
}

func mcpContainerResourcesWithMaximums(serverSpecificResources *corev1.ResourceRequirements, runtime types.Runtime, k8sSettings v1.K8sSettingsSpec, maximums ResourceMaximums) corev1.ResourceRequirements {
	defaults, implicitMemoryRequest := mcpContainerDefaultResources(runtime, k8sSettings)
	defaults = withImplicitResourceMaximums(defaults, implicitMemoryRequest, maximums)
	return withServerResourceOverrides(defaults, serverSpecificResources)
}

// mcpContainerDefaultResources returns the default resource block and whether
// its memory request came from a built-in fallback. Only built-in fallbacks are
// capped by ResourceMaximums; explicit K8s settings remain explicit and are
// validated separately.
func mcpContainerDefaultResources(runtime types.Runtime, k8sSettings v1.K8sSettingsSpec) (corev1.ResourceRequirements, bool) {
	if runtime == types.RuntimeRemote {
		return memoryRequestResources(remoteMemoryRequest), true
	}
	if k8sSettings.Resources != nil {
		return *k8sSettings.Resources, false
	}
	return memoryRequestResources(defaultMCPMemoryRequest), true
}

// withImplicitResourceMaximums lowers only implicit default requests to the
// configured maximums. It intentionally leaves explicit K8s settings and
// server-specific overrides alone so over-limit explicit values fail validation
// instead of being silently rewritten.
func withImplicitResourceMaximums(resources corev1.ResourceRequirements, implicitMemoryRequest bool, maximums ResourceMaximums) corev1.ResourceRequirements {
	result := *resources.DeepCopy()
	if implicitMemoryRequest && maximums.MemoryRequest != nil {
		if actual, ok := result.Requests[corev1.ResourceMemory]; ok && actual.Cmp(*maximums.MemoryRequest) > 0 {
			result.Requests[corev1.ResourceMemory] = *maximums.MemoryRequest
		}
	}
	return withDefaultCPURequest(result, maximums.CPURequest)
}

func EffectiveDefaultMCPResourceRequirements(k8sSettings v1.K8sSettingsSpec) corev1.ResourceRequirements {
	return mcpContainerResources(nil, types.RuntimeNPX, k8sSettings)
}

func withServerResourceOverrides(defaults corev1.ResourceRequirements, overrides *corev1.ResourceRequirements) corev1.ResourceRequirements {
	if overrides == nil || len(overrides.Requests) == 0 && len(overrides.Limits) == 0 {
		return defaults
	}

	result := *defaults.DeepCopy()
	if len(overrides.Requests) > 0 {
		if result.Requests == nil {
			result.Requests = corev1.ResourceList{}
		}
		maps.Copy(result.Requests, overrides.Requests)
	}
	if len(overrides.Limits) > 0 {
		if result.Limits == nil {
			result.Limits = corev1.ResourceList{}
		}
		maps.Copy(result.Limits, overrides.Limits)
	}

	return result
}

func memoryRequestResources(memory resource.Quantity) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: memory,
		},
	}
}

func withDefaultCPURequest(resources corev1.ResourceRequirements, maximum *resource.Quantity) corev1.ResourceRequirements {
	result := *resources.DeepCopy()
	if _, ok := result.Requests[corev1.ResourceCPU]; !ok {
		if result.Requests == nil {
			result.Requests = corev1.ResourceList{}
		}
		cpuRequest := defaultCPURequest
		if maximum != nil && cpuRequest.Cmp(*maximum) > 0 {
			cpuRequest = *maximum
		}
		result.Requests[corev1.ResourceCPU] = cpuRequest
	}
	return result
}

func (k *kubernetesBackend) restartServer(ctx context.Context, server ServerConfig) error {
	id := server.MCPServerName
	if id == "" {
		return fmt.Errorf("MCPServerName is required to restart server")
	}
	return k.applyDeploymentSettings(ctx, server, k.getK8sSettings(ctx), false)
}

func (k *kubernetesBackend) applyDeploymentSettings(ctx context.Context, server ServerConfig, k8sSettings v1.K8sSettingsSpec, onlyIfDrifted bool) error {
	id := server.MCPServerName
	effectiveImagePullSecrets, err := k.effectiveImagePullSecretNames(ctx)
	if err != nil {
		return fmt.Errorf("failed to get effective image pull secrets: %w", err)
	}

	// Compute K8s settings hash
	k8sSettingsHash := ComputeK8sSettingsHash(
		k8sSettings,
		server.Resources,
		server.Runtime,
		effectiveImagePullSecrets,
	)
	desiredResources := mcpContainerResources(
		server.Resources,
		server.Runtime,
		k8sSettings,
	)

	// Get PSA enforce level for security context decisions
	psaLevel := GetPSAEnforceLevelFromSpec(k8sSettings)

	// Retry patching up to 3 times to handle cases where:
	// 1. Strategic merge patch doesn't fully apply all changes (especially when combining resources and PSA settings)
	// 2. Conflict errors (409) occur due to concurrent updates by controllers
	const maxPatchRetries = 3
	var lastMismatchReason string
	for attempt := range maxPatchRetries {
		// Always re-fetch the deployment to get the latest state
		var deployment appsv1.Deployment
		if err := k.client.Get(ctx, kclient.ObjectKey{Name: id, Namespace: k.mcpNamespace}, &deployment); apierrors.IsNotFound(err) {
			// If the deployment isn't found, then just return and it will be created when needed.
			return nil
		} else if err != nil {
			return fmt.Errorf("failed to get deployment %s: %w", id, err)
		}

		if onlyIfDrifted && deployment.Annotations["obot.ai/k8s-settings-hash"] == k8sSettingsHash {
			return nil
		}

		matches, reason := k.deploymentSettingsMatch(&deployment, k8sSettings, psaLevel, desiredResources, effectiveImagePullSecrets)
		// Verification allows extra resources added by admission. On known drift, apply the settings
		// even if verification passes so that removed platform limits are cleared.
		if matches && !onlyIfDrifted {
			slog.Debug("deployment matches desired K8s settings", "deployment", id, "patchAttempts", attempt)
			// Settings match, now apply the hash to mark reconciliation complete
			if err := k.patchDeploymentHash(ctx, &deployment, k8sSettingsHash); err != nil {
				if apierrors.IsConflict(err) {
					slog.Debug("conflict patching hash for deployment, retrying", "deployment", id, "attempt", attempt+1)
					continue
				}
				return err
			}
			return nil
		}

		lastMismatchReason = reason
		slog.Debug("applying desired K8s settings to deployment", "deployment", id, "attempt", attempt+1, "reason", reason)

		// Build and apply the patch (without hash - hash is applied only after verification)
		if err := k.patchDeploymentWithK8sSettings(ctx, &deployment, k8sSettings, psaLevel, desiredResources, effectiveImagePullSecrets); err != nil {
			if apierrors.IsConflict(err) {
				slog.Debug("conflict patching deployment, retrying", "deployment", id, "attempt", attempt+1)
				continue
			}
			return err
		}

		// Re-fetch to verify the patch was applied correctly
		if err := k.client.Get(ctx, kclient.ObjectKey{Name: id, Namespace: k.mcpNamespace}, &deployment); err != nil {
			return fmt.Errorf("failed to get deployment %s after patch: %w", id, err)
		}

		// Verify the patch was applied correctly (check settings, not hash)
		if matches, reason = k.deploymentSettingsMatch(&deployment, k8sSettings, psaLevel, desiredResources, effectiveImagePullSecrets); matches {
			slog.Debug("deployment patched successfully with K8s settings", "deployment", id, "attempt", attempt+1)
			// Settings match, now apply the hash to mark reconciliation complete
			if err := k.patchDeploymentHash(ctx, &deployment, k8sSettingsHash); err != nil {
				if apierrors.IsConflict(err) {
					slog.Debug("conflict patching hash for deployment, retrying", "deployment", id, "attempt", attempt+1)
					continue
				}
				return err
			}
			return nil
		}

		lastMismatchReason = reason
		slog.Debug("deployment K8s settings patch incomplete", "deployment", id, "attempt", attempt+1, "reason", reason)

		slog.Debug("deployment retrying K8s settings patch after incomplete attempt", "deployment", id, "attempt", attempt+1)
	}

	// After max retries, settings still don't match. Don't update the hash so that
	// NeedsK8sUpdate flag remains set and another reconciliation will be triggered.
	slog.Warn("deployment failed to fully reconcile K8s settings, hash not updated", "deployment", id, "attempts", maxPatchRetries)
	if lastMismatchReason != "" {
		return fmt.Errorf("failed to fully apply K8s settings to deployment %s after %d attempts: %s", id, maxPatchRetries, lastMismatchReason)
	}
	return fmt.Errorf("failed to fully apply K8s settings to deployment %s after %d attempts", id, maxPatchRetries)
}

// patchDeploymentWithK8sSettings applies the K8s settings patch to the deployment
// Note: This does NOT update the hash annotation - that's done separately via patchDeploymentHash
// after verification passes, ensuring the hash only reflects successfully applied settings.
func (k *kubernetesBackend) patchDeploymentWithK8sSettings(ctx context.Context, deployment *appsv1.Deployment, k8sSettings v1.K8sSettingsSpec, psaLevel PSAEnforceLevel, desiredResources corev1.ResourceRequirements, imagePullSecretNames []string) error {
	// Build the patch with restart annotation (but not the hash - that comes after verification)
	podAnnotations := map[string]string{
		"kubectl.kubernetes.io/restartedAt": time.Now().Format(time.RFC3339),
	}

	// Build the patch structure
	templateSpec := make(map[string]any)
	patch := map[string]any{
		"spec": map[string]any{
			"template": map[string]any{
				"metadata": map[string]any{
					"annotations": podAnnotations,
				},
				"spec": templateSpec,
			},
		},
	}

	// Add affinity if present
	if k8sSettings.Affinity != nil {
		// Use $patch: replace to completely replace the affinity field
		// rather than merging with existing values. Only add the directive when the
		// deployment already has an affinity: strategic merge patch drops any map
		// containing a directive when the key is missing from the original object,
		// which would silently discard the desired affinity.
		affinityMap := map[string]any{}
		if deployment.Spec.Template.Spec.Affinity != nil {
			affinityMap["$patch"] = "replace"
		}

		// Set the actual affinity fields that are present
		if k8sSettings.Affinity.NodeAffinity != nil {
			affinityMap["nodeAffinity"] = k8sSettings.Affinity.NodeAffinity
		}
		if k8sSettings.Affinity.PodAffinity != nil {
			affinityMap["podAffinity"] = k8sSettings.Affinity.PodAffinity
		}
		if k8sSettings.Affinity.PodAntiAffinity != nil {
			affinityMap["podAntiAffinity"] = k8sSettings.Affinity.PodAntiAffinity
		}

		templateSpec["affinity"] = affinityMap
	} else {
		// Use $patch: delete to remove any existing affinity
		templateSpec["affinity"] = map[string]any{
			"$patch": "delete",
		}
	}

	// Add tolerations if present
	if len(k8sSettings.Tolerations) > 0 {
		// For tolerations (an array), setting the value directly will replace the entire array
		templateSpec["tolerations"] = k8sSettings.Tolerations
	} else {
		// Use $patch: delete to remove any existing tolerations
		templateSpec["tolerations"] = map[string]any{
			"$patch": "delete",
		}
	}

	imagePullSecretNames = imagepullsecrets.CleanSecretNames(imagePullSecretNames)
	imagePullSecretRefs := make([]map[string]any, 0, len(imagePullSecretNames)+1)
	imagePullSecretRefs = append(imagePullSecretRefs, map[string]any{"$patch": "replace"})
	for _, secretName := range imagePullSecretNames {
		imagePullSecretRefs = append(imagePullSecretRefs, map[string]any{"name": secretName})
	}
	templateSpec["imagePullSecrets"] = imagePullSecretRefs

	// Add runtimeClassName if present
	if k8sSettings.RuntimeClassName != nil && *k8sSettings.RuntimeClassName != "" {
		templateSpec["runtimeClassName"] = *k8sSettings.RuntimeClassName
	} else {
		// Use $patch: delete to remove any existing runtimeClassName
		// Note: For scalar fields, we set to nil to remove them in strategic merge patch
		templateSpec["runtimeClassName"] = nil
	}

	// Add pod-level security context based on PSA level
	podSecurityContextPatch := getPodSecurityContextPatch(psaLevel)
	if podSecurityContextPatch != nil {
		templateSpec["securityContext"] = podSecurityContextPatch
	} else {
		// Use $patch: delete to remove any existing security context for privileged mode
		templateSpec["securityContext"] = map[string]any{
			"$patch": "delete",
		}
	}

	// Get the container security context patch based on PSA level
	containerSecurityContextPatch := getContainerSecurityContextPatch(psaLevel)

	// Build container patches - we need to patch all possible containers
	// based on PSA compliance level
	containerPatches := []map[string]any{}

	// Build the mcp container patch
	mcpContainerPatch := map[string]any{
		"name": "mcp",
	}

	// Apply security context based on PSA level
	if containerSecurityContextPatch != nil {
		mcpContainerPatch["securityContext"] = containerSecurityContextPatch
	} else {
		// For privileged mode, remove security context
		mcpContainerPatch["securityContext"] = map[string]any{
			"$patch": "delete",
		}
	}

	// Use $patch: replace to completely replace the resources field.
	mcpContainerPatch["resources"] = resourcesPatch(desiredResources)
	containerPatches = append(containerPatches, mcpContainerPatch)

	// Patch webhook containers (any container that's not "mcp")
	for _, container := range deployment.Spec.Template.Spec.Containers {
		if container.Name == "mcp" {
			continue
		}

		containerPatch := map[string]any{
			"name": container.Name,
		}
		if containerSecurityContextPatch != nil {
			containerPatch["securityContext"] = containerSecurityContextPatch
		} else {
			containerPatch["securityContext"] = map[string]any{
				"$patch": "delete",
			}
		}
		containerPatches = append(containerPatches, containerPatch)
	}

	templateSpec["containers"] = containerPatches

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("failed to marshal patch: %w", err)
	}

	// Use StrategicMergePatchType to merge containers by name without requiring all fields
	if err := k.client.Patch(ctx, deployment, kclient.RawPatch(ktypes.StrategicMergePatchType, patchBytes)); err != nil {
		return fmt.Errorf("failed to patch deployment %s: %w", deployment.Name, err)
	}

	return nil
}

func resourcesPatch(resources corev1.ResourceRequirements) map[string]any {
	if len(resources.Limits) == 0 && len(resources.Requests) == 0 {
		// If no resources, return a delete patch to remove any existing resources
		return map[string]any{
			"$patch": "delete",
		}
	}

	// For non-empty resources, use replace to set the exact desired state
	resourcesMap := map[string]any{
		"$patch": "replace",
	}
	if len(resources.Limits) > 0 {
		resourcesMap["limits"] = resources.Limits
	}
	if len(resources.Requests) > 0 {
		resourcesMap["requests"] = resources.Requests
	}
	return resourcesMap
}

// deploymentSettingsMatch verifies that a deployment has the expected K8s settings applied
// This checks the actual settings (PSA, resources, runtimeClassName, affinity, tolerations) but NOT the hash annotation.
// The hash is applied separately after settings are verified to ensure it reflects actual state.
func (k *kubernetesBackend) deploymentSettingsMatch(deployment *appsv1.Deployment, k8sSettings v1.K8sSettingsSpec, psaLevel PSAEnforceLevel, desiredResources corev1.ResourceRequirements, imagePullSecretNames []string) (bool, string) {
	// Check PSA compliance (uses existing comprehensive check)
	if reason := deploymentPSAMismatchReason(deployment, psaLevel); reason != "" {
		return false, reason
	}

	// Check resources on the mcp container
	var mcpFound bool
	for _, container := range deployment.Spec.Template.Spec.Containers {
		if container.Name == "mcp" {
			mcpFound = true
			if !resourcesMatch(container.Resources, &desiredResources) {
				return false, fmt.Sprintf("mcp container resources differ: actual=%s desired=%s", mustJSON(container.Resources), mustJSON(desiredResources))
			}
			break
		}
	}
	// If resources are configured but no mcp container exists, settings can't match
	if !mcpFound {
		return false, "mcp container not found"
	}

	// Check runtimeClassName
	if !runtimeClassNameMatches(deployment.Spec.Template.Spec.RuntimeClassName, k8sSettings.RuntimeClassName) {
		return false, fmt.Sprintf("runtimeClassName differs: actual=%q desired=%q", stringValue(deployment.Spec.Template.Spec.RuntimeClassName), stringValue(k8sSettings.RuntimeClassName))
	}

	// Check affinity
	if !affinityMatches(deployment.Spec.Template.Spec.Affinity, k8sSettings.Affinity) {
		return false, fmt.Sprintf("affinity differs: actual=%s desired=%s", mustJSON(deployment.Spec.Template.Spec.Affinity), mustJSON(k8sSettings.Affinity))
	}

	// Check tolerations
	if !tolerationsMatch(deployment.Spec.Template.Spec.Tolerations, k8sSettings.Tolerations) {
		return false, fmt.Sprintf("tolerations differ: actual=%s desired=%s", mustJSON(deployment.Spec.Template.Spec.Tolerations), mustJSON(k8sSettings.Tolerations))
	}

	if !imagePullSecretsMatch(deployment.Spec.Template.Spec.ImagePullSecrets, imagePullSecretNames) {
		return false, fmt.Sprintf("imagePullSecrets differ: actual=%s desired=%s", mustJSON(deployment.Spec.Template.Spec.ImagePullSecrets), mustJSON(imagepullsecrets.CleanSecretNames(imagePullSecretNames)))
	}

	return true, ""
}

// patchDeploymentHash applies only the K8s settings hash annotation to the deployment.
// This should be called after verifying that the actual settings have been applied.
func (k *kubernetesBackend) patchDeploymentHash(ctx context.Context, deployment *appsv1.Deployment, k8sSettingsHash string) error {
	now := time.Now().Format(time.RFC3339)
	patch := map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]string{
				"obot.ai/k8s-settings-hash": k8sSettingsHash,
				"obot.ai/last-restart":      now,
			},
		},
		"spec": map[string]any{
			"template": map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]string{
						"obot.ai/k8s-settings-hash": k8sSettingsHash,
						"obot.ai/last-restart":      now,
					},
				},
			},
		},
	}

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("failed to marshal hash patch: %w", err)
	}

	if err := k.client.Patch(ctx, deployment, kclient.RawPatch(ktypes.StrategicMergePatchType, patchBytes)); err != nil {
		return fmt.Errorf("failed to patch deployment %s with hash: %w", deployment.Name, err)
	}

	return nil
}

// resourcesMatch checks if the container's resources match the desired settings.
// Desired keys must exist in actual with equal values. Extra actual keys are
// allowed because some Kubernetes environments mutate resource requirements
// after admission, for example GKE Autopilot adding ephemeral-storage.
func resourcesMatch(actual corev1.ResourceRequirements, desired *corev1.ResourceRequirements) bool {
	for resourceName, desiredQty := range desired.Limits {
		actualQty, exists := actual.Limits[resourceName]
		if !exists || !actualQty.Equal(desiredQty) {
			return false
		}
	}

	for resourceName, desiredQty := range desired.Requests {
		actualQty, exists := actual.Requests[resourceName]
		if !exists || !actualQty.Equal(desiredQty) {
			return false
		}
	}

	return true
}

func mustJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("<json error: %v>", err)
	}
	return string(data)
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// runtimeClassNameMatches checks if the runtime class names match
func runtimeClassNameMatches(actual *string, desired *string) bool {
	actualVal := ""
	if actual != nil {
		actualVal = *actual
	}

	desiredVal := ""
	if desired != nil {
		desiredVal = *desired
	}

	return actualVal == desiredVal
}

// affinityMatches checks if the deployment's affinity matches the desired settings
func affinityMatches(actual *corev1.Affinity, desired *corev1.Affinity) bool {
	if desired == nil && actual == nil {
		return true
	}
	if desired == nil {
		// No desired affinity, but deployment has one - not a match
		return actual == nil
	}
	if actual == nil {
		// Desired affinity set, but deployment doesn't have one
		return false
	}
	return reflect.DeepEqual(actual, desired)
}

// tolerationsMatch checks if the deployment's tolerations include the desired
// settings. Extra actual tolerations are allowed because some Kubernetes
// environments mutate scheduling constraints after admission.
func tolerationsMatch(actual []corev1.Toleration, desired []corev1.Toleration) bool {
	if len(desired) == 0 {
		return true
	}

	used := make([]bool, len(actual))
	for _, desiredToleration := range desired {
		found := false
		for i, actualToleration := range actual {
			if used[i] {
				continue
			}
			if reflect.DeepEqual(actualToleration, desiredToleration) {
				used[i] = true
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}

	return true
}

func imagePullSecretsMatch(actual []corev1.LocalObjectReference, desired []string) bool {
	actualNames := make([]string, 0, len(actual))
	for _, ref := range actual {
		actualNames = append(actualNames, ref.Name)
	}

	return slices.Equal(imagepullsecrets.CleanSecretNames(actualNames), imagepullsecrets.CleanSecretNames(desired))
}

// GetPSAEnforceLevelFromSpec extracts the PSA enforce level from K8sSettingsSpec
func GetPSAEnforceLevelFromSpec(settings v1.K8sSettingsSpec) PSAEnforceLevel {
	if settings.PodSecurityAdmission == nil || !settings.PodSecurityAdmission.Enabled {
		return PSARestricted // Default to restricted when PSA is not configured
	}

	switch settings.PodSecurityAdmission.Enforce {
	case "privileged":
		return PSAPrivileged
	case "baseline":
		return PSABaseline
	default:
		return PSARestricted
	}
}

// ValidatePSALevel checks if a PSA level value is valid
func ValidatePSALevel(level string) bool {
	switch level {
	case "privileged", "baseline", "restricted":
		return true
	default:
		return false
	}
}

// getContainerSecurityContext returns the appropriate container security context based on PSA level
func getContainerSecurityContext(psaLevel PSAEnforceLevel) *corev1.SecurityContext {
	switch psaLevel {
	case PSAPrivileged:
		// Privileged mode: no security context restrictions
		return nil
	case PSABaseline:
		// Baseline mode: minimal restrictions
		// - Disallow privilege escalation
		// Note: baseline PSA does NOT require dropping capabilities
		return &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
		}
	default: // PSARestricted
		// Restricted mode: full security context
		return &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			RunAsNonRoot:             new(true),
			RunAsUser:                new(int64(1000)),
			RunAsGroup:               new(int64(1000)),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		}
	}
}

// getPodSecurityContext returns the appropriate pod security context based on PSA level
func getPodSecurityContext(psaLevel PSAEnforceLevel) *corev1.PodSecurityContext {
	switch psaLevel {
	case PSAPrivileged:
		// Privileged mode: no security context restrictions
		return nil
	case PSABaseline:
		// Baseline mode: minimal pod-level restrictions
		return &corev1.PodSecurityContext{
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		}
	default: // PSARestricted
		// Restricted mode: full pod security context
		return &corev1.PodSecurityContext{
			RunAsNonRoot: new(true),
			RunAsUser:    new(int64(1000)),
			RunAsGroup:   new(int64(1000)),
			FSGroup:      new(int64(1000)),
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		}
	}
}

// getContainerSecurityContextPatch returns a map for patching container security context based on PSA level
func getContainerSecurityContextPatch(psaLevel PSAEnforceLevel) map[string]any {
	switch psaLevel {
	case PSAPrivileged:
		// Privileged mode: remove security context
		return nil
	case PSABaseline:
		// Baseline mode: minimal restrictions
		// Note: baseline PSA does NOT require dropping capabilities
		return map[string]any{
			"allowPrivilegeEscalation": false,
		}
	default: // PSARestricted
		// Restricted mode: full security context
		return map[string]any{
			"allowPrivilegeEscalation": false,
			"runAsNonRoot":             true,
			"runAsUser":                int64(1000),
			"runAsGroup":               int64(1000),
			"capabilities": map[string]any{
				"drop": []string{"ALL"},
			},
			"seccompProfile": map[string]any{
				"type": "RuntimeDefault",
			},
		}
	}
}

// getPodSecurityContextPatch returns a map for patching pod security context based on PSA level
func getPodSecurityContextPatch(psaLevel PSAEnforceLevel) map[string]any {
	switch psaLevel {
	case PSAPrivileged:
		// Privileged mode: no security context restrictions
		return nil
	case PSABaseline:
		// Baseline mode: minimal pod-level restrictions
		return map[string]any{
			"seccompProfile": map[string]any{
				"type": "RuntimeDefault",
			},
		}
	default: // PSARestricted
		// Restricted mode: full pod security context
		return map[string]any{
			"runAsNonRoot": true,
			"runAsUser":    int64(1000),
			"runAsGroup":   int64(1000),
			"fsGroup":      int64(1000),
			"seccompProfile": map[string]any{
				"type": "RuntimeDefault",
			},
		}
	}
}

// ComputeK8sSettingsHash computes the hash used to decide whether an
// MCP Deployment needs to be updated. The API/status field is still named
// K8sSettingsHash, but managed image pull secret names are part of the same
// v1 drift path.
func ComputeK8sSettingsHash(
	settings v1.K8sSettingsSpec,
	serverSpecificResources *corev1.ResourceRequirements,
	serverRuntime types.Runtime,
	imagePullSecretNames []string,
) string {
	var buf bytes.Buffer

	// Hash affinity
	if settings.Affinity != nil {
		affinityJSON, _ := json.Marshal(settings.Affinity)
		buf.Write(affinityJSON)
	}

	// Hash tolerations
	if len(settings.Tolerations) > 0 {
		tolerationsJSON, _ := json.Marshal(settings.Tolerations)
		buf.Write(tolerationsJSON)
	}

	// Resources are server specific. Hash the same effective resources that are
	// applied to the Deployment, including maximums from K8sSettings capping
	// implicit built-in defaults.
	// Ignoring errors from JSON encoding since the inputs are well-defined structs that should always marshal successfully
	_ = json.NewEncoder(&buf).Encode(mcpContainerResources(serverSpecificResources, serverRuntime, settings))

	// Hash runtimeClassName
	if settings.RuntimeClassName != nil && *settings.RuntimeClassName != "" {
		buf.WriteString(*settings.RuntimeClassName)
	}

	// Hash Pod Security Admission settings
	if settings.PodSecurityAdmission != nil {
		psaJSON, _ := json.Marshal(settings.PodSecurityAdmission)
		buf.Write(psaJSON)
	}

	imagePullSecretNames = imagepullsecrets.CleanSecretNames(imagePullSecretNames)
	if len(imagePullSecretNames) > 0 {
		imagePullSecretsJSON, _ := json.Marshal(imagePullSecretNames)
		buf.WriteString("imagePullSecrets:")
		buf.Write(imagePullSecretsJSON)
	}

	if buf.Len() == 0 {
		return "none"
	}

	return utils.Digest(buf.String())
}

// CurrentImagePullSecretNames returns the effective image pull secret names for
// MCP Deployments. Static startup configuration takes precedence over managed
// ImagePullSecret resources.
func CurrentImagePullSecretNames(ctx context.Context, client kclient.Client, mcpRuntimeBackend string, staticPullSecrets []string) ([]string, error) {
	if !IsKubernetesBackend(mcpRuntimeBackend) {
		return nil, nil
	}
	return currentImagePullSecretNames(ctx, client, staticPullSecrets)
}

func currentImagePullSecretNames(ctx context.Context, client kclient.Client, staticPullSecrets []string) ([]string, error) {
	staticNames := imagepullsecrets.EffectiveSecretNames(staticPullSecrets, nil)
	if len(staticNames) > 0 {
		return staticNames, nil
	}

	if client == nil {
		return nil, nil
	}

	var managed v1.ImagePullSecretList
	if err := client.List(ctx, &managed, &kclient.ListOptions{Namespace: system.DefaultNamespace}); err != nil {
		return nil, fmt.Errorf("failed to list image pull secrets: %w", err)
	}

	return imagepullsecrets.EffectiveSecretNames(nil, managed.Items), nil
}

func (k *kubernetesBackend) effectiveImagePullSecretNames(ctx context.Context) ([]string, error) {
	return currentImagePullSecretNames(ctx, k.obotClient, k.imagePullSecrets)
}

func (k *kubernetesBackend) getK8sSettings(ctx context.Context) v1.K8sSettingsSpec {
	settings, err := k.readK8sSettings(ctx)
	if err != nil {
		slog.Warn("Failed to get K8s settings, using defaults", "error", err)
		return v1.K8sSettingsSpec{}
	}
	return settings
}

func (k *kubernetesBackend) readK8sSettings(ctx context.Context) (v1.K8sSettingsSpec, error) {
	var settings v1.K8sSettings
	err := k.obotClient.Get(ctx, kclient.ObjectKey{
		Namespace: system.DefaultNamespace,
		Name:      system.K8sSettingsName,
	}, &settings)
	return settings.Spec, err
}

func deploymentPSAMismatchReason(deployment *appsv1.Deployment, level PSAEnforceLevel) string {
	if deployment == nil {
		return ""
	}

	// Privileged PSA level has no requirements
	if level == PSAPrivileged {
		return ""
	}

	// Check pod-level security context
	podSC := deployment.Spec.Template.Spec.SecurityContext

	// For restricted level, need full pod security context
	if level == PSARestricted {
		if podSC == nil {
			return "pod securityContext is missing for restricted Pod Security Admission"
		}

		// Check runAsNonRoot (must be true for restricted PSA)
		if podSC.RunAsNonRoot == nil || !*podSC.RunAsNonRoot {
			return fmt.Sprintf("pod securityContext.runAsNonRoot is not true for restricted Pod Security Admission: actual=%s", boolPtrValue(podSC.RunAsNonRoot))
		}

		// Check runAsUser (must be > 0 for restricted PSA, i.e., non-root)
		if podSC.RunAsUser == nil || *podSC.RunAsUser == 0 {
			return fmt.Sprintf("pod securityContext.runAsUser is missing or root for restricted Pod Security Admission: actual=%s", int64PtrValue(podSC.RunAsUser))
		}

		// Check runAsGroup (must be set for restricted PSA)
		if podSC.RunAsGroup == nil {
			return "pod securityContext.runAsGroup is missing for restricted Pod Security Admission"
		}

		// Check seccompProfile (must be RuntimeDefault or Localhost for restricted PSA)
		if podSC.SeccompProfile == nil || podSC.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
			return fmt.Sprintf("pod securityContext.seccompProfile is not RuntimeDefault for restricted Pod Security Admission: actual=%s", mustJSON(podSC.SeccompProfile))
		}
	}

	// For baseline level, require a pod-level seccompProfile with an allowed type
	if level == PSABaseline {
		if podSC == nil || podSC.SeccompProfile == nil {
			return "pod securityContext.seccompProfile is missing for baseline Pod Security Admission"
		}

		switch podSC.SeccompProfile.Type {
		case corev1.SeccompProfileTypeRuntimeDefault,
			corev1.SeccompProfileTypeLocalhost:
			// allowed
		default:
			return fmt.Sprintf("pod securityContext.seccompProfile has unsupported type for baseline Pod Security Admission: actual=%s", mustJSON(podSC.SeccompProfile))
		}
	}
	// Check each container's security context
	for _, container := range deployment.Spec.Template.Spec.Containers {
		if reason := containerPSAMismatchReason(&container, level); reason != "" {
			return reason
		}
	}

	return ""
}

func containerPSAMismatchReason(container *corev1.Container, level PSAEnforceLevel) string {
	// Privileged PSA level has no requirements
	if level == PSAPrivileged {
		return ""
	}

	sc := container.SecurityContext
	if sc == nil {
		return fmt.Sprintf("container %q securityContext is missing for %s Pod Security Admission", container.Name, level)
	}

	// Both baseline and restricted require this check
	// Check allowPrivilegeEscalation (must be false)
	if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		return fmt.Sprintf("container %q securityContext.allowPrivilegeEscalation is not false for %s Pod Security Admission: actual=%s", container.Name, level, boolPtrValue(sc.AllowPrivilegeEscalation))
	}

	// Restricted level has additional requirements
	if level == PSARestricted {
		// Check capabilities.drop contains ALL (required for restricted PSA)
		if sc.Capabilities == nil {
			return fmt.Sprintf("container %q securityContext.capabilities is missing for restricted Pod Security Admission", container.Name)
		}
		if !slices.Contains(sc.Capabilities.Drop, "ALL") {
			return fmt.Sprintf("container %q securityContext.capabilities.drop does not contain ALL for restricted Pod Security Admission: actual=%s", container.Name, mustJSON(sc.Capabilities.Drop))
		}
		// Check runAsNonRoot (must be true for restricted PSA)
		if sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
			return fmt.Sprintf("container %q securityContext.runAsNonRoot is not true for restricted Pod Security Admission: actual=%s", container.Name, boolPtrValue(sc.RunAsNonRoot))
		}

		// Check runAsUser (must be > 0 for restricted PSA, i.e., non-root)
		if sc.RunAsUser == nil || *sc.RunAsUser == 0 {
			return fmt.Sprintf("container %q securityContext.runAsUser is missing or root for restricted Pod Security Admission: actual=%s", container.Name, int64PtrValue(sc.RunAsUser))
		}

		// Check runAsGroup (must be set for restricted PSA)
		if sc.RunAsGroup == nil {
			return fmt.Sprintf("container %q securityContext.runAsGroup is missing for restricted Pod Security Admission", container.Name)
		}

		// Check seccompProfile (must be RuntimeDefault or Localhost for restricted PSA)
		if sc.SeccompProfile == nil {
			return fmt.Sprintf("container %q securityContext.seccompProfile is missing for restricted Pod Security Admission", container.Name)
		}
		if sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault &&
			sc.SeccompProfile.Type != corev1.SeccompProfileTypeLocalhost {
			return fmt.Sprintf("container %q securityContext.seccompProfile has unsupported type for restricted Pod Security Admission: actual=%s", container.Name, mustJSON(sc.SeccompProfile))
		}
	}

	return ""
}

func boolPtrValue(value *bool) string {
	if value == nil {
		return "<nil>"
	}
	return strconv.FormatBool(*value)
}

func int64PtrValue(value *int64) string {
	if value == nil {
		return "<nil>"
	}
	return strconv.FormatInt(*value, 10)
}

// CheckCapacity checks if there's enough capacity to deploy the given MCP server objects.
// Returns nil if capacity is available, or ErrInsufficientCapacity if not.
// Uses fail-open strategy: if no ResourceQuota exists, allows deployment and lets Kubernetes decide.
// Only ResourceQuota is used for precheck since node capacity checks are naive and don't account
// for taints, affinity, other namespace workloads, or resource fragmentation.
//
// If the deployment already exists and has pods running its current pod template, only the additional
// requests that applying the objects would add to the namespace are checked, because the existing pods'
// requests are already counted in the quota's usage.
func (k *kubernetesBackend) CheckCapacity(ctx context.Context, objs []kclient.Object) error {
	var desired *appsv1.Deployment
	for _, obj := range objs {
		if dep, ok := obj.(*appsv1.Deployment); ok {
			desired = dep
			break
		}
	}
	if desired == nil {
		// Nothing will be deployed, so no capacity is needed.
		return nil
	}

	// Only use ResourceQuota for precheck - it's enforced at admission time and accurate
	quotas, err := k.clientset.CoreV1().ResourceQuotas(k.mcpNamespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		// Can't check - fail open, let Kubernetes decide
		slog.Warn("Failed to list resource quotas for capacity check", "error", err)
		return nil
	}

	quota := requestsQuota(quotas.Items)
	if quota == nil {
		// No ResourceQuota limiting requests - fail open, let Kubernetes decide
		return nil
	}

	memoryRequest, cpuRequest := k.additionalRequestsForDeploy(ctx, desired)
	if !quotaHasCapacity(quota, memoryRequest, cpuRequest) {
		return ErrInsufficientCapacity
	}
	return nil
}

// additionalRequestsForDeploy returns the memory and CPU requests that applying the desired deployment
// would add to the namespace quota's usage. If the existing deployment can't be compared, it returns the
// full requests so that a real capacity shortage fails fast instead of timing out on a pod that the quota
// rejects.
func (k *kubernetesBackend) additionalRequestsForDeploy(ctx context.Context, desired *appsv1.Deployment) (resource.Quantity, resource.Quantity) {
	var existing appsv1.Deployment
	if err := k.client.Get(ctx, kclient.ObjectKey{Name: desired.Name, Namespace: desired.Namespace}, &existing); apierrors.IsNotFound(err) {
		return additionalDeploymentRequests(desired, nil)
	} else if err != nil {
		slog.Warn("Failed to get existing MCP deployment for capacity check, checking full requests", "deployment", desired.Name, "error", err)
		return additionalDeploymentRequests(desired, nil)
	}

	// Ask the API server what the deployment would look like after the update, so that the comparison with
	// the existing deployment includes server-side defaults (e.g. probe timings) and admission mutations.
	// The update is unconditional (no resourceVersion), so concurrent writes such as status updates from the
	// deployment controller can't make it fail with a conflict.
	updated := desired.DeepCopy()
	if err := k.client.Update(ctx, updated, kclient.DryRunAll); err != nil {
		slog.Warn("Failed to dry-run MCP deployment update for capacity check, checking full requests", "deployment", desired.Name, "error", err)
		return additionalDeploymentRequests(desired, nil)
	}

	return additionalDeploymentRequests(updated, &existing)
}

// additionalDeploymentRequests returns the memory and CPU requests that applying the desired deployment
// would add on top of what the existing deployment (if any) already consumes from the namespace quota.
// The desired deployment should include server-side defaults so it can be compared with the existing one.
func additionalDeploymentRequests(desired, existing *appsv1.Deployment) (resource.Quantity, resource.Quantity) {
	memoryRequest, cpuRequest := podTemplateRequests(desired.Spec.Template.Spec)
	// The existing deployment's requests are only known to be counted in the quota's usage if pods run its
	// current pod template. That isn't the case if it has no pods (e.g. pod creation was rejected by the quota),
	// if the deployment controller hasn't observed its latest spec, or if the rollout to it is stuck (e.g. its
	// new pod was rejected by the quota while an old pod keeps running).
	if existing == nil || existing.Status.ObservedGeneration < existing.Generation || existing.Status.UpdatedReplicas == 0 {
		return memoryRequest, cpuRequest
	}

	// If the pod template is unchanged, applying the deployment won't create any new pods. DeepDerivative
	// ignores fields that are only set on the existing deployment, because the real apply is a three-way merge
	// that keeps fields obot didn't set (e.g. the restartedAt annotation added by restartServer). As a result, a
	// change that only removes a field obot used to set is treated as unchanged and isn't prechecked; the quota
	// is still enforced when the new pod is admitted.
	if equality.Semantic.DeepDerivative(desired.Spec.Template, existing.Spec.Template) {
		return resource.Quantity{}, resource.Quantity{}
	}

	// The pod template changed, so a new pod is created before the old one is removed (RollingUpdate)
	// and the full request is needed.
	return memoryRequest, cpuRequest
}

// podTemplateRequests returns the effective memory and CPU requests of a pod.
func podTemplateRequests(spec corev1.PodSpec) (resource.Quantity, resource.Quantity) {
	var memoryRequest, cpuRequest resource.Quantity
	for _, container := range spec.Containers {
		if mem, ok := container.Resources.Requests[corev1.ResourceMemory]; ok {
			memoryRequest.Add(mem)
		}
		if cpu, ok := container.Resources.Requests[corev1.ResourceCPU]; ok {
			cpuRequest.Add(cpu)
		}
	}
	return memoryRequest, cpuRequest
}

// requestsQuota returns the first ResourceQuota that limits memory or CPU requests, or nil if there is none.
func requestsQuota(quotas []corev1.ResourceQuota) *corev1.ResourceQuota {
	for i, quota := range quotas {
		_, hasMemHard := quota.Status.Hard[corev1.ResourceRequestsMemory]
		_, hasMemUsed := quota.Status.Used[corev1.ResourceRequestsMemory]
		_, hasCPUHard := quota.Status.Hard[corev1.ResourceRequestsCPU]
		_, hasCPUUsed := quota.Status.Used[corev1.ResourceRequestsCPU]
		if (hasMemHard && hasMemUsed) || (hasCPUHard && hasCPUUsed) {
			return &quotas[i]
		}
	}
	return nil
}

// quotaHasCapacity checks if the ResourceQuota has enough remaining capacity for the given requests.
func quotaHasCapacity(quota *corev1.ResourceQuota, memoryRequest, cpuRequest resource.Quantity) bool {
	// Check memory
	memHard, hasMemHard := quota.Status.Hard[corev1.ResourceRequestsMemory]
	memUsed, hasMemUsed := quota.Status.Used[corev1.ResourceRequestsMemory]

	if hasMemHard && hasMemUsed && memoryRequest.Cmp(resource.Quantity{}) > 0 {
		available := memHard.DeepCopy()
		available.Sub(memUsed)
		if available.Cmp(memoryRequest) < 0 {
			return false
		}
	}

	// Check CPU
	cpuHard, hasCPUHard := quota.Status.Hard[corev1.ResourceRequestsCPU]
	cpuUsed, hasCPUUsed := quota.Status.Used[corev1.ResourceRequestsCPU]

	if hasCPUHard && hasCPUUsed && cpuRequest.Cmp(resource.Quantity{}) > 0 {
		available := cpuHard.DeepCopy()
		available.Sub(cpuUsed)
		if available.Cmp(cpuRequest) < 0 {
			return false
		}
	}

	return true
}

// GetCapacityInfo returns capacity information for the MCP namespace.
// Used by the admin capacity endpoint.
func (k *kubernetesBackend) GetCapacityInfo(ctx context.Context) types.MCPCapacityInfo {
	// Try ResourceQuota first - this is the only accurate source
	if info, ok := k.getResourceQuotaCapacity(ctx, nil); ok {
		return info
	}

	// Fallback to deployment aggregation only (no limits, just totals)
	// Node metrics are intentionally not used because they don't account for
	// taints, affinity, or other scheduling constraints.
	return k.getDeploymentCapacity(ctx, nil)
}

func (k *kubernetesBackend) GetCapacityInfoForServers(ctx context.Context, serverNames []string) types.MCPCapacityInfo {
	allowed := make(map[string]struct{}, len(serverNames))
	for _, name := range serverNames {
		if name != "" {
			allowed[name] = struct{}{}
		}
	}

	if info, ok := k.getResourceQuotaCapacity(ctx, allowed); ok {
		return info
	}
	return k.getDeploymentCapacity(ctx, allowed)
}

func (k *kubernetesBackend) getResourceQuotaCapacity(ctx context.Context, allowed map[string]struct{}) (types.MCPCapacityInfo, bool) {
	quotas, err := k.clientset.CoreV1().ResourceQuotas(k.mcpNamespace).List(ctx, metav1.ListOptions{})
	if err != nil || len(quotas.Items) == 0 {
		return types.MCPCapacityInfo{}, false
	}

	info := types.MCPCapacityInfo{
		Source: types.CapacitySourceResourceQuota,
	}

	// Aggregate limits from all ResourceQuotas
	var totalCPULimit, totalMemoryLimit resource.Quantity
	for _, quota := range quotas.Items {
		if hard, ok := quota.Status.Hard[corev1.ResourceRequestsCPU]; ok {
			totalCPULimit.Add(hard)
		}
		if hard, ok := quota.Status.Hard[corev1.ResourceRequestsMemory]; ok {
			totalMemoryLimit.Add(hard)
		}
	}
	info.CPULimit = formatCPU(totalCPULimit)
	info.MemoryLimit = formatMemory(totalMemoryLimit)

	// Calculate requested resources directly from deployments for immediate updates
	// ResourceQuota.Status.Used updates asynchronously and can lag behind actual state
	deployments, err := k.clientset.AppsV1().Deployments(k.mcpNamespace).List(ctx, metav1.ListOptions{})
	if err == nil {
		var totalCPU, totalMemory resource.Quantity
		active := 0
		for _, deployment := range deployments.Items {
			if allowed != nil {
				if _, ok := allowed[deployment.Name]; !ok {
					continue
				}
			}
			addDeploymentResourceRequests(deployment, &totalCPU, &totalMemory)
			active++
		}
		info.CPURequested = formatCPU(totalCPU)
		info.MemoryRequested = formatMemory(totalMemory)
		info.ActiveDeployments = active
	} else if allowed == nil {
		// Fallback to ResourceQuota status if deployment list fails (namespace-wide only)
		var totalCPUUsed, totalMemoryUsed resource.Quantity
		for _, quota := range quotas.Items {
			if used, ok := quota.Status.Used[corev1.ResourceRequestsCPU]; ok {
				totalCPUUsed.Add(used)
			}
			if used, ok := quota.Status.Used[corev1.ResourceRequestsMemory]; ok {
				totalMemoryUsed.Add(used)
			}
		}
		info.CPURequested = formatCPU(totalCPUUsed)
		info.MemoryRequested = formatMemory(totalMemoryUsed)
		info.ActiveDeployments = k.countActiveDeployments(ctx)
	} else {
		info.Error = "failed to list deployments"
	}

	return info, true
}

func (k *kubernetesBackend) getDeploymentCapacity(ctx context.Context, allowed map[string]struct{}) types.MCPCapacityInfo {
	info := types.MCPCapacityInfo{
		Source: types.CapacitySourceDeployments,
	}

	deployments, err := k.clientset.AppsV1().Deployments(k.mcpNamespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		info.Error = "failed to list deployments"
		return info
	}

	var totalCPU, totalMemory resource.Quantity
	active := 0
	for _, deployment := range deployments.Items {
		if allowed != nil {
			if _, ok := allowed[deployment.Name]; !ok {
				continue
			}
		}
		addDeploymentResourceRequests(deployment, &totalCPU, &totalMemory)
		active++
	}

	info.CPURequested = formatCPU(totalCPU)
	info.MemoryRequested = formatMemory(totalMemory)
	info.ActiveDeployments = active

	return info
}

func addDeploymentResourceRequests(deployment appsv1.Deployment, totalCPU, totalMemory *resource.Quantity) {
	replicas := int64(1)
	if deployment.Spec.Replicas != nil {
		replicas = int64(*deployment.Spec.Replicas)
	}
	for _, container := range deployment.Spec.Template.Spec.Containers {
		if cpu, ok := container.Resources.Requests[corev1.ResourceCPU]; ok {
			scaled := cpu.DeepCopy()
			scaled.SetMilli(scaled.MilliValue() * replicas)
			totalCPU.Add(scaled)
		}
		if mem, ok := container.Resources.Requests[corev1.ResourceMemory]; ok {
			scaled := mem.DeepCopy()
			scaled.Set(scaled.Value() * replicas)
			totalMemory.Add(scaled)
		}
	}
}

func (k *kubernetesBackend) countActiveDeployments(ctx context.Context) int {
	deployments, err := k.clientset.AppsV1().Deployments(k.mcpNamespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return 0
	}
	return len(deployments.Items)
}

// formatCPU formats a CPU quantity in a human-readable format.
// Returns empty string for zero values.
func formatCPU(q resource.Quantity) string {
	if q.IsZero() {
		return ""
	}
	// CPU is typically in millicores, convert to cores if >= 1 core
	millis := q.MilliValue()
	if millis >= 1000 {
		cores := float64(millis) / 1000
		if cores == float64(int64(cores)) {
			return fmt.Sprintf("%d", int64(cores))
		}
		return fmt.Sprintf("%.1f", cores)
	}
	return fmt.Sprintf("%dm", millis)
}

// formatMemory formats a memory quantity in a human-readable format.
// Returns empty string for zero values.
func formatMemory(q resource.Quantity) string {
	if q.IsZero() {
		return ""
	}
	bytes := q.Value()

	const (
		ki = 1024
		mi = ki * 1024
		gi = mi * 1024
		ti = gi * 1024
	)

	switch {
	case bytes >= ti:
		return fmt.Sprintf("%.1fTi", float64(bytes)/float64(ti))
	case bytes >= gi:
		val := float64(bytes) / float64(gi)
		if val == float64(int64(val)) {
			return fmt.Sprintf("%dGi", int64(val))
		}
		return fmt.Sprintf("%.1fGi", val)
	case bytes >= mi:
		val := float64(bytes) / float64(mi)
		if val == float64(int64(val)) {
			return fmt.Sprintf("%dMi", int64(val))
		}
		return fmt.Sprintf("%.1fMi", val)
	case bytes >= ki:
		return fmt.Sprintf("%dKi", bytes/ki)
	default:
		return fmt.Sprintf("%d", bytes)
	}
}
