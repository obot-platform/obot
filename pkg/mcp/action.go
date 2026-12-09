package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	vmcpaccess "github.com/obot-platform/obot/pkg/vmcp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	requestTimeUpdateInterval = 15 * time.Minute
)

var (
	actionEnvVarRegex = regexp.MustCompile(`\${([^}]+)}`)

	// ErrMissingRequiredConfig matches the error returned when a server lacks required
	// configuration, so callers can ask the user for it rather than fail.
	ErrMissingRequiredConfig = errors.New("missing required config")
)

// watchRequestKey marks a request that only watches a server (ContextForWatch).
type watchRequestKey struct{}

// missingRequiredConfigError keeps the underlying error, and so its message and HTTP status,
// while letting errors.Is match ErrMissingRequiredConfig.
type missingRequiredConfigError struct {
	err error
}

// PreconfiguredOAuthError reports that the preconfigured OAuth a vMCP holds for a component cannot be used by an
// agent: it was marked invalid, or the component's upstream URL is not the one it was authorized for. The agent is
// refused the component rather than connected without the grant, until an administrator authorizes it again on the
// vMCP. A user's connection is never refused this way: it takes the grant whatever its state, and the token store
// refuses one that does not work when the connection asks it for a token (applyPreconfiguredOAuth).
type PreconfiguredOAuthError struct {
	VMCPID      string
	ComponentID string
	Reason      string
}

func (e missingRequiredConfigError) Error() string {
	return e.err.Error()
}

func (e missingRequiredConfigError) Unwrap() []error {
	return []error{e.err, ErrMissingRequiredConfig}
}

func (sm *SessionManager) ServerForActionWithConnectID(ctx context.Context, id string, user kuser.Info) (string, v1.MCPServer, ServerConfig, error) {
	id, server, config, _, err := sm.serverForActionWithConnectID(ctx, id, user, false)
	return id, server, config, err
}

func (sm *SessionManager) ServerForActionWithConnectIDAllowMissingConfig(ctx context.Context, id string, user kuser.Info) (string, v1.MCPServer, ServerConfig, []string, error) {
	return sm.serverForActionWithConnectID(ctx, id, user, true)
}

func (sm *SessionManager) serverForActionWithConnectID(ctx context.Context, id string, user kuser.Info, allowMissingConfig bool) (string, v1.MCPServer, ServerConfig, []string, error) {
	userID := user.GetUID()
	if vmcp, instance, err := vmcpaccess.ResolveConnectID(ctx, sm.storageClient, id, userID); err != nil {
		return "", v1.MCPServer{}, ServerConfig{}, nil, err
	} else if vmcp != nil {
		server, config, err := sm.serverForVMCPAction(ctx, id, user, vmcp, instance)
		if err != nil {
			return "", v1.MCPServer{}, ServerConfig{}, nil, err
		}
		return id, server, config, nil, nil
	}

	server, instance, err := sm.serverOrInstanceFromConnectURL(ctx, id, userID)
	if err != nil {
		return "", v1.MCPServer{}, ServerConfig{}, nil, err
	}

	switch {
	case instance.Name != "":
		server, config, missingConfig, err := sm.serverFromMCPServerInstance(ctx, instance, componentOwner(user, instance.Spec.UserID), allowMissingConfig)
		if err == nil {
			err = sm.applyPreconfiguredOAuth(ctx, user, server, &config)
		}
		return instance.Name, server, config, missingConfig, err
	case server.Name != "":
		owner, err := serverOwner(user, server)
		if err != nil {
			return "", v1.MCPServer{}, ServerConfig{}, nil, err
		}
		config, missingConfig, err := sm.serverConfigForAction(ctx, server, owner, allowMissingConfig)
		if err == nil {
			err = sm.applyPreconfiguredOAuth(ctx, user, server, &config)
		}
		return server.Name, server, config, missingConfig, err
	default:
		return "", v1.MCPServer{}, ServerConfig{}, nil, fmt.Errorf("unknown MCP server ID %s", id)
	}
}

// serverOwner returns whom a connection of user to server is used as: user itself, or the pair of an agent acting on
// behalf of a user and that user, for the component server of what the user set up through the agent, which only that
// agent acting for that user reaches, through the composite loopback of its connection.
func serverOwner(user kuser.Info, server v1.MCPServer) (string, error) {
	if !principal.IsDelegatedOwner(server.Spec.UserID) {
		return user.GetUID(), nil
	}
	if !principal.OwnedByCaller(user, server.Spec.UserID) {
		return "", types.NewErrForbidden("MCP server belongs to another user's setup through an agent")
	}
	return server.Spec.UserID, nil
}

