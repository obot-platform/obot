package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"

	"github.com/obot-platform/obot/apiclient/types"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/jwt/persistent"
	"github.com/obot-platform/obot/pkg/safehttp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/obot-platform/obot/pkg/utils"
	vmcpaccess "github.com/obot-platform/obot/pkg/vmcp"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	streamableHTTPHealthcheckBody string = `{
	"jsonrpc": "2.0",
	"id": "1",
    "method": "initialize",
    "params": {
        "capabilities": {},
        "clientInfo": {
            "name": "dummy",
            "version": "dummy"
        },
        "protocolVersion": "2025-06-18"
    }
}`
)

type Options struct {
	MCPOpenAPIImage                   string   `usage:"Container image for the hosted OpenAPI runtime" default:"ghcr.io/obot-platform/mcp-images/openapi-mcp:v0.28.0"`
	MCPBaseImage                      string   `usage:"The base image to use for MCP containers" default:"ghcr.io/obot-platform/mcp-images/stdio-wrapper:v0.28.0"`
	MCPHTTPWebhookBaseImage           string   `usage:"The base image to use for HTTP-based MCP webhook containers" default:"ghcr.io/obot-platform/mcp-images/http-webhook-mcp-converter:v0.28.0"`
	MCPNamespace                      string   `usage:"The namespace to use for MCP containers" default:"obot-mcp"`
	MCPClusterDomain                  string   `usage:"The cluster domain to use for MCP containers" default:"cluster.local"`
	DisallowLocalhostMCP              bool     `usage:"Disallow MCP containers from connecting to localhost" default:"true"`
	DisallowPrivateIPMCP              bool     `usage:"Disallow MCP containers from connecting to private IPs" default:"true"`
	DisallowLinkLocalMCP              bool     `usage:"Disallow MCP containers from connecting to link-local addresses" default:"true"`
	MCPRuntimeBackend                 string   `usage:"The runtime backend to use for running MCP servers: docker, kubernetes, k8s, or none (remote-only: no Docker or Kubernetes access, hosted MCP servers disabled). Defaults to docker" default:"docker"`
	MCPSecretBindingAllowedLabel      string   `usage:"Kubernetes Secret label key required for admin UI secret-binding lookup and save-time validation" default:"obot.obot.ai/allow-secret-binding"`
	MCPImagePullSecrets               []string `usage:"The name of the image pull secret to use for pulling MCP images"`
	SingleUserIdleServerShutdownHours int      `usage:"The interval in hours to check for idle MCP servers designated to a single user and shut them down, set to -1 to disable shutdown" default:"24"`
	MultiUserIdleServerShutdownHours  int      `usage:"The interval in hours to check for idle multi-user MCP servers and shut them down, set to -1 to disable" default:"168"`

	// Kubernetes settings from Helm
	MCPK8sSettingsAffinity         string `usage:"Affinity rules for MCP server pods (JSON)"`
	MCPK8sSettingsTolerations      string `usage:"Tolerations for MCP server pods (JSON)"`
	MCPK8sSettingsResources        string `usage:"Resource requests/limits for MCP server pods (JSON)"`
	MCPK8sSettingsRuntimeClassName string `usage:"RuntimeClass name for MCP server pods (e.g., gvisor, kata)"`
	MCPK8sMaxCPURequest            string `usage:"Maximum CPU request allowed for normal MCP server pods"`
	MCPK8sMaxCPULimit              string `usage:"Maximum CPU limit allowed for normal MCP server pods"`
	MCPK8sMaxMemoryRequest         string `usage:"Maximum memory request allowed for normal MCP server pods"`
	MCPK8sMaxMemoryLimit           string `usage:"Maximum memory limit allowed for normal MCP server pods"`

	// Obot service configuration for constructing internal service FQDN
	ServiceName      string `usage:"The Kubernetes service name for the obot server"`
	ServiceNamespace string `usage:"The Kubernetes namespace where the obot server runs"`

	// Auto-populated by the Helm chart - used for network policy provider deployment
	ServiceAccountName string `usage:"The Kubernetes service account name for the obot server"`

	// Audit log configuration
	MCPAuditLogPersistIntervalSeconds int `usage:"The interval in seconds to persist MCP audit logs to the database" default:"5"`
	MCPAuditLogsPersistBatchSize      int `usage:"The number of MCP audit logs to persist in a single batch" default:"1000"`
	MCPAuditLogRetentionDays          int `usage:"The number of days to retain MCP audit logs (0 to disable cleanup)" default:"90"`

	// Pod Security Admission configuration for MCP namespace
	MCPPodSecurityEnabled        bool   `usage:"Enable Pod Security Admission labels on the MCP namespace" default:"true"`
	MCPPodSecurityEnforce        string `usage:"Pod Security Standards level to enforce (privileged, baseline, or restricted)" default:"restricted"`
	MCPPodSecurityEnforceVersion string `usage:"Kubernetes version for the enforce policy" default:"latest"`
	MCPPodSecurityAudit          string `usage:"Pod Security Standards level to audit (privileged, baseline, or restricted)" default:"restricted"`
	MCPPodSecurityAuditVersion   string `usage:"Kubernetes version for the audit policy" default:"latest"`
	MCPPodSecurityWarn           string `usage:"Pod Security Standards level to warn about (privileged, baseline, or restricted)" default:"restricted"`
	MCPPodSecurityWarnVersion    string `usage:"Kubernetes version for the warn policy" default:"latest"`
}

