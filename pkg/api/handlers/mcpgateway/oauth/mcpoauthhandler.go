package oauth

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"golang.org/x/oauth2"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	obotOAuthClientName  = "Obot MCP OAuth"
	figmaMCPURL          = "https://mcp.figma.com/mcp"
	figmaOAuthClientName = "Claude Code"
)

var (
	errStaticOAuthCredentialsNotConfigured = errors.New("static OAuth credentials are not configured")
)

type MCPOAuthHandlerFactory struct {
	baseURL                   string
	mcpSessionManager         *mcp.SessionManager
	client                    kclient.Client
	stateMgr                  *stateManager
	tokenStore                mcp.GlobalTokenStore
	secretBindingAllowedLabel string
	cimdDocumentURL           string
	resolveOAuthClient        func(context.Context, kclient.Client, string) (v1.OAuthClient, error)
	// preconfiguredOAuth stores the OAuth grants administrators preconfigure for the remote components of shared vMCPs.
	preconfiguredOAuth *vmcpconfig.PreconfiguredOAuthStore
}

type mcpOAuthHandler struct {
	gatewayClient *client.Client
	stateMgr      *stateManager
	mcpID         string
	mcpURL        string
	tunnelName    string
	userID        string
	// initiatorUserID is the requesting Obot user; it differs from userID when the
	// token is owned by "system" (tool previews). See validateCapturedCallback.
	initiatorUserID    string
	oauthAuthRequestID string
	urlChan            chan string
	upstreamChallenge  string

	// catalogEntryName is the name of the catalog entry to fetch static OAuth credentials for.
	catalogEntryName  string
	credentialContext string
	redirectURL       string
	localLogin        bool

	// preconfiguredOAuth binds the authorization of a vMCP component's preconfigured OAuth to the administrator who
	// started it and to the component's definition. It is nil for every other authorization.
	preconfiguredOAuth *preconfiguredOAuthBinding
	// delegatedSetup binds the authorization of a user's upstream account through an agent to the user who started it
	// and to the page it returns to. It is nil for every other authorization.
	delegatedSetup *delegatedSetupBinding
}

func NewMCPOAuthHandlerFactory(baseURL string, sessionManager *mcp.SessionManager, client kclient.Client, gatewayClient *client.Client, globalTokenStore mcp.GlobalTokenStore, secretBindingAllowedLabel string, forceDynamicClient bool, preconfiguredOAuth *vmcpconfig.PreconfiguredOAuthStore) *MCPOAuthHandlerFactory {
	f := &MCPOAuthHandlerFactory{
		preconfiguredOAuth:        preconfiguredOAuth,
		baseURL:                   baseURL,
		mcpSessionManager:         sessionManager,
		client:                    client,
		stateMgr:                  newStateManager(gatewayClient, tokenExchangeClient(sessionManager)),
		tokenStore:                globalTokenStore,
		secretBindingAllowedLabel: secretBindingAllowedLabel,
	}

	if !forceDynamicClient && strings.HasPrefix(baseURL, "https://") {
		f.cimdDocumentURL = system.OAuthClientIDMetadataURL(baseURL)
	}

	return f
}

// tokenExchangeClient returns the function the OAuth callback uses to build the client for
// exchanging a code at the remote server's token endpoint: through the server's tunnel when
// it has one, and otherwise with the admin's egress policy.
func tokenExchangeClient(sessionManager *mcp.SessionManager) tokenClientFunc {
	if sessionManager == nil {
		return nil
	}
	return func(tunnelName string) (*http.Client, error) {
		return sessionManager.OAuthClientForServer(mcp.ServerConfig{TunnelName: tunnelName})
	}
}

// CheckForMCPAuth is called after the consent or vMCP handler validates request ownership.
func (f *MCPOAuthHandlerFactory) CheckForMCPAuth(req api.Context, mcpServer v1.MCPServer, mcpServerConfig mcp.ServerConfig, userID, mcpID, oauthAppAuthRequestID string) (string, error) {
	return f.checkForMCPAuth(req, mcpServer, mcpServerConfig, userID, mcpID, oauthAppAuthRequestID, false)
}