// componentOwner returns whom a connection owned by owner is used as, for user: the pair of an agent acting on behalf
// of a user and that user (principal.DelegatedOwner), when the connection is what the user set up through the agent, so
// that its configuration, headers and upstream token are the pair's; and otherwise the caller itself, which
// serverFromMCPServerInstance requires to be the owner.
func componentOwner(user kuser.Info, owner string) string {
	if principal.IsDelegatedOwner(owner) && principal.OwnedByCaller(user, owner) {
		return owner
	}
	return user.GetUID()
}

func (e *PreconfiguredOAuthError) Error() string {
	return fmt.Sprintf("the preconfigured OAuth of vMCP %q for component %q cannot be used: %s", e.VMCPID, e.ComponentID, e.Reason)
}

// applyPreconfiguredOAuth makes the connection of user, a user or an agent, to a vMCP component's server use the OAuth
// that the vMCP preconfigures for the component (vmcpaccess.PreconfiguredOAuthStore.SelectGrants), if it holds one.
// This is where the token of every request to a component is chosen, for shared and dedicated component servers alike,
// since both reach the component hop through here, and so the one place that decides whose account a request acts as
// upstream. The caller's own encoded owner stays the connection's UserID, so sessions, caches and audit stay the
// caller's own; only the token (ServerConfig.OAuthTokenKey) is the grant's.
//
// For a user, a held grant replaces their own OAuth for the component whatever its state: the user is never asked to
// authorize the component (ServerConfig.OAuthGrant is how every prompt for it knows), and their own token for it, if
// they have one, is not used. A grant that does not work, or that is bound to another URL than config.URL, the URL
// this connection reaches, gives no token (the token store refuses it, as mcp.ErrOAuthGrantInvalid), and the user is
// told that an administrator must authorize it again, never prompted. Without a grant, the user's own token is used, as
// it always was. Only a personal vMCP's components are never looked up: a personal vMCP holds no grants.
//
// For an agent, only the components that the profiles naming it grant use the vMCP's grants. A grant that is invalid or
// bound to another URL fails the connection with PreconfiguredOAuthError: the agent never sends a grant to an upstream
// it was not authorized for, and never connects without it. Without a grant, the connection uses no token, and an
// upstream that asks for one is reported to the agent as needing OAuth.
func (sm *SessionManager) applyPreconfiguredOAuth(ctx context.Context, user kuser.Info, server v1.MCPServer, config *ServerConfig) error {
	if config.Runtime != types.RuntimeRemote || server.Spec.VMCPComponentID == "" || sm.preconfiguredOAuth == nil {
		return nil
	}
	agent := principal.IsAgent(user)
	vmcpID := server.Spec.VMCPID
	if server.Spec.VMCPInstanceID != "" {
		var instance v1.VMCPInstance
		if err := sm.getCached(ctx, kclient.ObjectKey{Namespace: server.Namespace, Name: server.Spec.VMCPInstanceID}, &instance); err != nil {
			return fmt.Errorf("get vMCP instance of component server %q: %w", server.Name, err)
		}
		vmcpID = instance.Spec.Manifest.VMCPID
	}
	var vmcp v1.VMCP
	if err := sm.getCached(ctx, kclient.ObjectKey{Namespace: server.Namespace, Name: vmcpID}, &vmcp); err != nil {
		return fmt.Errorf("get vMCP of component server %q: %w", server.Name, err)
	}
	if vmcp.Spec.UserID != "" {
		return nil
	}
	components := vmcpaccess.ComponentsForInstance(vmcp, v1.VMCPInstance{})
	if agent {
		// Only the components that the profiles naming the agent grant use the vMCP's grants, as only they are enabled
		// for it; an agent is matched by its ID alone. A user is not filtered here: the composite loopback that reaches
		// this carries none of the user's groups to match profiles with again. What keeps a user off a component's grant
		// is authorization before this, not the user's connections, which exist for every shared component of the
		// vMCP: the loopback token's authorized_mcp_ids name only the components enabled for them (authz
		// IsCompositeMCPRequest); no user owns a shared component server, so the API's server routes refuse it to
		// everyone but administrators (MCPServerSpec.IsOwnedBy); and a dedicated component server exists only for a
		// component enabled for its user.
		components = vmcpaccess.EnabledComponents(user, vmcp, components)
	}
	// A component the vMCP no longer has is enabled for no one, and the vMCP controller deletes its grant with it.
	index := slices.IndexFunc(components, func(c types.VMCPComponent) bool { return c.ID == server.Spec.VMCPComponentID })
	if index < 0 {
		return nil
	}
	component := components[index]
	// A component whose grant the vMCP's status doesn't record holds none, so most connections, to components without
	// preconfigured OAuth, never query the grants.
	if !vmcpaccess.MayHoldGrant(vmcp, component.ID) {
		return nil
	}
	// The grant is selected again for every connection, so that it is checked when it is used. Its URL is checked below,
	// for an agent, and by the token store, for everyone, against the one the connection reaches.
	grants, err := sm.preconfiguredOAuth.SelectGrants(ctx, vmcp, []types.VMCPComponent{component})
	if err != nil {
		return err
	}
	grant := grants[0]
	switch {
	case !grant.Held():
		return nil
	case !agent:
	case !grant.Usable():
		return &PreconfiguredOAuthError{VMCPID: vmcp.Name, ComponentID: component.ID, Reason: grant.InvalidReason}
	case grant.URL != config.URL:
		// config.URL is the authority.
		return &PreconfiguredOAuthError{VMCPID: vmcp.Name, ComponentID: component.ID, Reason: vmcpaccess.GrantTargetMismatch}
	}
	config.OAuthGrant = newOAuthGrantRef(grant)
	return nil
}

