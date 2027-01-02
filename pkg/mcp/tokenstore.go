package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/principal"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

const (
	// sharedGrantRefreshTimeout bounds waiting for, and holding, the refresh lock of a vMCP's preconfigured OAuth grant.
	sharedGrantRefreshTimeout = time.Minute
	// sharedGrantProviderTimeout bounds the provider's token endpoint while the refresh lock is held, so that a slow
	// provider holds the lock, and a database connection, only briefly.
	sharedGrantProviderTimeout = 15 * time.Second
	// sharedGrantSaveAttempts is how many times a refreshed grant is saved before the refresh is given up. The
	// provider may have rotated the refresh token, so a refresh that is not saved can leave the grant unusable.
	sharedGrantSaveAttempts = 3
	// lockedTokenSaveRetryFirst is the wait before the second attempt to save a user's refreshed token, doubled before
	// each later one, so that the attempts outlast a brief database outage.
	lockedTokenSaveRetryFirst = 50 * time.Millisecond
	// lockedTokenSlowLockWait is how long a user's refresh may wait for its refresh lock before it is logged, to show
	// whether refreshes contend for the process's few lock holders.
	lockedTokenSlowLockWait = 5 * time.Second
)

var (
	// ErrOAuthGrantInvalid reports that a vMCP's preconfigured OAuth grant no longer works: it was revoked, its target
	// changed, or the provider refused to refresh it. An administrator must authorize it again; until then no one who
	// uses it, user or agent, can reach the component, none connects to it without the grant, and no user is asked to
	// authorize it with their own account instead.
	ErrOAuthGrantInvalid = errors.New("the vMCP's preconfigured OAuth grant is no longer valid and must be authorized again")
	// ErrOAuthGrantUnavailable reports that a vMCP's preconfigured OAuth grant could not be refreshed for a reason that
	// may pass, such as the provider being unreachable or failing. The grant is left valid.
	ErrOAuthGrantUnavailable = errors.New("the vMCP's preconfigured OAuth grant could not be refreshed")

	// errNoRefreshToken reports that a user's token expired and has no refresh token, so that, as with a refresh the
	// provider refuses, only authorizing the account again replaces it.
	errNoRefreshToken = errors.New("the access token expired and there is no refresh token")

	errPreconfiguredOAuthWrite = errors.New("a vMCP's preconfigured OAuth grant is written only through an administrator's authorization")
)

type GlobalTokenStore interface {
	// ForUserAndMCP returns the storage of userID's grant for the MCP server reached at mcpURL through tunnelName,
	// empty for a direct connection. A grant obtained through another route is not read.
	ForUserAndMCP(userID, mcpID, mcpURL, tunnelName string) TokenStorage
}

type TokenStorage interface {
	GetTokenConfig(context.Context) (*oauth2.Config, *oauth2.Token, error)
	SetTokenConfig(context.Context, *oauth2.Config, *oauth2.Token) error
	DeleteTokenConfig(context.Context) error
	TokenSource(context.Context) (oauth2.TokenSource, error)
}

type globalTokenStore struct {
	gatewayClient *gateway.Client
	// refreshes lets callers that find the same user token expired while it is being refreshed take that refresh's
	// result, without each taking the refresh lock and a database slot (lockedTokenRefresher).
	refreshes singleflight.Group
}

type tokenStore struct {
	gatewayClient         *gateway.Client
	refreshes             *singleflight.Group
	userID, mcpID, mcpURL string
	// tunnelName is the route the grant is read and written for; empty is a direct connection.
	tunnelName string
}

// sharedGrantRefresher refreshes a vMCP's preconfigured OAuth grant for one connection, under the grant's refresh
// lock. It reads the grant, and the client it was issued to, again under the lock, so a grant replaced meanwhile is
// refreshed with its own client.
type sharedGrantRefresher struct {
	store      *tokenStore
	httpClient *http.Client
}

// lockedTokenRefresher refreshes a user's own upstream account, or one a user connected through an agent
// (principal.DelegatedOwner), either of which many requests and sessions may use at once. As a vMCP's shared grant is
// (sharedGrantRefresher), it is refreshed under the token's refresh lock: a caller that finds it expired takes the
// lock, reads the token again, and uses the one another caller saved meanwhile, so that with a provider that rotates
// refresh tokens, a caller with the old refresh token never has it refused, and never takes the refusal for the
// account being revoked.
type lockedTokenRefresher struct {
	store      *tokenStore
	httpClient *http.Client
}

func NewGlobalTokenStore(gatewayClient *gateway.Client) GlobalTokenStore {
	return &globalTokenStore{
		gatewayClient: gatewayClient,
	}
}

