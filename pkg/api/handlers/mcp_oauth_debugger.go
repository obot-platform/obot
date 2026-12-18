package handlers

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	gwtypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

const (
	OAuthDebuggerPendingStateMarker = "oauth-debugger"
)

// RegisterOAuthDebuggerClient registers an OAuth client for an MCP server and saves it for later debugger steps.
func (m *MCPHandler) RegisterOAuthDebuggerClient(req api.Context) error {
	server, serverConfig, err := m.oauthDebuggerServer(req)
	if err != nil {
		return err
	}
	return m.registerOAuthDebuggerClientFor(req, server, serverConfig, true)
}

// GetOAuthDebuggerAuthorizationURL creates fresh pending OAuth state and returns the remote authorization URL.
func (m *MCPHandler) GetOAuthDebuggerAuthorizationURL(req api.Context) error {
	server, _, err := m.oauthDebuggerServer(req)
	if err != nil {
		return err
	}

	var input types.OAuthDebuggerAuthorizationURLRequest
	if err := req.Read(&input); err != nil {
		return types.NewErrBadRequest("failed to read request body: %v", err)
	}
	return writeOAuthDebuggerAuthorizationURL(req, server, input.State)
}

// ExchangeOAuthDebuggerToken exchanges the debugger authorization code and stores the token like the quick MCP OAuth flow.
func (m *MCPHandler) ExchangeOAuthDebuggerToken(req api.Context) error {
	server, serverConfig, err := m.oauthDebuggerServer(req)
	if err != nil {
		return err
	}

	var input types.OAuthDebuggerTokenRequest
	if err := req.Read(&input); err != nil {
		return types.NewErrBadRequest("failed to read request body: %v", err)
	}
	return m.exchangeOAuthDebuggerToken(req, server, serverConfig, input.State, input.Code, true)
}

// oauthDebuggerServer resolves the deployed MCP server a server-scoped debugger request runs against.
func (m *MCPHandler) oauthDebuggerServer(req api.Context) (v1.MCPServer, mcp.ServerConfig, error) {
	server, serverConfig, err := m.mcpSessionManager.ServerForAction(req.Context(), req.PathValue("mcp_server_id"), req.User)
	if err != nil {
		return server, serverConfig, err
	}
	return server, serverConfig, m.validateOAuthDebuggerServer(req, server)
}