// CheckForMCPToolAuth also checks tools/list because some servers allow
// initialization anonymously and challenge only when tools are requested.
func (f *MCPOAuthHandlerFactory) CheckForMCPToolAuth(req api.Context, server v1.MCPServer, config mcp.ServerConfig, userID, mcpID, authRequestID string) (string, error) {
	return f.checkForMCPAuth(req, server, config, userID, mcpID, authRequestID, true)
}

func (f *MCPOAuthHandlerFactory) checkForMCPAuth(req api.Context, mcpServer v1.MCPServer, mcpServerConfig mcp.ServerConfig, userID, mcpID, oauthAppAuthRequestID string, listTools bool) (string, error) {
	if oauthAppAuthRequestID != "" && mcpServer.Spec.Manifest.Runtime == types.RuntimeVMCP {
		var request v1.OAuthAuthRequest
		if err := req.Get(&request, oauthAppAuthRequestID); err != nil {
			return "", err
		}

		if len(request.Spec.UpstreamOAuth) > 0 {
			connections := componentConnections(mcpServerConfig)
			var pending bool

			for _, requirement := range request.Spec.UpstreamOAuth {
				_, cfg, err := f.validateUpstreamRequirement(req, connections, requirement)
				if err != nil {
					return "", err
				}
				if cfg.OAuthGrant != nil {
					// Captured before the vMCP preconfigured OAuth for the component, which the user now uses instead.
					continue
				}

				completed, err := reconcileCapturedRequirement(req, request.Name, requirement)
				if err != nil {
					return "", err
				}

				if !completed {
					pending = true
				}
			}

			if pending {
				return compositeConsentURL(f.baseURL, mcpID, oauthAppAuthRequestID), nil
			}

			return "", nil
		}
	}

	if mcpServer.Spec.Manifest.Runtime == types.RuntimeVMCP {
		componentServers, err := f.componentServersForAuth(req, mcpServer, mcpServerConfig)
		if err != nil {
			return "", err
		}

		// Gate the number of parallel calls.
		limit := make(chan struct{}, 5)
		defer close(limit)

		// Prime the channel here so we can drain at the end
		for range cap(limit) {
			limit <- struct{}{}
		}

		var (
			needsOAuth bool
			checkErr   error
			lock       sync.RWMutex
		)

		for i, componentServer := range componentServers {
			if componentServer.Spec.Manifest.Runtime != types.RuntimeRemote {
				continue
			}

			lock.RLock()
			if needsOAuth || checkErr != nil {
				lock.RUnlock()
				break
			}

			lock.RUnlock()

			<-limit

			go func() {
				defer func() {
					limit <- struct{}{}
				}()

				_, componentConfig, err := f.mcpSessionManager.ServerForAction(req.Context(), mcpServerConfig.Components[i].ConnectID(), req.User)
				if err != nil {
					return
				}

				u, err := f.CheckForMCPAuth(req, componentServer, componentConfig, userID, componentServer.Name, oauthAppAuthRequestID)
				if err != nil {
					lock.Lock()
					defer lock.Unlock()

					if req.Context().Err() != nil {
						checkErr = fmt.Errorf("failed to check component server OAuth: %w", req.Context().Err())
					} else {
						checkErr = fmt.Errorf("failed to check component server %s OAuth: %w", componentServer.Name, err)
					}

					return
				}

				if u != "" {
					lock.Lock()
					defer lock.Unlock()
					needsOAuth = true
				}
			}()
		}

		// Wait for everything to finish
		for range cap(limit) {
			<-limit
		}

		if checkErr != nil {
			return "", checkErr
		}

		if needsOAuth {
			// At least one component requires OAuth.
			slog.Info("Aggregate MCP server requires component OAuth authentication", "mcpID", mcpID)

			return compositeConsentURL(f.baseURL, mcpID, oauthAppAuthRequestID), nil
		}

		// No component requires OAuth
		slog.Info("Aggregate MCP server passed OAuth check with no pending component authentication", "mcpID", mcpID)

		return "", nil
	} else if mcpServerConfig.Runtime != types.RuntimeRemote {
		// Not a remote or vMCP server, no OAuth required
		return "", nil
	} else if mcpServerConfig.OAuthGrant != nil {
		// The vMCP preconfigures OAuth for this component, which the connection uses in place of the caller's own: the
		// caller never authorizes it. One that no longer works is an administrator's to authorize again, and the
		// gateway says so when the component is reached.
		return "", nil
	}

	if mcpServerConfig.TunnelName == "" {
		if err := mcp.ValidateRemoteMCPURL(req.Context(), mcpServerConfig.URL, f.mcpSessionManager.RemoteMCPURLValidationConfig()); err != nil {
			return "", err
		}
	}

	if mcpServerConfig.MCPServerInstanceID != "" {
		mcpID = mcpServerConfig.MCPServerInstanceID
	}

	oauthHandler, opt, err := f.prepareUpstreamOAuth(req, mcpServer, mcpServerConfig, userID, mcpID, oauthAppAuthRequestID)
	if err != nil {
		return "", err
	}

	staticOAuthPending, err := f.staticOAuthPending(req.Context(), mcpServer, oauthHandler)
	if err != nil {
		return "", err
	}

	errChan := make(chan error, 1)

	go func() {
		defer close(errChan)

		errChan <- func() error {
			client, err := f.mcpSessionManager.ClientForMCPServerForOAuthCheck(req.Context(), mcpServerConfig, opt)
			if err != nil {
				return fmt.Errorf("failed to get client for server %s: %w", mcpServer.Name, err)
			}
			defer f.mcpSessionManager.CloseClientInstance(mcpServerConfig, "Obot OAuth Check", client)

			if listTools {
				// Use the same OAuth handler as initialization so late challenges
				// publish their authorization URL through URLChan as well.
				for _, err := range client.Tools(req.Context(), nil) {
					if err != nil {
						return fmt.Errorf("failed to list tools for server %s: %w", mcpServer.Name, err)
					}
				}
			}
			return nil
		}()
	}()

	select {
	case err := <-errChan:
		if err != nil || !staticOAuthPending {
			return "", err
		}
		u, err := f.staticOAuthURL(req.Context(), mcpServerConfig, oauthHandler)
		if err != nil {
			return "", err
		}
		return f.localLoginURL(u, mcpServerConfig)
	case <-req.Context().Done():
		return "", fmt.Errorf("failed to check for MCP server OAuth: %w", req.Context().Err())
	case u := <-oauthHandler.URLChan():
		slog.Info("Remote MCP server requires OAuth authentication", "mcpID", mcpID)
		return f.localLoginURL(u, mcpServerConfig)
	}
}