func (g *globalTokenStore) ForUserAndMCP(userID, mcpID, mcpURL, tunnelName string) TokenStorage {
	return &tokenStore{
		gatewayClient: g.gatewayClient,
		refreshes:     &g.refreshes,
		mcpID:         mcpID,
		userID:        userID,
		mcpURL:        mcpURL,
		tunnelName:    tunnelName,
	}
}

func (t *tokenStore) GetTokenConfig(ctx context.Context) (*oauth2.Config, *oauth2.Token, error) {
	mcpToken, err := t.gatewayClient.GetMCPOAuthToken(ctx, t.userID, t.mcpID, t.mcpURL, t.tunnelName)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil
		}
		return nil, nil, err
	}

	// A grant for another resource must not supply credentials or scopes to this connection.
	if mcpToken.URL != t.mcpURL {
		return nil, nil, nil
	}

	token := grantToken(mcpToken).WithExtra(map[string]any{"obot_grant_id": mcpToken.GrantID})
	return grantOAuthConfig(mcpToken), token, nil
}

func (t *tokenStore) SetTokenConfig(ctx context.Context, config *oauth2.Config, token *oauth2.Token) error {
	if principal.IsPreconfiguredOAuthOwner(t.userID) {
		// A vMCP's grant is stored only by its administrator's callback, bound to who authorized it.
		return errPreconfiguredOAuthWrite
	}
	return t.gatewayClient.ReplaceMCPOAuthToken(ctx, t.userID, t.mcpID, t.mcpURL, t.tunnelName, "", config, token)
}

func (t *tokenStore) DeleteTokenConfig(ctx context.Context) error {
	if principal.IsPreconfiguredOAuthOwner(t.userID) {
		// A vMCP's grant is deleted only with its component or vMCP, or when an administrator revokes it.
		return errPreconfiguredOAuthWrite
	}
	return t.gatewayClient.DeleteMCPOAuthTokenForURL(ctx, t.userID, t.mcpID, t.mcpURL)
}

func (t *tokenStore) TokenSource(ctx context.Context) (oauth2.TokenSource, error) {
	if principal.IsPreconfiguredOAuthOwner(t.userID) {
		return t.sharedGrantTokenSource(ctx)
	}
	config, token, err := t.GetTokenConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get token config: %w", err)
	}

	if config == nil || token == nil {
		return nil, nil
	}
	// Refreshes reuse the HTTP client the caller put in ctx with withOAuthHTTPClient, so
	// they follow the same egress policy and network path as the rest of the connection.
	httpClient, _ := ctx.Value(oauth2.HTTPClient).(*http.Client)
	if httpClient == nil {
		httpClient = strictEgressClient
	}
	if _, pair := principal.ParseDelegatedOwner(t.userID); !pair && ExpiredWithoutRefreshToken(token) {
		// The token expired and cannot be refreshed, so only signing in again replaces it. It is removed, and requests go
		// without a token, so that the user is in the state of one who never signed in: the server's 401 starts the
		// sign-in, and nothing reports the account as connected. A token source would instead fail every request before
		// it is sent, and the user would never be asked to sign in.
		t.forgetUnrefreshableToken(ctx, token)
		return nil, nil
	}
	return oauth2.ReuseTokenSource(token, &lockedTokenRefresher{store: t, httpClient: httpClient}), nil
}

// forgetUnrefreshableToken removes token, a user's own token that expired with no refresh token. It is removed by its
// grant ID, so that a token the user stored by signing in again since it was read, which has a new grant ID, is kept.
// A failure is only logged: the token is not used either way.
func (t *tokenStore) forgetUnrefreshableToken(ctx context.Context, token *oauth2.Token) {
	grantID, _ := token.Extra("obot_grant_id").(string)
	if grantID == "" {
		return
	}
	if err := t.gatewayClient.DeleteMCPOAuthGrants(ctx, t.userID, t.mcpID, []string{grantID}); err != nil {
		slog.WarnContext(ctx, "Failed to remove an expired OAuth token that has no refresh token", "mcpID", t.mcpID, "error", err)
	}
}

func (r *lockedTokenRefresher) Token() (*oauth2.Token, error) {
	token, err := r.sharedToken()
	if err != nil {
		if _, pair := principal.ParseDelegatedOwner(r.store.userID); pair {
			// A delegated token's refusal is returned as it is: its callers tell invalid_client (InvalidClientRefresh)
			// from invalid_grant, and none of them goes through go-sdk's transport.
			return nil, err
		}
		return nil, invalidClientAsInvalidGrant(err)
	}
	return token, nil
}