// registerOAuthDebuggerClientFor registers a client for the debugger's target. storeGrant reports whether the
// target keeps the user's OAuth grant: only then can an existing grant constrain the registration.
func (m *MCPHandler) registerOAuthDebuggerClientFor(req api.Context, server v1.MCPServer, serverConfig mcp.ServerConfig, storeGrant bool) error {
	if err := validateOAuthDebuggerMetadata(server); err != nil {
		return err
	}

	authServer, registration, resourceURL, err := m.oauthDebuggerMetadata(server)
	if err != nil {
		return err
	}

	if storeGrant {
		existing, err := req.GatewayClient.GetMCPOAuthToken(req.Context(), req.User.GetUID(), server.Name, serverConfig.URL, serverConfig.TunnelName)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("read existing OAuth grant: %w", err)
		}

		// Registration and authorization must preserve the grant that token storage protects.
		if existing != nil && existing.URL == serverConfig.URL && existing.AuthURL == authServer.AuthorizationEndpoint && existing.TokenURL == authServer.TokenEndpoint {
			scopes := strings.Fields(registration.Scope)
			for scope := range strings.FieldsSeq(existing.Scopes) {
				if !slices.Contains(scopes, scope) {
					scopes = append(scopes, scope)
				}
			}

			registration.Scope = strings.Join(scopes, " ")
		}
	}

	clientID, clientSecret, err := m.lookupStaticOAuthClient(req, server)
	useCIMD := m.useOAuthDebuggerCIMD(server, clientID, clientSecret)
	if err != nil && authServer.RegistrationEndpoint == "" && !useCIMD {
		return err
	}

	staticClient := clientID != ""
	var registered types.OAuthClient
	if staticClient {
		registered = oauthDebuggerStaticClient(clientID, authServer)
	} else if useCIMD {
		clientID = system.OAuthClientIDMetadataURL(m.serverURL)
		clientSecret = ""
		registration.TokenEndpointAuthMethod = "none"
		registered = m.oauthDebuggerCIMDClient(authServer, registration)
	} else {
		if authServer.RegistrationEndpoint == "" {
			return types.NewErrBadRequest("OAuth metadata does not include a dynamic client registration endpoint; a static client ID must be configured")
		}

		httpClient, err := m.mcpSessionManager.OAuthClientForServer(serverConfig)
		if err != nil {
			return err
		}
		registered, err = registerOAuthDebuggerClient(req.Context(), httpClient, authServer.RegistrationEndpoint, registration)
		if err != nil {
			return err
		}

		clientID = registered.ClientID
		clientSecret = registered.ClientSecret
		if registered.TokenEndpointAuthMethod != "" {
			registration.TokenEndpointAuthMethod = registered.TokenEndpointAuthMethod
		}
		if registered.Scope != "" {
			registration.Scope = registered.Scope
		}
	}

	if clientID == "" {
		return types.NewErrBadRequest("OAuth client registration did not return client_id")
	}

	state := strings.ToLower(rand.Text())

	conf := oauthDebuggerConfig(clientID, clientSecret, authServer.AuthorizationEndpoint, authServer.TokenEndpoint, registration.TokenEndpointAuthMethod, firstString(registration.RedirectURIs), registration.Scope, staticClient)
	resourceURL = mcp.ResolveOAuthResourceURL(authServer.AuthorizationEndpoint, resourceURL, serverConfig.URL)
	if err := req.GatewayClient.CreateMCPOAuthPendingState(
		req.Context(),
		req.User.GetUID(),
		req.User.GetUID(),
		server.Name,
		serverConfig.URL,
		serverConfig.TunnelName,
		OAuthDebuggerPendingStateMarker,
		state,
		oauth2.GenerateVerifier(),
		resourceURL,
		conf,
	); err != nil {
		return err
	}

	return req.Write(map[string]any{
		"state":  state,
		"client": registered,
	})
}

// writeOAuthDebuggerAuthorizationURL returns the remote authorization URL for a state the target's client registration created.
func writeOAuthDebuggerAuthorizationURL(req api.Context, server v1.MCPServer, state string) error {
	if state == "" {
		return types.NewErrBadRequest("state is required")
	}

	storedClient, err := getOAuthDebuggerPendingState(req, state)
	if err != nil {
		return err
	}

	if storedClient.UserID != req.User.GetUID() || storedClient.MCPID != server.Name || storedClient.OAuthAuthRequestID != OAuthDebuggerPendingStateMarker {
		return types.NewErrNotFound("OAuth debugger client not found")
	}

	conf := oauthDebuggerConfigFromPendingState(storedClient)
	authURL, err := mcp.AuthCodeURL(conf, storedClient.AuthURL, storedClient.ResourceURL, state, storedClient.Verifier)
	if err != nil {
		return err
	}

	return req.Write(types.OAuthDebuggerAuthorizationURL{OAuthURL: authURL, State: state})
}