// getCached reads obj from the controllers' cache (storageCache), for lookups made on every request to a vMCP
// component, which then never reach storage. Something the cache doesn't have yet, such as an instance created a
// moment ago, is read from storage. A change to a vMCP's components or profiles applies once the cache has it, within
// moments. Its preconfigured OAuth grants are read from the database (SelectGrants), so a revoked grant stops applying
// at once. A newly authorized grant applies once the cache has the vMCP's status that records it (MayHoldGrant), also
// within moments: until then, the grant is not looked up.
func (sm *SessionManager) getCached(ctx context.Context, key kclient.ObjectKey, obj kclient.Object) error {
	if sm.storageCache != nil {
		if err := sm.storageCache.Get(ctx, key, obj); !apierrors.IsNotFound(err) {
			return err
		}
	}
	return sm.storageClient.Get(ctx, key, obj)
}

func (sm *SessionManager) ServerForAction(ctx context.Context, id string, user kuser.Info) (v1.MCPServer, ServerConfig, error) {
	userID := user.GetUID()
	if system.IsMCPServerInstanceID(id) {
		_, server, config, _, err := sm.serverForActionWithConnectID(ctx, id, user, false)
		return server, config, err
	}
	if vmcp, instance, err := vmcpaccess.ResolveConnectID(ctx, sm.storageClient, id, userID); err != nil {
		return v1.MCPServer{}, ServerConfig{}, err
	} else if vmcp != nil {
		return sm.serverForVMCPAction(ctx, id, user, vmcp, instance)
	}

	var server v1.MCPServer
	if err := sm.storageClient.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: id}, &server); err != nil {
		return server, ServerConfig{}, err
	}

	if server.Spec.VMCPID != "" {
		// The gateway only reaches shared vMCP components through the caller's connection to them.
		connectionID, err := sm.sharedVMCPComponentConnection(ctx, server, userID)
		if err != nil {
			return server, ServerConfig{}, err
		}
		_, componentServer, serverConfig, _, err := sm.serverForActionWithConnectID(ctx, connectionID, user, false)
		return componentServer, serverConfig, err
	}

	owner, err := serverOwner(user, server)
	if err != nil {
		return server, ServerConfig{}, err
	}
	serverConfig, _, err := sm.serverConfigForAction(ctx, server, owner, false)
	if err == nil {
		err = sm.applyPreconfiguredOAuth(ctx, user, server, &serverConfig)
	}
	return server, serverConfig, err
}