// invalidClientAsInvalidGrant maps a provider's invalid_client refusal of a refresh to invalid_grant. go-sdk's
// streamable transport only falls through to an unauthenticated request (and 401 -> Authorize) when the token source
// returns invalid_grant. The stored token is not deleted, so a transient invalid_client leaves the existing refresh
// token intact until a new sign-in succeeds or the provider recovers. Other errors are returned as they are.
func invalidClientAsInvalidGrant(err error) error {
	retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
	if !ok || retrieveErr.ErrorCode != "invalid_client" {
		return err
	}
	mapped := *retrieveErr
	mapped.ErrorCode = "invalid_grant"
	if mapped.ErrorDescription == "" {
		mapped.ErrorDescription = "invalid_client"
	} else if !strings.Contains(mapped.ErrorDescription, "invalid_client") {
		mapped.ErrorDescription = "invalid_client: " + mapped.ErrorDescription
	}
	return &mapped
}

func (r *lockedTokenRefresher) sharedToken() (*oauth2.Token, error) {
	t := r.store
	if t.refreshes == nil {
		return r.refresh()
	}
	token, err, _ := t.refreshes.Do(strings.Join([]string{t.userID, t.mcpID, t.mcpURL, t.tunnelName}, "\x00"), func() (any, error) {
		return r.refresh()
	})
	if err != nil {
		return nil, err
	}
	// Each caller gets its own copy: oauth2.ReuseTokenSource writes to the token it is given.
	shared := *token.(*oauth2.Token)
	return &shared, nil
}

// refresh refreshes the token under its refresh lock, or takes the one another caller saved while this one waited.
func (r *lockedTokenRefresher) refresh() (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sharedGrantRefreshTimeout)
	defer cancel()

	t := r.store
	var (
		result *oauth2.Token
		start  = time.Now()
		// tookLock reports whether the lock was taken, so that a timeout while waiting for it can be told apart.
		tookLock bool
	)
	err := t.gatewayClient.WithMCPOAuthRefreshLock(ctx, t.userID, t.mcpID, func(ctx context.Context, locked *gateway.MCPOAuthRefresh) error {
		tookLock = true
		if waited := time.Since(start); waited > lockedTokenSlowLockWait {
			slog.Warn("Waited long for an upstream OAuth token's refresh lock; refreshes may be contending for lock holders", "owner", t.userID, "mcpID", t.mcpID, "waited", waited)
		}
		current, err := locked.Token(ctx, t.mcpURL, t.tunnelName)
		if err != nil {
			return fmt.Errorf("failed to read the token: %w", err)
		}
		if current.URL != t.mcpURL {
			// The store's read falls back to a user's only token, which may be for another resource.
			return fmt.Errorf("failed to read the token: %w", gorm.ErrRecordNotFound)
		}
		token := grantToken(current)
		if token.Valid() {
			// Another request refreshed it while this one waited.
			result = token
			return nil
		}
		if token.RefreshToken == "" {
			// Only connecting the account again replaces it, as when the provider refuses a refresh (RefusedRefresh).
			return errNoRefreshToken
		}
		conf := grantOAuthConfig(current)
		providerCtx, cancelProvider := context.WithTimeout(ctx, sharedGrantProviderTimeout)
		refreshed, err := conf.TokenSource(withOAuthHTTPClient(providerCtx, r.httpClient), token).Token()
		cancelProvider()
		if err != nil {
			// The refusal is returned as it is, so that the caller can tell a refused account (RefusedRefresh).
			return err
		}
		// The provider may have rotated the refresh token, so a failed save is retried rather than refreshed again.
		for attempt, wait := 1, lockedTokenSaveRetryFirst; ; attempt, wait = attempt+1, 2*wait {
			err = locked.Save(ctx, t.mcpURL, t.tunnelName, current.GrantID, conf, refreshed)
			if err == nil || errors.Is(err, gateway.ErrMCPOAuthGrantChanged) || attempt == sharedGrantSaveAttempts {
				break
			}
			select {
			case <-time.After(wait):
				continue
			case <-ctx.Done():
			}
			break
		}
		if errors.Is(err, gateway.ErrMCPOAuthGrantChanged) {
			// Disconnected or connected again while this caller refreshed it: the refreshed token is never used.
			return fmt.Errorf("failed to store token: %w", err)
		}
		if err != nil {
			// The provider may have rotated the refresh token, so this caller keeps the token it got, as a vMCP's
			// shared grant's does. fn returns nil so that a save that was written, and only failed after, such as on
			// its change trigger, is committed rather than rolled back with the lock's transaction.
			slog.Error("Failed to save a refreshed upstream OAuth token", "owner", t.userID, "mcpID", t.mcpID, "error", err)
		}
		result = refreshed
		return nil
	})
	if err != nil && !tookLock && errors.Is(err, context.DeadlineExceeded) {
		slog.Warn("Gave up waiting for an upstream OAuth token's refresh lock; refreshes may be contending for lock holders", "owner", t.userID, "mcpID", t.mcpID, "waited", time.Since(start))
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

// sharedGrantTokenSource returns the token source of a vMCP's preconfigured OAuth grant, which many users and agents,
// on every replica, use at once. A grant marked invalid has none: ErrOAuthGrantInvalid.
//
// Its refresh is not the per-connection one of a user's token, which would let every caller refresh the same
// refresh token, and every caller but the first be refused when the provider rotates it. Instead, a caller that finds
// the token expired takes the grant's refresh lock (gateway.Client.WithMCPOAuthRefreshLock), reads the grant again,
// and uses the token it finds if another caller refreshed it meanwhile; only otherwise does it refresh, and it saves
// the result before releasing the lock.
//
// The store is only asked for the grant selected for a connection, so a grant that is gone was revoked, and one for
// another target than the connection's URL no longer matches its component: both are ErrOAuthGrantInvalid, as is a
// grant marked invalid. A grant is never used for another URL than the one it was authorized for.
func (t *tokenStore) sharedGrantTokenSource(ctx context.Context) (oauth2.TokenSource, error) {
	grant, err := t.gatewayClient.GetMCPOAuthToken(ctx, t.userID, t.mcpID, t.mcpURL, t.tunnelName)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrOAuthGrantInvalid
	} else if err != nil {
		return nil, fmt.Errorf("%w: read grant: %v", ErrOAuthGrantUnavailable, err)
	}
	if !t.usableGrant(grant) {
		return nil, ErrOAuthGrantInvalid
	}
	// Refreshes use the HTTP client the caller put in ctx, as a user's do.
	httpClient, _ := ctx.Value(oauth2.HTTPClient).(*http.Client)
	if httpClient == nil {
		httpClient = strictEgressClient
	}
	return oauth2.ReuseTokenSource(grantToken(grant), &sharedGrantRefresher{
		store:      t,
		httpClient: httpClient,
	}), nil
}