// exchangeOAuthDebuggerToken exchanges the authorization code for the target, storing the token only when storeGrant is set.
func (m *MCPHandler) exchangeOAuthDebuggerToken(req api.Context, server v1.MCPServer, serverConfig mcp.ServerConfig, state, code string, storeGrant bool) error {
	if code == "" {
		return types.NewErrBadRequest("code is required")
	}
	if state == "" {
		return types.NewErrBadRequest("state is required")
	}

	pendingState, err := getOAuthDebuggerPendingState(req, state)
	if err != nil {
		return err
	}
	// A session started before the server's URL or tunnel changed is stale. Its code would be exchanged through the
	// current route but stored under the one it started on, replacing the user's grant with one the MCP gateway never
	// reads.
	if pendingState.UserID != req.User.GetUID() || pendingState.MCPID != server.Name || pendingState.URL != serverConfig.URL ||
		pendingState.TunnelName != serverConfig.TunnelName || pendingState.OAuthAuthRequestID != OAuthDebuggerPendingStateMarker {
		return types.NewErrNotFound("OAuth debugger authorization state not found")
	}

	conf := oauthDebuggerConfigFromPendingState(pendingState)

	httpClient, err := m.mcpSessionManager.OAuthClientForServer(serverConfig)
	if err != nil {
		return err
	}
	if !storeGrant {
		// Nothing else records an exchange for a target that keeps no grant, so log where the client credentials go.
		var tokenEndpointHost string
		if u, err := url.Parse(pendingState.TokenURL); err == nil {
			tokenEndpointHost = u.Host
		}
		slog.Info("OAuth debugger exchanging an authorization code", "catalogEntry", server.Spec.MCPServerCatalogEntryName, "userID", req.User.GetUID(), "tokenEndpointHost", tokenEndpointHost)
	}

	exchangeContext := context.WithValue(req.Context(), oauth2.HTTPClient, httpClient)
	token, err := mcp.ExchangeOAuthToken(exchangeContext, conf, code, pendingState.Verifier, pendingState.ResourceURL)
	if err != nil {
		return fmt.Errorf("failed to exchange OAuth code: %w", err)
	}

	if storeGrant {
		if err := req.GatewayClient.ReplaceMCPOAuthToken(req.Context(), req.User.GetUID(), server.Name, serverConfig.URL, pendingState.TunnelName, "", conf, token); err != nil {
			return err
		}
	}
	_ = req.GatewayClient.DeleteMCPOAuthPendingState(req.Context(), pendingState.HashedState)

	var expiresIn int
	if !token.Expiry.IsZero() {
		expiresIn = int(time.Until(token.Expiry).Seconds())
	}

	return req.Write(types.OAuthToken{
		AccessToken:  quarterToken(token.AccessToken),
		RefreshToken: quarterToken(token.RefreshToken),
		TokenType:    token.TokenType,
		ExpiresIn:    expiresIn,
	})
}

// getOAuthDebuggerPendingState reports an unknown, expired or already exchanged state as not found.
func getOAuthDebuggerPendingState(req api.Context, state string) (*gwtypes.MCPOAuthPendingState, error) {
	pendingState, err := req.GatewayClient.GetMCPOAuthPendingState(req.Context(), state)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, types.NewErrNotFound("OAuth debugger authorization state not found")
	}
	return pendingState, err
}

func quarterToken(token string) string {
	if token == "" {
		return ""
	}
	return token[:len(token)/4] + "..."
}

func (m *MCPHandler) validateOAuthDebuggerServer(req api.Context, server v1.MCPServer) error {
	catalogID := req.PathValue("catalog_id")
	workspaceID := req.PathValue("workspace_id")
	if server.Spec.MCPCatalogID != catalogID || server.Spec.PowerUserWorkspaceID != workspaceID {
		return types.NewErrNotFound("MCP server not found")
	}
	if server.Spec.Manifest.Runtime != types.RuntimeRemote {
		return types.NewErrBadRequest("OAuth debugger only supports remote MCP servers")
	}
	return validateOAuthDebuggerMetadata(server)
}

// validateOAuthDebuggerMetadata checks that the target's discovered metadata describes an OAuth flow to debug.
func validateOAuthDebuggerMetadata(server v1.MCPServer) error {
	if server.Status.OAuthMetadata == nil {
		return types.NewErrBadRequest("OAuth metadata has not been discovered for this MCP server")
	}
	// Discovery records authorization server metadata only when the server requires OAuth, so
	// metadata without it means the server (e.g. one using API keys or no auth) does not use OAuth.
	if len(server.Status.OAuthMetadata.AuthorizationServerMetadata.Raw) == 0 {
		return types.NewErrBadRequest("this MCP server does not use OAuth, so there is no OAuth flow to troubleshoot")
	}
	return nil
}