type SessionManager struct {
	devMode                   bool
	backend                   backend
	runtimeBackend            string
	contextLock               sync.Mutex
	sessionCtx                context.Context
	cancel                    func()
	sessions                  sync.Map
	tokenService              *persistent.TokenService
	globalTokenStore          GlobalTokenStore
	baseURL                   string
	httpListenPort            int
	remoteURLValidationConfig RemoteMCPURLValidationConfig
	resourceMaximums          ResourceMaximums
	storageClient             kclient.WithWatch
	// storageCache reads Obot's storage from the controllers' cache, so that lookups made on every request to a vMCP
	// component never reach storage. Without one, they read storageClient.
	storageCache  kclient.Reader
	gatewayClient *gateway.Client
	// localCachedClient reads from the local router's cache, so lookups made on
	// every request, such as resolving secret bindings, never reach the API server.
	localCachedClient         kclient.Client
	obotNamespace             string
	secretBindingAllowedLabel string
	tunnelManager             *tunnel.Manager

	// egressOnce builds egressTransports on first use, once the address policy is final.
	egressOnce       sync.Once
	egressTransports *egressTransports

	webhookHelper *WebhookHelper

	// preconfiguredOAuth holds the preconfigured OAuth grants of vMCPs, which agents' connections to vMCP components use,
	// and which decide, with the configuration the vMCP fixes, whether an agent can connect to a vMCP
	// (vmcpaccess.AgentReadiness). Without it, agents use no OAuth token at all, and cannot connect to a vMCP.
	preconfiguredOAuth *vmcpaccess.PreconfiguredOAuthStore
}

type RemoteMCPURLValidationConfig struct {
	AllowLocalhostMCP bool
	AllowPrivateIPMCP bool
	AllowLinkLocalMCP bool
}

// SafeHTTPOptions applies the remote MCP address policy to HTTP clients and URL checks.
func (c RemoteMCPURLValidationConfig) SafeHTTPOptions() safehttp.Options {
	return safehttp.Options{
		BlockLoopback:  !c.AllowLocalhostMCP,
		BlockPrivateIP: !c.AllowPrivateIPMCP,
		BlockLinkLocal: !c.AllowLinkLocalMCP,
	}
}