func compositeConsentURL(baseURL, connectID, authRequestID string) string {
	query := url.Values{}
	if authRequestID != "" {
		query.Set("oauth_auth_request", authRequestID)
	}
	result := fmt.Sprintf("%s/auth/mcp/composite/%s", baseURL, connectID)
	if len(query) > 0 {
		result += "?" + query.Encode()
	}
	return result
}

func (f *MCPOAuthHandlerFactory) componentServersForAuth(req api.Context, mcpServer v1.MCPServer, mcpServerConfig mcp.ServerConfig) ([]v1.MCPServer, error) {
	if mcpServer.Spec.Manifest.Runtime == types.RuntimeVMCP {
		componentServers := make([]v1.MCPServer, 0, len(mcpServerConfig.Components))
		for _, component := range mcpServerConfig.Components {
			var componentServer v1.MCPServer
			key := kclient.ObjectKey{
				Namespace: mcpServer.Namespace,
				Name:      component.Name,
			}
			var err error
			if req.Storage != nil {
				err = req.Storage.Get(req.Context(), key, &componentServer)
			} else {
				err = f.client.Get(req.Context(), key, &componentServer)
			}
			if err != nil {
				return nil, fmt.Errorf("failed to get vMCP component server %q: %w", component.Name, err)
			}
			componentServers = append(componentServers, componentServer)
		}
		return componentServers, nil
	}

	return nil, nil
}

func (f *MCPOAuthHandlerFactory) oauthClientNameForServer(req api.Context, serverURL, oauthAuthRequestID string) (string, error) {
	if serverURL == figmaMCPURL {
		return figmaOAuthClientName, nil
	}

	return f.downstreamOAuthClientName(req, oauthAuthRequestID)
}