func (r *sharedGrantRefresher) Token() (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sharedGrantRefreshTimeout)
	defer cancel()

	t := r.store
	var (
		result *oauth2.Token
		// refused is why the grant gives no token. fn reports it here rather than returning it, because an error
		// returned from fn rolls back the lock's transaction, and with it the grant being marked invalid.
		refused error
	)
	err := t.gatewayClient.WithMCPOAuthRefreshLock(ctx, t.userID, t.mcpID, func(ctx context.Context, locked *gateway.MCPOAuthRefresh) error {
		current, err := locked.Token(ctx, t.mcpURL, t.tunnelName)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Revoked while the connection used it.
			refused = ErrOAuthGrantInvalid
			return nil
		} else if err != nil {
			return fmt.Errorf("%w: read grant: %v", ErrOAuthGrantUnavailable, err)
		}
		if !t.usableGrant(current) {
			refused = ErrOAuthGrantInvalid
			return nil
		}

		conf := grantOAuthConfig(current)
		token := grantToken(current)
		if token.Valid() {
			// Another caller, on this replica or another, refreshed the grant while this one waited.
			result = token
			return nil
		}
		if token.RefreshToken == "" {
			r.invalidate(locked, current, "the access token expired and the grant has no refresh token")
			refused = ErrOAuthGrantInvalid
			return nil
		}

		providerCtx, cancelProvider := context.WithTimeout(ctx, sharedGrantProviderTimeout)
		refreshed, err := conf.TokenSource(withOAuthHTTPClient(providerCtx, r.httpClient), token).Token()
		cancelProvider()
		if err != nil {
			if RefusedRefresh(err) {
				if !InvalidClientRefresh(err) {
					r.invalidate(locked, current, "the provider refused to refresh the grant (invalid_grant)")
				}
				refused = ErrOAuthGrantInvalid
				return nil
			}
			// Anything else, such as a provider outage, may pass, so the grant stays valid. Only the status of the
			// refusal is reported: its body is the provider's.
			refused = fmt.Errorf("%w: %s", ErrOAuthGrantUnavailable, refreshFailure(err))
			return nil
		}

		for attempt := 1; ; attempt++ {
			err = locked.Save(ctx, t.mcpURL, t.tunnelName, current.GrantID, conf, refreshed)
			if err == nil || errors.Is(err, gateway.ErrMCPOAuthGrantChanged) || attempt == sharedGrantSaveAttempts || ctx.Err() != nil {
				break
			}
		}
		if errors.Is(err, gateway.ErrMCPOAuthGrantChanged) {
			// Revoked, authorized again or marked invalid while this caller refreshed it: the refreshed token is of an
			// account the vMCP no longer uses, so it is never used.
			refused = ErrOAuthGrantInvalid
			return nil
		}
		if err != nil {
			// The provider may have rotated the refresh token, so this connection keeps the token it got, and later
			// callers may find the grant refused; nothing better can be done without the database.
			slog.Error("Failed to save a refreshed vMCP preconfigured OAuth grant", "owner", t.userID, "mcpID", t.mcpID, "error", err)
		}
		result = refreshed
		return nil
	})
	switch {
	case err != nil:
		return nil, err
	case refused != nil:
		return nil, refused
	}
	return result, nil
}