// sharedVMCPComponentConnection returns the name of the user's connection to a shared vMCP component server.
func (sm *SessionManager) sharedVMCPComponentConnection(ctx context.Context, server v1.MCPServer, userID string) (string, error) {
	var connections v1.MCPServerInstanceList
	if err := sm.storageClient.List(ctx, &connections,
		kclient.InNamespace(server.Namespace),
		kclient.MatchingFields{
			"spec.mcpServerName": server.Name,
			"spec.userID":        userID,
		},
	); err != nil {
		return "", err
	}
	for _, connection := range connections.Items {
		if connection.Spec.VMCPInstanceID != "" && connection.Spec.VMCPComponentID == server.Spec.VMCPComponentID && connection.DeletionTimestamp.IsZero() {
			return connection.Name, nil
		}
	}
	return "", types.NewErrBadRequest("connect to vMCP %s to use its shared component %s", server.Spec.VMCPID, server.Name)
}

func (sm *SessionManager) serverForVMCPAction(ctx context.Context, id string, user kuser.Info, vmcp *v1.VMCP, instance *v1.VMCPInstance) (v1.MCPServer, ServerConfig, error) {
	config, err := sm.serverConfigForVMCP(ctx, vmcp, instance, user)
	if err != nil {
		return v1.MCPServer{}, ServerConfig{}, err
	}
	return v1.MCPServer{
		Name:      id,
		Namespace: config.MCPServerNamespace,
		Spec: v1.MCPServerSpec{
			Manifest: types.MCPServerManifest{
				Name:    config.MCPServerDisplayName,
				Runtime: types.RuntimeVMCP,
			},
			UserID: config.OwnerUserID,
			VMCPID: vmcp.Name,
		},
	}, config, nil
}

func (sm *SessionManager) serverOrInstanceFromConnectURL(ctx context.Context, id, userID string) (v1.MCPServer, v1.MCPServerInstance, error) {
	switch {
	case system.IsMCPServerInstanceID(id):
		var instance v1.MCPServerInstance
		return v1.MCPServer{}, instance, sm.storageClient.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: id}, &instance)
	case system.IsMCPServerID(id):
		var server v1.MCPServer
		if err := sm.storageClient.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: id}, &server); err != nil {
			return v1.MCPServer{}, v1.MCPServerInstance{}, err
		}

		if !server.Spec.IsSingleUser() && server.Spec.VMCPID == "" {
			var instances v1.MCPServerInstanceList
			if err := sm.storageClient.List(ctx, &instances,
				kclient.InNamespace(system.DefaultNamespace),
				kclient.MatchingFields{
					"spec.mcpServerName": id,
					"spec.userID":        userID,
					"spec.template":      "false",
					"spec.compositeName": "",
				},
			); err != nil {
				return v1.MCPServer{}, v1.MCPServerInstance{}, err
			}
			if len(instances.Items) == 0 {
				return v1.MCPServer{}, v1.MCPServerInstance{}, types.NewErrNotFound("user has not configured an instance of MCP server %s", id)
			}

			slices.SortFunc(instances.Items, func(a, b v1.MCPServerInstance) int {
				return a.CreationTimestamp.Compare(b.CreationTimestamp.Time)
			})

			return v1.MCPServer{}, instances.Items[0], nil
		}

		return server, v1.MCPServerInstance{}, nil
	default:
		return v1.MCPServer{}, v1.MCPServerInstance{}, types.NewErrBadRequest("invalid MCP connection ID %s", id)
	}
}