func (f *MCPOAuthHandlerFactory) downstreamOAuthClientName(req api.Context, oauthAuthRequestID string) (string, error) {
	if oauthAuthRequestID == "" {
		return "", nil
	}
	if f.resolveOAuthClient == nil {
		return "", fmt.Errorf("failed to resolve originating OAuth client: client resolver is not configured")
	}

	var authRequest v1.OAuthAuthRequest
	if err := req.Get(&authRequest, oauthAuthRequestID); err != nil {
		return "", fmt.Errorf("failed to get originating OAuth request %s: %w", oauthAuthRequestID, err)
	}
	if authRequest.Spec.ClientID == "" {
		return "", fmt.Errorf("originating OAuth request %s has no client ID", oauthAuthRequestID)
	}

	clientID := oauthAuthRequestClientID(authRequest)
	oauthClient, err := f.resolveOAuthClient(req.Context(), req.Storage, clientID)
	if err != nil {
		return "", fmt.Errorf("failed to resolve originating OAuth client %s: %w", clientID, err)
	}

	return oauthClient.Spec.Manifest.ClientName, nil
}

func (f *MCPOAuthHandlerFactory) staticOAuthPending(ctx context.Context, mcpServer v1.MCPServer, oauthHandler *mcpOAuthHandler) (bool, error) {
	remoteConfig := mcpServer.Spec.Manifest.RemoteConfig
	if mcpServer.Spec.Manifest.Runtime != types.RuntimeRemote || remoteConfig == nil || !remoteConfig.StaticOAuthRequired {
		return false, nil
	}

	conf, token, err := f.tokenStore.ForUserAndMCP(oauthHandler.userID, oauthHandler.mcpID, oauthHandler.mcpURL, oauthHandler.tunnelName).GetTokenConfig(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to check stored OAuth token for MCP server %s: %w", mcpServer.Name, err)
	}
	// The token this user's connection would send decides, not Status.UserHasAuthenticated. The status is synced by
	// the server's controller, from its owner's token, and lags a token that is removed or stops being usable. A token
	// that expired with no refresh token is not sent, and is removed when the connection is made
	// (mcp.ExpiredWithoutRefreshToken), so it counts as none. Otherwise a server that accepts requests without a token
	// would never ask the user to sign in again.
	return conf == nil || token == nil || token.AccessToken == "" || mcp.ExpiredWithoutRefreshToken(token), nil
}

func (f *MCPOAuthHandlerFactory) staticOAuthURL(ctx context.Context, serverConfig mcp.ServerConfig, oauthHandler *mcpOAuthHandler) (string, error) {
	callbackURL := oauthHandler.redirectURL
	if callbackURL == "" {
		callbackURL = system.MCPOAuthCallbackURL(f.baseURL)
	}
	metadata, err := f.mcpSessionManager.GetOAuthMetadata(ctx, serverConfig,
		"Obot MCP Gateway", callbackURL, true)
	if err != nil {
		return "", fmt.Errorf("failed to discover OAuth metadata for static OAuth server: %w", err)
	}

	authorizationServer, registration, err := staticOAuthMetadata(metadata, callbackURL)
	if err != nil {
		return "", err
	}

	clientID, clientSecret, err := oauthHandler.Lookup(ctx)
	if err != nil {
		return "", err
	}
	conf := &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  callbackURL,
		Endpoint: oauth2.Endpoint{
			AuthURL:   authorizationServer.AuthorizationEndpoint,
			TokenURL:  authorizationServer.TokenEndpoint,
			AuthStyle: oauth2.AuthStyleAutoDetect,
		},
	}
	if registration.Scope != "" {
		conf.Scopes = strings.Fields(registration.Scope)
	}

	resourceURL := mcp.ResolveOAuthResourceURL(authorizationServer.AuthorizationEndpoint, metadata.ResourceURL, serverConfig.URL)
	authURL, _, _, err := mcp.GetOAuthAuthorizationURL(ctx, oauthHandler, conf, authorizationServer.AuthorizationEndpoint, resourceURL)
	if err != nil {
		return "", err
	}
	slog.Info("Remote MCP server requires configured static OAuth authentication", "mcpID", oauthHandler.mcpID)
	return authURL, nil
}