// invalidate marks the grant invalid for everyone who uses it, logging rather than failing if it cannot.
func (r *sharedGrantRefresher) invalidate(locked *gateway.MCPOAuthRefresh, grant *gatewaytypes.MCPOAuthToken, reason string) {
	t := r.store
	marked, err := locked.Invalidate(grant.GrantID, reason)
	if err != nil {
		slog.Error("Failed to mark a vMCP preconfigured OAuth grant invalid", "owner", t.userID, "mcpID", t.mcpID, "error", err)
		return
	}
	if marked {
		slog.Warn("Marked a vMCP preconfigured OAuth grant invalid; an administrator must authorize it again", "owner", t.userID, "mcpID", t.mcpID, "reason", reason)
	}
}

// InvalidClientRefresh reports whether err is the provider refusing to refresh a token with invalid_client.
// Unlike invalid_grant, invalid_client can be transient (for example, when an authorization server fails to fetch
// a client metadata document), so callers should ask the user or administrator to authorize again without deleting
// or permanently invalidating the stored token.
func InvalidClientRefresh(err error) bool {
	retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
	return ok && retrieveErr.ErrorCode == "invalid_client"
}

// RefusedRefresh reports whether err is the provider refusing to refresh a token with invalid_grant or invalid_client,
// or the token expired with no refresh token. Only authorizing the account again (or a transient invalid_client
// clearing on its own) fixes it.
func RefusedRefresh(err error) bool {
	if errors.Is(err, errNoRefreshToken) {
		return true
	}
	retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
	return ok && (retrieveErr.ErrorCode == "invalid_grant" || retrieveErr.ErrorCode == "invalid_client")
}

// refreshFailure describes a failed refresh without the provider's response body or any token.
func refreshFailure(err error) string {
	if retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		if retrieveErr.Response != nil {
			return fmt.Sprintf("token endpoint answered %d %s", retrieveErr.Response.StatusCode, retrieveErr.ErrorCode)
		}
		return "token endpoint refused the refresh " + retrieveErr.ErrorCode
	}
	return "token endpoint unreachable"
}

// usableGrant reports whether grant, a vMCP's preconfigured OAuth grant, is for the URL this store's connection reaches
// and is not marked invalid.
func (t *tokenStore) usableGrant(grant *gatewaytypes.MCPOAuthToken) bool {
	return grant.URL == t.mcpURL && grant.InvalidatedAt == nil
}

// ExpiredWithoutRefreshToken reports whether token can no longer be used and cannot be refreshed, so that only
// authorizing the account again replaces it. A user's token like this is removed, not sent (tokenStore.TokenSource).
func ExpiredWithoutRefreshToken(token *oauth2.Token) bool {
	return !token.Valid() && token.RefreshToken == ""
}

// grantToken is the OAuth token a stored token holds.
func grantToken(token *gatewaytypes.MCPOAuthToken) *oauth2.Token {
	return &oauth2.Token{
		AccessToken:  token.AccessToken,
		RefreshToken: token.RefreshToken,
		TokenType:    token.TokenType,
		ExpiresIn:    token.ExpiresIn,
		Expiry:       token.Expiry,
	}
}

// grantOAuthConfig is the OAuth client configuration a stored token was issued to.
func grantOAuthConfig(token *gatewaytypes.MCPOAuthToken) *oauth2.Config {
	conf := &oauth2.Config{
		ClientID:     token.ClientID,
		ClientSecret: token.ClientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:   token.AuthURL,
			TokenURL:  token.TokenURL,
			AuthStyle: token.AuthStyle,
		},
		RedirectURL: token.RedirectURL,
	}
	if token.Scopes != "" {
		conf.Scopes = strings.Split(token.Scopes, " ")
	}
	return conf
}