func NewSessionManager(ctx context.Context, authEnabled, devMode bool, globalTokenStore GlobalTokenStore, tokenService *persistent.TokenService, baseURL string, httpListenPort int, opts Options, webhookHelper *WebhookHelper, localK8sConfig *rest.Config, client, cachedClient, obotStorageClient kclient.WithWatch, gatewayClient *gateway.Client, obotNamespace string, tunnelManager *tunnel.Manager, preconfiguredOAuth *vmcpaccess.PreconfiguredOAuthStore, storageCache kclient.Reader) (*SessionManager, error) {
	var backend backend
	resourceMaximums, err := ParseResourceMaximums(opts)
	if err != nil {
		return nil, err
	}

	validationOptions := ValidationOptions{
		DevMode: devMode,
		RemoteMCPURLValidationConfig: RemoteMCPURLValidationConfig{
			AllowLocalhostMCP: !opts.DisallowLocalhostMCP,
			AllowPrivateIPMCP: !opts.DisallowPrivateIPMCP,
			AllowLinkLocalMCP: !opts.DisallowLinkLocalMCP,
		},
	}

	switch opts.MCPRuntimeBackend {
	case RuntimeBackendNone:
		slog.Info("MCP runtime backend is none: remote-only mode, hosted MCP servers are disabled")
		backend = newNoneBackend(httpListenPort)
	case runtimeBackendDocker:
		dockerBackend, err := newDockerBackend(ctx, authEnabled, httpListenPort, opts, validationOptions)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize Docker backend: %w", err)
		}

		backend = dockerBackend
	case RuntimeBackendKubernetes, runtimeBackendKubernetesShort:
		if localK8sConfig == nil {
			return nil, fmt.Errorf("use of Kubernetes backend requested but no local K8s config available")
		}

		namespace := &corev1.Namespace{
			Name: opts.MCPNamespace,
		}

		// Add Pod Security Admission labels if enabled
		if opts.MCPPodSecurityEnabled {
			if namespace.Labels == nil {
				namespace.Labels = make(map[string]string)
			}
			namespace.Labels["pod-security.kubernetes.io/enforce"] = opts.MCPPodSecurityEnforce
			namespace.Labels["pod-security.kubernetes.io/enforce-version"] = opts.MCPPodSecurityEnforceVersion
			namespace.Labels["pod-security.kubernetes.io/audit"] = opts.MCPPodSecurityAudit
			namespace.Labels["pod-security.kubernetes.io/audit-version"] = opts.MCPPodSecurityAuditVersion
			namespace.Labels["pod-security.kubernetes.io/warn"] = opts.MCPPodSecurityWarn
			namespace.Labels["pod-security.kubernetes.io/warn-version"] = opts.MCPPodSecurityWarnVersion
		}

		if err := kclient.IgnoreAlreadyExists(client.Create(ctx, namespace)); err != nil {
			slog.Warn("failed to create MCP namespace, namespace must exist for MCP deployments to work", "error", err)
		}

		clientset, err := kubernetes.NewForConfig(localK8sConfig)
		if err != nil {
			return nil, err
		}

		backend = newKubernetesBackend(
			httpListenPort,
			authEnabled,
			clientset,
			client,
			cachedClient,
			obotStorageClient,
			opts,
			validationOptions,
		)
	default:
		return nil, fmt.Errorf("unknown runtime backend: %s", opts.MCPRuntimeBackend)
	}

	sm := &SessionManager{
		preconfiguredOAuth:        preconfiguredOAuth,
		devMode:                   devMode,
		webhookHelper:             webhookHelper,
		tokenService:              tokenService,
		globalTokenStore:          globalTokenStore,
		backend:                   backend,
		runtimeBackend:            opts.MCPRuntimeBackend,
		baseURL:                   baseURL,
		httpListenPort:            httpListenPort,
		resourceMaximums:          resourceMaximums,
		storageClient:             obotStorageClient,
		storageCache:              storageCache,
		gatewayClient:             gatewayClient,
		localCachedClient:         cachedClient,
		obotNamespace:             obotNamespace,
		secretBindingAllowedLabel: strings.TrimSpace(opts.MCPSecretBindingAllowedLabel),
		tunnelManager:             tunnelManager,
		remoteURLValidationConfig: validationOptions.RemoteMCPURLValidationConfig,
	}

	go sm.runToolPreviewSweeper(ctx)

	return sm, nil
}

func (sm *SessionManager) MCPRuntimeBackend() string {
	return sm.runtimeBackend
}

func (sm *SessionManager) RemoteMCPURLValidationConfig() RemoteMCPURLValidationConfig {
	return sm.remoteURLValidationConfig
}

// ValidationOptions returns the startup destination validation settings.
func (sm *SessionManager) ValidationOptions() ValidationOptions {
	return ValidationOptions{
		RemoteMCPURLValidationConfig: sm.remoteURLValidationConfig,
		DevMode:                      sm.devMode,
	}
}

func (sm *SessionManager) ResourceMaximums() ResourceMaximums {
	if sm == nil {
		return ResourceMaximums{}
	}
	return sm.resourceMaximums
}