func (sm *SessionManager) serverFromMCPServerInstance(ctx context.Context, instance v1.MCPServerInstance, userID string, allowMissingConfig bool) (v1.MCPServer, ServerConfig, []string, error) {
	if instance.Spec.UserID != userID {
		return v1.MCPServer{}, ServerConfig{}, nil, types.NewErrForbidden("MCP server instance belongs to another user")
	}
	var server v1.MCPServer
	if err := sm.storageClient.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: instance.Spec.MCPServerName}, &server); err != nil {
		return server, ServerConfig{}, nil, err
	}

	if server.Spec.NeedsURL {
		if allowMissingConfig {
			return server, ServerConfig{}, []string{"URL"}, nil
		}
		return server, ServerConfig{}, nil, missingRequiredConfigError{err: types.NewErrBadRequest("mcp server %s needs to update its URL", server.Name)}
	}

	addExtractedEnvVars(&server)

	var scope string
	if server.Spec.VMCPID != "" {
		component, err := vmcpaccess.ServerInstanceComponent(ctx, sm.storageClient, instance, server)
		if err != nil {
			return server, ServerConfig{}, nil, err
		}
		server.Spec.Manifest.Config = vmcpaccess.ComponentConfig(component)
		server.Spec.Manifest.StaticConfigurationRevision = component.CatalogEntry.Manifest.StaticConfigurationRevision
		instance.Spec.Config = server.Spec.Manifest.UserConfig()
		scope = server.Spec.VMCPID
	} else if server.Spec.MCPCatalogID != "" {
		scope = server.Spec.MCPCatalogID
	} else if server.Spec.PowerUserWorkspaceID != "" {
		scope = server.Spec.PowerUserWorkspaceID
	} else {
		scope = instance.Spec.UserID
	}

	cred, err := sm.gatewayClient.RevealCredential(ctx, []string{server.CredentialContext(instance.Spec.UserID)}, server.Name)
	if err != nil && !errors.As(err, &gateway.CredentialNotFoundError{}) {
		return server, ServerConfig{}, nil, fmt.Errorf("failed to find credential: %w", err)
	}

	catalogName, err := sm.catalogNameForServer(ctx, server, true)
	if err != nil {
		return server, ServerConfig{}, nil, err
	}

	mergedEnv, err := MergeBoundCreds(ctx, sm.localCachedClient, sm.obotNamespace, server.Spec.Manifest.Config, cred.Secrets, sm.secretBindingAllowedLabel)
	if err != nil {
		return server, ServerConfig{}, nil, fmt.Errorf("failed to resolve secret bindings: %w", err)
	}

	resolvedServer, err := ResolveServerStaticConfiguration(ctx, sm.gatewayClient, server)
	if err != nil {
		return server, ServerConfig{}, nil, err
	}

	serverConfig, missingConfig, err := ServerToServerConfig(resolvedServer, instance.ValidConnectURLs(sm.baseURL), userID, scope, catalogName, mergedEnv, sm.devMode)
	if err != nil {
		return server, ServerConfig{}, nil, err
	}
	if instance.Spec.VMCPInstanceID != "" {
		serverConfig.MCPServerInstanceID = instance.Name
	}

	instanceCredEnv, err := sm.serverInstanceCredEnv(ctx, instance)
	if err != nil {
		return server, ServerConfig{}, nil, err
	}

	var missingInstanceConfig []string
	serverConfig.PassthroughHeaderNames, serverConfig.PassthroughHeaderValues, missingInstanceConfig = serverInstanceHeaders(instance, instanceCredEnv)
	missingConfig = append(missingConfig, missingInstanceConfig...)

	if serverConfig.Webhooks, err = sm.webhooksForServerConfig(serverConfig); err != nil {
		return server, ServerConfig{}, nil, err
	}

	if len(missingConfig) > 0 {
		if allowMissingConfig {
			return server, serverConfig, missingConfig, nil
		}
		return server, ServerConfig{}, missingConfig, missingRequiredConfigError{err: types.NewErrBadRequest("missing required config: %s", strings.Join(missingConfig, ", "))}
	}

	sm.updateLastRequestTime(ctx, &server)
	return server, serverConfig, nil, nil
}

// ServerConfigForDeployment builds configuration without requiring a personal connection.
// The caller must authorize management access to the server before calling this method.
func (sm *SessionManager) ServerConfigForDeployment(ctx context.Context, server v1.MCPServer) (ServerConfig, error) {
	config, _, err := sm.serverConfigForAction(ctx, server, server.Spec.UserID, false)
	return config, err
}