func (m *MCPHandler) oauthDebuggerMetadata(server v1.MCPServer) (mcp.AuthorizationServerMetadata, mcp.ClientRegistrationMetadata, string, error) {
	metadata := server.Status.OAuthMetadata
	var resourceURL string
	if len(metadata.ProtectedResourceMetadata.Raw) > 0 {
		var err error
		resourceURL, err = mcp.ParseOAuthResourceURL(metadata.ProtectedResourceMetadata.Raw)
		if err != nil {
			return mcp.AuthorizationServerMetadata{}, mcp.ClientRegistrationMetadata{}, "", fmt.Errorf("failed to parse OAuth protected resource metadata: %w", err)
		}
	}

	var authServer mcp.AuthorizationServerMetadata
	if len(metadata.AuthorizationServerMetadata.Raw) > 0 {
		if err := json.Unmarshal(metadata.AuthorizationServerMetadata.Raw, &authServer); err != nil {
			return authServer, mcp.ClientRegistrationMetadata{}, "", fmt.Errorf("failed to parse OAuth authorization server metadata: %w", err)
		}
	}
	if authServer.AuthorizationEndpoint == "" {
		return authServer, mcp.ClientRegistrationMetadata{}, "", types.NewErrBadRequest("OAuth metadata does not include authorization_endpoint")
	}
	if authServer.TokenEndpoint == "" {
		return authServer, mcp.ClientRegistrationMetadata{}, "", types.NewErrBadRequest("OAuth metadata does not include token_endpoint")
	}
	// The debugger shows the authorization URL as a link, so it must not carry a script or other scheme.
	if u, err := url.Parse(authServer.AuthorizationEndpoint); err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return authServer, mcp.ClientRegistrationMetadata{}, "", types.NewErrBadRequest("OAuth metadata authorization_endpoint must be an http or https URL")
	}

	var registration mcp.ClientRegistrationMetadata
	if len(metadata.ClientRegistration.Raw) > 0 {
		if err := json.Unmarshal(metadata.ClientRegistration.Raw, &registration); err != nil {
			return authServer, registration, "", fmt.Errorf("failed to parse OAuth client registration metadata: %w", err)
		}
	}

	return authServer, mcp.AuthServerMetadataToClientRegistration(authServer, "Obot MCP OAuth Debugger", system.MCPOAuthCallbackURL(m.serverURL), registration.Scope), resourceURL, nil
}