func (sm *SessionManager) EffectiveKubernetesResourceMaximums(
	ctx context.Context,
	storageClient kclient.Client,
) (ResourceMaximums, error) {
	return sm.kubernetesResourceMaximums(ctx, storageClient, ResourceMaximums{})
}

func (sm *SessionManager) StartupKubernetesResourceMaximums(
	ctx context.Context,
	storageClient kclient.Client,
) (ResourceMaximums, error) {
	if sm == nil {
		return ResourceMaximums{}, nil
	}
	return sm.kubernetesResourceMaximums(ctx, storageClient, sm.resourceMaximums)
}

func (sm *SessionManager) kubernetesResourceMaximums(
	ctx context.Context,
	storageClient kclient.Client,
	fallback ResourceMaximums,
) (ResourceMaximums, error) {
	if sm == nil || !IsKubernetesBackend(sm.runtimeBackend) {
		return ResourceMaximums{}, nil
	}

	var settings v1.K8sSettings
	if err := storageClient.Get(ctx, kclient.ObjectKey{
		Namespace: system.DefaultNamespace,
		Name:      system.K8sSettingsName,
	}, &settings); err != nil {
		if apierrors.IsNotFound(err) {
			return fallback, nil
		}
		return ResourceMaximums{}, fmt.Errorf("failed to get Kubernetes settings: %w", err)
	}

	return EffectiveResourceMaximums(settings.Spec, fallback), nil
}

func (sm *SessionManager) EffectiveKubernetesResourceMaximumsForSettings(
	settings v1.K8sSettingsSpec,
) ResourceMaximums {
	if sm == nil || !IsKubernetesBackend(sm.runtimeBackend) {
		return ResourceMaximums{}
	}
	return EffectiveResourceMaximums(settings, ResourceMaximums{})
}

func (sm *SessionManager) TransformObotHostname(hostname string) string {
	return sm.backend.transformObotHostname(hostname)
}

func (sm *SessionManager) RemoteConfigForBackend() (RemoteMCPURLValidationConfig, []string) {
	return sm.backend.remoteConfig(sm.remoteURLValidationConfig)
}

// Close does nothing with the deployments and services. It just closes the local session.
func (sm *SessionManager) Close() {
	sm.contextLock.Lock()
	if sm.sessionCtx == nil {
		sm.contextLock.Unlock()
		return
	}
	sm.contextLock.Unlock()

	defer func() {
		sm.egress().closeIdleConnections()
		sm.cancel()
		sm.contextLock.Lock()
		sm.sessionCtx = nil
		sm.contextLock.Unlock()
	}()

	sm.sessions.Range(func(id, value any) bool {
		value.(*sync.Map).Range(func(clientScope, session any) bool {
			if s, ok := session.(*Client); ok && s.ClientSession != nil {
				slog.Info("closing MCP session", "id", id, "clientScope", clientScope)
				s.Close()
				_ = s.Wait()
			}
			return true
		})
		return true
	})
}

// CloseClient will close the client for this MCP server, but leave the deployment running.
func (sm *SessionManager) CloseClient(server ServerConfig, clientScope string) {
	sm.contextLock.Lock()
	if sm.sessionCtx == nil {
		sm.contextLock.Unlock()
		return
	}
	sm.contextLock.Unlock()

	sessions, ok := sm.sessions.Load(server.MCPServerName)
	if !ok || sessions == nil {
		return
	}

	clientSessions, ok := sessions.(*sync.Map)
	if !ok || clientSessions == nil {
		return
	}

	sess, ok := clientSessions.LoadAndDelete(clientID(server, clientScope))
	if !ok || sess == nil {
		return
	}

	if s, ok := sess.(*Client); ok && s.ClientSession != nil {
		s.Close()
		_ = s.Wait()
	}
}

// CloseClientInstance closes the acquired client without evicting a replacement
// installed by an overlapping request for the same server and scope.
func (sm *SessionManager) CloseClientInstance(server ServerConfig, clientScope string, client *Client) {
	if sessions, ok := sm.sessions.Load(server.MCPServerName); ok {
		if clientSessions, ok := sessions.(*sync.Map); ok {
			clientSessions.CompareAndDelete(clientID(server, clientScope), client)
		}
	}
	_ = client.Close()
	_ = client.Wait()
}