func (sm *SessionManager) serverConfigForAction(ctx context.Context, server v1.MCPServer, userID string, allowMissingConfig bool) (ServerConfig, []string, error) {
	if server.Spec.NeedsURL {
		if allowMissingConfig {
			return ServerConfig{}, []string{"URL"}, nil
		}
		return ServerConfig{}, nil, missingRequiredConfigError{err: types.NewErrBadRequest("mcp server %s needs to update its URL", server.Name)}
	}

	var scope string
	if server.Spec.VMCPID != "" {
		scope = server.Spec.VMCPID
	} else if server.Spec.MCPCatalogID != "" {
		scope = server.Spec.MCPCatalogID
	} else if server.Spec.PowerUserWorkspaceID != "" {
		scope = server.Spec.PowerUserWorkspaceID
	} else {
		scope = server.Spec.UserID
	}

	addExtractedEnvVars(&server)

	cred, err := sm.gatewayClient.RevealCredential(ctx, []string{server.CredentialContext(server.Spec.UserID)}, server.Name)
	if err != nil && !errors.As(err, &gateway.CredentialNotFoundError{}) {
		return ServerConfig{}, nil, fmt.Errorf("failed to find credential: %w", err)
	}

	mergedEnv, err := MergeBoundCreds(ctx, sm.localCachedClient, sm.obotNamespace, server.Spec.Manifest.Config, cred.Secrets, sm.secretBindingAllowedLabel)
	if err != nil {
		return ServerConfig{}, nil, fmt.Errorf("failed to resolve secret bindings: %w", err)
	}

	catalogName, err := sm.catalogNameForServer(ctx, server, false)
	if err != nil {
		return ServerConfig{}, nil, err
	}

	resolvedServer, err := ResolveServerStaticConfiguration(ctx, sm.gatewayClient, server)
	if err != nil {
		return ServerConfig{}, nil, err
	}

	serverConfig, missingConfig, err := ServerToServerConfig(resolvedServer, server.ValidConnectURLs(sm.baseURL), userID, scope, catalogName, mergedEnv, sm.devMode)
	if err != nil {
		return ServerConfig{}, nil, err
	}

	if serverConfig.Webhooks, err = sm.webhooksForServerConfig(serverConfig); err != nil {
		return ServerConfig{}, nil, err
	}

	if len(missingConfig) > 0 {
		if allowMissingConfig {
			return serverConfig, missingConfig, nil
		}

		serverName := server.Spec.Manifest.Name
		if serverName == "" {
			serverName = server.Name
		}
		return ServerConfig{}, missingConfig, missingRequiredConfigError{err: types.NewErrBadRequest("missing required config for server %q: %s", serverName, strings.Join(missingConfig, ", "))}
	}

	sm.updateLastRequestTime(ctx, &server)
	return serverConfig, nil, nil
}

func (sm *SessionManager) webhooksForServerConfig(serverConfig ServerConfig) ([]Webhook, error) {
	if serverConfig.ComponentMCPServer || serverConfig.SystemMCPServer || sm.webhookHelper == nil {
		return nil, nil
	}

	webhooks, err := sm.webhookHelper.GetWebhooksForMCPServer(serverConfig, sm.TransformObotHostname)
	if err != nil {
		return nil, err
	}

	slices.SortFunc(webhooks, func(a, b Webhook) int {
		if a.Name < b.Name {
			return -1
		}
		if a.Name > b.Name {
			return 1
		}
		return 0
	})

	return webhooks, nil
}

func (sm *SessionManager) catalogNameForServer(ctx context.Context, server v1.MCPServer, failOnEntryMissing bool) (string, error) {
	catalogName := server.Spec.MCPCatalogID
	if catalogName == "" {
		catalogName = server.Status.MCPCatalogID
	}
	if catalogName == "" {
		catalogName = server.Spec.PowerUserWorkspaceID
	}
	if server.Spec.MCPServerCatalogEntryName == "" {
		return catalogName, nil
	}

	// Composite and vMCP component servers run from the snapshot their parent holds and
	// are deliberately not garbage collected with their catalog entry, so a deleted entry
	// must not stop them from resolving. Every other server is collected along with its
	// entry, so it keeps failing rather than serving a server that is on its way out.
	entryMayBeMissing := server.Spec.VMCPComponentID != "" || (!failOnEntryMissing && server.Spec.CompositeName != "")
	if entryMayBeMissing && catalogName != "" {
		return catalogName, nil
	}

	var entry v1.MCPServerCatalogEntry
	if err := sm.storageClient.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: server.Spec.MCPServerCatalogEntryName}, &entry); err != nil {
		if apierrors.IsNotFound(err) && entryMayBeMissing {
			return system.DefaultCatalog, nil
		}
		return "", fmt.Errorf("failed to get MCP server catalog entry: %w", err)
	}

	if catalogName == "" {
		if catalogName = entry.Spec.MCPCatalogName; catalogName == "" {
			catalogName = entry.Spec.PowerUserWorkspaceID
		}
	}
	return catalogName, nil
}

// ContextForWatch marks ctx's request as one that only watches a server for changes. Watching is not activity: it
// neither keeps a server from going idle nor wakes one.
func ContextForWatch(ctx context.Context) context.Context {
	return context.WithValue(ctx, watchRequestKey{}, true)
}

// IsWatch reports whether ctx's request only watches a server for changes (ContextForWatch).
func IsWatch(ctx context.Context) bool {
	watch, _ := ctx.Value(watchRequestKey{}).(bool)
	return watch
}