func staticOAuthMetadata(metadata mcp.OAuthMetadata, redirectURL string) (mcp.AuthorizationServerMetadata, mcp.ClientRegistrationMetadata, error) {
	var authorizationServer mcp.AuthorizationServerMetadata
	if len(metadata.AuthorizationServerMetadata) > 0 {
		if err := json.Unmarshal(metadata.AuthorizationServerMetadata, &authorizationServer); err != nil {
			return authorizationServer, mcp.ClientRegistrationMetadata{}, fmt.Errorf("failed to parse authorization server metadata: %w", err)
		}
	}
	if authorizationServer.AuthorizationEndpoint == "" || authorizationServer.TokenEndpoint == "" {
		return authorizationServer, mcp.ClientRegistrationMetadata{}, fmt.Errorf("static OAuth is required but authorization server metadata was not found")
	}

	var registration mcp.ClientRegistrationMetadata
	if len(metadata.ClientRegistration) > 0 {
		if err := json.Unmarshal(metadata.ClientRegistration, &registration); err != nil {
			return authorizationServer, registration, fmt.Errorf("failed to parse OAuth client registration metadata: %w", err)
		}
	}

	return authorizationServer, mcp.AuthServerMetadataToClientRegistration(authorizationServer,
		"Obot MCP Gateway", redirectURL, registration.Scope), nil
}

func (f *MCPOAuthHandlerFactory) newMCPOAuthHandler(gatewayClient *client.Client, userID, mcpID, mcpURL, tunnelName, oauthAuthRequestID, catalogEntryName string) *mcpOAuthHandler {
	return &mcpOAuthHandler{
		gatewayClient:      gatewayClient,
		stateMgr:           f.stateMgr,
		userID:             userID,
		mcpID:              mcpID,
		mcpURL:             mcpURL,
		tunnelName:         tunnelName,
		oauthAuthRequestID: oauthAuthRequestID,
		catalogEntryName:   catalogEntryName,
		urlChan:            make(chan string, 1),
	}
}

func (m *mcpOAuthHandler) URLChan() <-chan string {
	return m.urlChan
}

func (m *mcpOAuthHandler) HandleAuthURL(ctx context.Context, _ string, authURL string) (bool, error) {
	select {
	case m.urlChan <- authURL:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	default:
		return false, nil
	}
}

func (m *mcpOAuthHandler) NewState(ctx context.Context, conf *oauth2.Config, resourceURL, verifier string) (string, <-chan mcp.CallbackPayload, error) {
	state := strings.ToLower(rand.Text())

	// Mark this pending state explicitly: hosted Obot may itself run on localhost.
	if m.localLogin {
		state = localLoginStatePrefix + state
	}

	// The channel is required by the nanobot CallbackHandler interface but is not used
	// in the Obot flow. The auth URL is handled via HandleAuthURL/URLChan, and the
	// callback arrives via a separate HTTP endpoint (oauthCallback) which looks up
	// the pending state from the DB directly.
	ch := make(chan mcp.CallbackPayload)

	if m.preconfiguredOAuth != nil {
		return state, ch, m.gatewayClient.CreateMCPOAuthGrantPendingState(ctx, m.userID, m.mcpID, m.mcpURL, m.tunnelName, m.preconfiguredOAuth.initiatorUserID, m.preconfiguredOAuth.definitionHash, state, verifier, resourceURL, conf)
	}
	if m.delegatedSetup != nil {
		return state, ch, m.gatewayClient.CreateMCPOAuthDelegatedSetupPendingState(ctx, m.userID, m.mcpID, m.mcpURL, m.tunnelName, m.delegatedSetup.initiatorUserID, m.delegatedSetup.returnPath, state, verifier, resourceURL, conf)
	}
	return state, ch, m.stateMgr.store(ctx, m.userID, m.initiatorUserID, m.mcpID, m.mcpURL, m.tunnelName, m.oauthAuthRequestID, state, verifier, resourceURL, conf, m.upstreamChallenge)
}