// LaunchServer will ensure that the server is deployed
func (sm *SessionManager) LaunchServer(ctx context.Context, serverConfig ServerConfig) (ServerConfig, error) {
	return sm.ensureDeployment(ctx, serverConfig, true)
}

// LaunchServerForProxy is LaunchServer for a request the caller proxies to the returned configuration at once,
// through a client from HTTPClientForServer. That client enforces the remote MCP URL policy on the addresses it
// dials, so this skips LaunchServer's own resolution of a remote server's URL, which would add DNS lookups to
// every request.
func (sm *SessionManager) LaunchServerForProxy(ctx context.Context, serverConfig ServerConfig) (ServerConfig, error) {
	return sm.ensureDeployment(ctx, serverConfig, false)
}

// ShutdownServer will close the connections to the MCP server and remove all of the resources.
func (sm *SessionManager) ShutdownServer(ctx context.Context, serverName string) error {
	return sm.shutdownServer(ctx, serverName, true)
}

// ShutdownIdleServer will close the connections to the MCP server and remove all of the resources except for the volumes.
func (sm *SessionManager) ShutdownIdleServer(ctx context.Context, serverName string) error {
	return sm.shutdownServer(ctx, serverName, false)
}

func (sm *SessionManager) shutdownServer(ctx context.Context, serverName string, hardShutdown bool) error {
	sm.closeClients(serverName)

	return sm.backend.shutdownServer(ctx, serverName, hardShutdown)
}

func (sm *SessionManager) closeClients(serverName string) {
	sm.contextLock.Lock()
	if sm.sessionCtx == nil {
		sm.contextLock.Unlock()
		return
	}
	sm.contextLock.Unlock()

	sessions, ok := sm.sessions.LoadAndDelete(serverName)
	if !ok || sessions == nil {
		return
	}

	clientSessions, ok := sessions.(*sync.Map)
	if !ok || clientSessions == nil {
		return
	}

	clientSessions.Range(func(_, session any) bool {
		if s, ok := session.(*Client); ok && s.ClientSession != nil {
			s.Close()
			_ = s.Wait()
		}
		return true
	})
}

// RestartServerDeployment restarts the server in the currently used backend, if the backend supports it.
// If the backend does not support restarts, then an [ErrNotSupportedByBackend] error is returned.
func (sm *SessionManager) RestartServerDeployment(ctx context.Context, server ServerConfig) error {
	if err := validateDeployment(ctx, server, sm.ValidationOptions()); err != nil {
		return err
	}
	return sm.backend.restartServer(ctx, server)
}

func (sm *SessionManager) ensureDeployment(ctx context.Context, server ServerConfig, validateRemoteURL bool) (ServerConfig, error) {
	if server.Runtime == types.RuntimeRemote {
		if server.URL == "" {
			return ServerConfig{}, fmt.Errorf("MCP server %s needs to update its URL", server.MCPServerDisplayName)
		}

		if validateRemoteURL && server.TunnelName == "" {
			if err := ValidateRemoteMCPURL(ctx, server.URL, sm.RemoteMCPURLValidationConfig()); err != nil {
				return ServerConfig{}, err
			}
		}
	}

	ctx, cancel := context.WithTimeout(ctx, server.StartupTimeout)
	defer cancel()

	return sm.backend.ensureServerDeployment(ctx, server)
}

func (sm *SessionManager) deployServer(ctx context.Context, server ServerConfig) error {
	if err := validateDeployment(ctx, server, sm.ValidationOptions()); err != nil {
		return err
	}
	return sm.backend.deployServer(ctx, server)
}