func registerOAuthDebuggerClient(ctx context.Context, httpClient *http.Client, registrationEndpoint string, registration mcp.ClientRegistrationMetadata) (types.OAuthClient, error) {
	b, err := json.Marshal(registration)
	if err != nil {
		return types.OAuthClient{}, err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, registrationEndpoint, bytes.NewReader(b))
	if err != nil {
		return types.OAuthClient{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")

	response, err := httpClient.Do(request)
	if err != nil {
		return types.OAuthClient{}, fmt.Errorf("failed to register OAuth client: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 1024*1024))
		return types.OAuthClient{}, fmt.Errorf("failed to register OAuth client: unexpected status %d: %s", response.StatusCode, string(body))
	}

	var registered types.OAuthClient
	if err := json.NewDecoder(response.Body).Decode(&registered); err != nil {
		return registered, fmt.Errorf("failed to decode OAuth client registration response: %w", err)
	}
	// Static is an Obot-side classification, not a dynamic client registration response field.
	registered.Static = false
	return registered, nil
}

func (m *MCPHandler) lookupStaticOAuthClient(req api.Context, server v1.MCPServer) (string, string, error) {
	credName, _, err := vmcpconfig.ServerOAuthCredentialReference(req.Context(), req.Storage, server)
	if err != nil {
		return "", "", err
	}
	if credName != "" {
		cred, err := req.GatewayClient.RevealCredential(req.Context(), []string{credName}, system.StaticOAuthCredentialName)
		if err == nil && cred.Secrets["CLIENT_ID"] != "" {
			return cred.Secrets["CLIENT_ID"], cred.Secrets["CLIENT_SECRET"], nil
		}
		if err != nil && !errors.As(err, &gateway.CredentialNotFoundError{}) {
			return "", "", err
		}
	}

	return "", "", nil
}

func (m *MCPHandler) useOAuthDebuggerCIMD(server v1.MCPServer, clientID, _ string) bool {
	return !m.forceDynamicClient &&
		clientID == "" &&
		server.Status.OAuthMetadata != nil &&
		server.Status.OAuthMetadata.ClientIDMetadataDocumentSupported &&
		strings.HasPrefix(m.serverURL, "https://")
}

func (m *MCPHandler) oauthDebuggerCIMDClient(authServer mcp.AuthorizationServerMetadata, registration mcp.ClientRegistrationMetadata) types.OAuthClient {
	return types.OAuthClient{
		RedirectURIs:            registration.RedirectURIs,
		TokenEndpointAuthMethod: "none",
		GrantTypes:              registration.GrantTypes,
		ResponseTypes:           registration.ResponseTypes,
		ClientName:              registration.ClientName,
		ClientURI:               m.serverURL,
		Scope:                   registration.Scope,
		ClientID:                system.OAuthClientIDMetadataURL(m.serverURL),
		AuthorizeURL:            authServer.AuthorizationEndpoint,
		TokenURL:                authServer.TokenEndpoint,
	}
}

// oauthDebuggerStaticClient describes a configured static client to the debugger. Its secret stays server-side:
// static OAuth secrets are write-only everywhere else.
func oauthDebuggerStaticClient(clientID string, authServer mcp.AuthorizationServerMetadata) types.OAuthClient {
	client := types.OAuthClient{
		ClientID:     clientID,
		Static:       true,
		AuthorizeURL: authServer.AuthorizationEndpoint,
		TokenURL:     authServer.TokenEndpoint,
	}
	return client
}

func oauthDebuggerConfig(clientID, clientSecret, authURL, tokenURL, tokenEndpointAuthMethod, redirectURL, scope string, staticClient bool) *oauth2.Config {
	conf := &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:   authURL,
			TokenURL:  tokenURL,
			AuthStyle: oauthDebuggerAuthStyle(tokenEndpointAuthMethod, clientSecret != "", staticClient),
		},
		RedirectURL: redirectURL,
	}
	if scope != "" {
		conf.Scopes = strings.Split(scope, " ")
	}
	return conf
}

func oauthDebuggerConfigFromPendingState(pendingState *gwtypes.MCPOAuthPendingState) *oauth2.Config {
	conf := &oauth2.Config{
		ClientID:     pendingState.ClientID,
		ClientSecret: pendingState.ClientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:   pendingState.AuthURL,
			TokenURL:  pendingState.TokenURL,
			AuthStyle: pendingState.AuthStyle,
		},
		RedirectURL: pendingState.RedirectURL,
	}
	if pendingState.Scopes != "" {
		conf.Scopes = strings.Split(pendingState.Scopes, " ")
	}
	return conf
}

func oauthDebuggerAuthStyle(method string, hasClientSecret, staticClient bool) oauth2.AuthStyle {
	if staticClient {
		return oauth2.AuthStyleAutoDetect
	}

	if !hasClientSecret {
		return oauth2.AuthStyleInParams
	}

	switch method {
	case "client_secret_basic":
		return oauth2.AuthStyleInHeader
	case "client_secret_post":
		return oauth2.AuthStyleInParams
	default:
		return oauth2.AuthStyleAutoDetect
	}
}

func firstString(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}