func (m *mcpOAuthHandler) Lookup(ctx context.Context) (string, string, error) {
	// If the server was created from a catalog entry, look up OAuth credentials by catalog entry name
	credentialContext := m.credentialContext
	if credentialContext == "" && m.catalogEntryName != "" {
		credentialContext = system.MCPOAuthCredentialName(m.catalogEntryName)
	}
	if credentialContext != "" {
		cred, err := m.gatewayClient.RevealCredential(ctx, []string{credentialContext}, system.StaticOAuthCredentialName)
		if err != nil && !errors.As(err, &client.CredentialNotFoundError{}) {
			return "", "", fmt.Errorf("failed to retrieve static OAuth credentials for MCP server %q: %w", m.mcpID, err)
		}
		if err == nil {
			clientID := cred.Secrets["CLIENT_ID"]
			clientSecret := cred.Secrets["CLIENT_SECRET"]
			if clientID != "" {
				return clientID, clientSecret, nil
			}
		}
	}

	return "", "", fmt.Errorf("%w for MCP server %s", errStaticOAuthCredentialsNotConfigured, m.mcpID)
}

// prepareUpstreamOAuth keeps credentials and redirect behavior identical for
// preflight checks and authorization started directly from a captured challenge.
func (f *MCPOAuthHandlerFactory) prepareUpstreamOAuth(req api.Context, mcpServer v1.MCPServer, mcpServerConfig mcp.ServerConfig, userID, mcpID, oauthAppAuthRequestID string) (*mcpOAuthHandler, mcp.ClientOption, error) {
	oauthHandler := f.newMCPOAuthHandler(req.GatewayClient, userID, mcpID, mcpServerConfig.URL, mcpServerConfig.TunnelName, oauthAppAuthRequestID, mcpServerConfig.MCPCatalogEntryName)
	oauthHandler.localLogin = mcpServerConfig.LocalhostCallbackEnabled
	if req.User != nil {
		oauthHandler.initiatorUserID = req.User.GetUID()
	}

	if mcpServer.Spec.VMCPID != "" || mcpServer.Spec.VMCPInstanceID != "" {
		credentialContext, _, err := vmcpconfig.ServerOAuthCredentialReference(req.Context(), f.client, mcpServer)
		if err != nil {
			return nil, mcp.ClientOption{}, fmt.Errorf("resolve VMCP OAuth credential: %w", err)
		}

		oauthHandler.credentialContext = credentialContext
	}

	if remote := mcpServer.Spec.Manifest.RemoteConfig; remote != nil && remote.StaticOAuthRequired {
		if _, _, err := oauthHandler.Lookup(req.Context()); err != nil {
			if errors.Is(err, errStaticOAuthCredentialsNotConfigured) {
				return nil, mcp.ClientOption{}, types.NewErrBadRequest("MCP server %s requires administrator static OAuth configuration", mcpServer.Name)
			}

			return nil, mcp.ClientOption{}, fmt.Errorf("check static OAuth credentials for MCP server %s: %w", mcpServer.Name, err)
		}
	}

	redirectURL, err := f.upstreamRedirectURL(req, mcpServerConfig, oauthAppAuthRequestID)
	if err != nil {
		return nil, mcp.ClientOption{}, err
	}

	oauthHandler.redirectURL = redirectURL

	oauthClientName, err := f.oauthClientNameForServer(req, mcpServerConfig.URL, oauthAppAuthRequestID)
	if err != nil {
		return nil, mcp.ClientOption{}, err
	}

	return oauthHandler, mcp.ClientOption{
		OAuthClientName:               oauthClientName,
		OAuthRedirectURL:              oauthHandler.redirectURL,
		OAuthClientIDMetadataDocument: f.clientMetadataForRedirect(oauthHandler.redirectURL),
		ClientName:                    obotOAuthClientName,
		TokenStorage:                  f.tokenStore.ForUserAndMCP(userID, mcpID, mcpServerConfig.URL, mcpServerConfig.TunnelName),
		CallbackHandler:               oauthHandler,
		ClientLookup:                  oauthHandler,
	}, nil
}