// ValidateRemoteMCPURL rejects remote MCP URLs that resolve to blocked local address ranges.
func ValidateRemoteMCPURL(ctx context.Context, rawURL string, config RemoteMCPURLValidationConfig) error {
	if strings.TrimSpace(rawURL) == "" {
		return nil
	}
	if config.AllowLocalhostMCP && config.AllowPrivateIPMCP && config.AllowLinkLocalMCP {
		return nil
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("failed to parse MCP server URL: %w", err)
	}

	hostname := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !config.AllowLocalhostMCP && (hostname == "localhost" || strings.HasSuffix(hostname, ".localhost")) {
		return BlockedURLError(rawURL, "loopback")
	}

	// LookupHost handles literal IP addresses and hostnames consistently.
	addrs, err := net.DefaultResolver.LookupHost(ctx, hostname)
	if err != nil {
		return fmt.Errorf("failed to resolve MCP server URL hostname: %w", err)
	}

	for _, addr := range addrs {
		// Drop any IPv6 zone (fe80::1%eth0), which net.ParseIP rejects, so scoped literals are still classified.
		addr, _, _ = strings.Cut(addr, "%")
		ip := net.ParseIP(addr)
		if ip == nil {
			continue
		}

		if !config.AllowLocalhostMCP && safehttp.IsLoopback(ip) {
			return BlockedURLError(rawURL, "loopback")
		}
		if !config.AllowPrivateIPMCP && safehttp.IsPrivate(ip) {
			return BlockedURLError(rawURL, "private")
		}
		if !config.AllowLinkLocalMCP && safehttp.IsLinkLocal(ip) {
			return BlockedURLError(rawURL, "link-local")
		}
	}

	return nil
}

// BlockedURLError says why the address policy refuses rawURL, given the reason of a safehttp.BlockedAddressError. It
// never names the address the URL resolved to: callers can set remote URLs, and must not learn from a refusal what
// internal hostnames resolve to.
func BlockedURLError(rawURL, reason string) error {
	switch reason {
	case "loopback", "unspecified":
		return fmt.Errorf("MCP server URL must not be a localhost URL: %s", rawURL)
	case "private":
		return fmt.Errorf("MCP server URL must not resolve to a private IP address: %s", rawURL)
	default:
		// Link-local and cloud metadata addresses.
		return fmt.Errorf("MCP server URL must not resolve to a link-local address: %s", rawURL)
	}
}

func serverID(server ServerConfig) string {
	// The user ID is not part of the server ID.
	server.UserID = ""
	// Audit attribution belongs to the client session, not the shared deployment.
	server.AuditLogMetadata = nil
	// Neither are the passthrough header values since they are per-user.
	server.PassthroughHeaderValues = nil
	// The Webhooks are handled dynamically and are not part of the server ID.
	server.Webhooks = nil
	// Nor is the OAuth grant a connection uses, which is per caller.
	server.OAuthGrant = nil
	// Attribution selection is applied by the gateway, without changing the deployment.
	server.InjectObotHeaders = nil

	// File values are dynamic and can be updated in place.
	// Keep file env keys, but clear file contents before hashing.
	files := make([]File, 0, len(server.Files))
	for _, f := range server.Files {
		if f.Dynamic {
			files = append(files, File{
				EnvKey: f.EnvKey,
			})
		} else {
			files = append(files, f)
		}
	}
	server.Files = files

	return "mcp" + utils.Digest(server)
}

func clientID(server ServerConfig, clientScope string) string {
	return serverID(server) + utils.Digest(server.PassthroughHeaderValues) + utils.Digest(server.UserID) + clientScope
}

func errCapacityUnsupported(sm *SessionManager) error {
	backend := runtimeBackendDocker
	if sm != nil {
		backend = sm.runtimeBackend
	}
	return &ErrNotSupportedByBackend{Feature: "capacity info", Backend: backend}
}

// GetCapacityInfo returns capacity information for the MCP namespace.
// Only available when using the Kubernetes backend.
func (sm *SessionManager) GetCapacityInfo(ctx context.Context) (types.MCPCapacityInfo, error) {
	if sm == nil || !IsKubernetesBackend(sm.runtimeBackend) {
		return types.MCPCapacityInfo{}, errCapacityUnsupported(sm)
	}
	return sm.backend.(*kubernetesBackend).GetCapacityInfo(ctx), nil
}

// GetCapacityInfoForServers returns capacity information for the given MCP server deployments.
// Only available when using the Kubernetes backend.
func (sm *SessionManager) GetCapacityInfoForServers(ctx context.Context, serverNames []string) (types.MCPCapacityInfo, error) {
	if sm == nil || !IsKubernetesBackend(sm.runtimeBackend) {
		return types.MCPCapacityInfo{}, errCapacityUnsupported(sm)
	}
	return sm.backend.(*kubernetesBackend).GetCapacityInfoForServers(ctx, serverNames), nil
}