func (sm *SessionManager) updateLastRequestTime(ctx context.Context, server *v1.MCPServer) {
	if IsWatch(ctx) || time.Since(server.Status.LastRequestTime.Time) <= requestTimeUpdateInterval {
		return
	}

	server.Status.LastRequestTime = metav1.Now()
	if err := sm.storageClient.Status().Update(ctx, server); err != nil && !apierrors.IsConflict(err) {
		// Ignore conflict errors because that just means another request likely beat us to updating here.
		slog.Warn("failed to update mcp server status", "error", err)
	}
}

func (sm *SessionManager) serverInstanceCredEnv(ctx context.Context, instance v1.MCPServerInstance) (map[string]string, error) {
	cred, err := sm.gatewayClient.RevealCredential(ctx, []string{serverInstanceCredentialContext(instance)}, instance.Name)
	if err != nil {
		if errors.As(err, &gateway.CredentialNotFoundError{}) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to find credential: %w", err)
	}

	return cred.Secrets, nil
}

func serverInstanceCredentialContext(instance v1.MCPServerInstance) string {
	return fmt.Sprintf("%s-%s", instance.Spec.UserID, instance.Name)
}

func serverInstanceHeaders(instance v1.MCPServerInstance, credEnv map[string]string) ([]string, []string, []string) {
	var headerNames, headerValues, missingHeaders []string
	for _, header := range instance.Spec.Config {
		if header.Usage != types.Header || !header.UserAllowed {
			continue
		}
		val := credEnv[header.Key]
		if val != "" && ConfigurationOptionValueValid(header.ToHeader(), credEnv) {
			headerNames = append(headerNames, header.Key)
			headerValues = append(headerValues, applyMCPServerInstanceHeaderPrefix(val, header.Prefix))
		} else if header.Required || val != "" {
			missingHeaders = append(missingHeaders, header.Key)
		}
	}

	return headerNames, headerValues, missingHeaders
}

func applyMCPServerInstanceHeaderPrefix(value, prefix string) string {
	if value == "" || strings.HasPrefix(value, prefix) {
		return value
	}
	return prefix + value
}

func extractEnvVars(text string) []string {
	if text == "" {
		return nil
	}

	matches := actionEnvVarRegex.FindAllStringSubmatch(text, -1)
	vars := make([]string, 0, len(matches))
	for _, match := range matches {
		if len(match) > 1 {
			vars = append(vars, match[1])
		}
	}

	return vars
}

func addExtractedEnvVars(server *v1.MCPServer) {
	existing := make(map[string]struct{})
	for _, env := range server.Spec.Manifest.Config {
		existing[env.Key] = struct{}{}
	}

	var toExtract []string
	switch server.Spec.Manifest.Runtime {
	case types.RuntimeUVX:
		if server.Spec.Manifest.UVXConfig != nil {
			toExtract = []string{server.Spec.Manifest.UVXConfig.Command}
			if len(server.Spec.Manifest.UVXConfig.Args) > 0 {
				toExtract = append(toExtract, server.Spec.Manifest.UVXConfig.Args...)
			}
		}
	case types.RuntimeNPX:
		if server.Spec.Manifest.NPXConfig != nil && len(server.Spec.Manifest.NPXConfig.Args) > 0 {
			toExtract = append(toExtract, server.Spec.Manifest.NPXConfig.Args...)
		}
	case types.RuntimeContainerized:
		if server.Spec.Manifest.ContainerizedConfig != nil {
			toExtract = []string{server.Spec.Manifest.ContainerizedConfig.Command}
			if len(server.Spec.Manifest.ContainerizedConfig.Args) > 0 {
				toExtract = append(toExtract, server.Spec.Manifest.ContainerizedConfig.Args...)
			}
		}
	case types.RuntimeRemote:
		if server.Spec.Manifest.RemoteConfig != nil {
			toExtract = []string{server.Spec.Manifest.RemoteConfig.URL}
		}
	}

	for _, v := range toExtract {
		for _, env := range extractEnvVars(v) {
			if _, exists := existing[env]; !exists {
				server.Spec.Manifest.Config = append(server.Spec.Manifest.Config, types.MCPConfig{
					Usage:       types.Env,
					Name:        env,
					Key:         env,
					Description: "Automatically detected variable",
					Sensitive:   true,
					Required:    true,
				})
			}
		}
	}
}
