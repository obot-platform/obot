package client

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/utils"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apiserver/pkg/storage/value"
)

const (

	// MCPOAuthPendingStateTTL bounds both pending attempts and temporary challenge batches.
	MCPOAuthPendingStateTTL = 30 * time.Minute
	pendingStateTTL         = MCPOAuthPendingStateTTL
)

var (
	mcpOAuthTokenGroupResource = schema.GroupResource{
		Group:    "obot.obot.ai",
		Resource: "mcpoauthtokens",
	}

	mcpOAuthPendingStateGroupResource = schema.GroupResource{
		Group:    "obot.obot.ai",
		Resource: "mcpoauthpendingstates",
	}
)

func (c *Client) GetMCPOAuthToken(ctx context.Context, userID, mcpID, url string) (*types.MCPOAuthToken, error) {
	return c.getMCPOAuthToken(ctx, c.db.WithContext(ctx), userID, mcpID, url)
}

// getMCPOAuthToken is GetMCPOAuthToken through db, which may be a transaction.
func (c *Client) getMCPOAuthToken(ctx context.Context, db *gorm.DB, userID, mcpID, url string) (*types.MCPOAuthToken, error) {
	var tokens []types.MCPOAuthToken
	err := db.Where("mcp_id = ? AND user_id = ?", mcpID, userID).Find(&tokens).Error
	if err != nil {
		return nil, err
	}

	var token types.MCPOAuthToken
	for _, t := range tokens {
		if t.URL == url {
			token = t
			break
		}
	}

	if token.MCPID == "" {
		// We didn't find a token. If there is only one, then use that one.
		if len(tokens) != 1 {
			return nil, gorm.ErrRecordNotFound
		}

		token = tokens[0]
	}

	if err = c.decryptMCPOAuthToken(ctx, &token); err != nil {
		return nil, fmt.Errorf("failed to decrypt token: %w", err)
	}

	return &token, nil
}

// GetMCPOAuthTokenForRoute requires an exact route binding. Unversioned
// grants remain usable by connections that have never changed routes.
//
// Unlike GetMCPOAuthToken, it never falls back to the only token a user has when that token's URL differs or is empty.
// The token store already refuses such a token for a connection, so a reader that reported it as present would
// disagree with the connection that cannot use it; the user authorizes again, as the connection already requires.
func (c *Client) GetMCPOAuthTokenForRoute(ctx context.Context, userID, mcpID, url, routeRevision string) (*types.MCPOAuthToken, error) {
	token, err := c.GetMCPOAuthToken(ctx, userID, mcpID, url)
	if err != nil {
		return nil, err
	}
	if token.RouteRevision != routeRevision || token.URL != url {
		return nil, gorm.ErrRecordNotFound
	}
	return token, nil
}

// MCPOAuthDiscoveryRevision separates cached discovery by the caller's current grants.
// Removal, reauthorization, and scope changes affect discovery identity. Token
// values and expiry are excluded; read only grant metadata, never client secrets.
func (c *Client) MCPOAuthDiscoveryRevision(ctx context.Context, userID string, mcpIDs []string) (string, error) {
	var grants []struct {
		MCPID              string
		URL                string
		OAuthAuthRequestID string
		GrantID            string
		Scopes             string
	}
	if len(mcpIDs) > 0 {
		if err := c.db.WithContext(ctx).Model(&types.MCPOAuthToken{}).
			Select("MCPID", "URL", "OAuthAuthRequestID", "GrantID", "Scopes").
			Where("user_id = ? AND mcp_id IN ?", userID, mcpIDs).
			Order("mcp_id").Scan(&grants).Error; err != nil {
			return "", err
		}
	}

	return utils.Digest([]any{userID, grants}), nil
}

func (c *Client) ReplaceMCPOAuthToken(ctx context.Context, userID, mcpID, url, oauthAuthRequestID string, oauthConf *oauth2.Config, token *oauth2.Token, challenge ...string) error {
	var captured string
	if len(challenge) > 0 {
		captured = challenge[0]
	}

	return c.saveMCPOAuthToken(ctx, userID, mcpID, url, oauthAuthRequestID, "", oauthConf, token, nil, nil, captured, nil)
}

// mcpOAuthRouteWriteLimit is how many callback saves may be in flight in this process. Each holds a connection for its
// transaction while its route check waits for a connection of storage, so enough of them could take every connection
// and wait forever; a quarter of the pool leaves the rest to storage and to everyone else. SQLite shares one
// connection, so its saves run one at a time.
func (c *Client) mcpOAuthRouteWriteLimit(ctx context.Context) int {
	const most = 8
	db := c.db.WithContext(ctx)
	if db.Name() != "postgres" {
		return 1
	}
	sqlDB, err := db.DB()
	if err != nil {
		return 1
	}
	open := sqlDB.Stats().MaxOpenConnections
	if open <= 0 {
		return most
	}
	return min(max(open/4, 1), most)
}

// ReplaceMCPOAuthTokenForRoute records a callback against its original route
// and refuses to replace a grant that changed while the code exchange ran.
func (c *Client) ReplaceMCPOAuthTokenForRoute(ctx context.Context, userID, mcpID, url, oauthAuthRequestID, routeRevision, previousGrantID string, oauthConf *oauth2.Config, token *oauth2.Token, challenge string, validateRoute func() error) error {
	// Bound concurrent callbacks waiting for the storage read, which needs a separate connection.
	return c.withGateN(ctx, mcpOAuthRouteWriteGateID, c.mcpOAuthRouteWriteLimit(ctx), func() error {
		return c.saveMCPOAuthToken(ctx, userID, mcpID, url, oauthAuthRequestID, routeRevision, oauthConf, token, nil, &previousGrantID, challenge, validateRoute)
	})
}

func (c *Client) RefreshMCPOAuthToken(ctx context.Context, userID, mcpID, url, grantID string, oauthConf *oauth2.Config, token *oauth2.Token) error {
	return c.RefreshMCPOAuthTokenForRoute(ctx, userID, mcpID, url, grantID, "", oauthConf, token)
}

func (c *Client) RefreshMCPOAuthTokenForRoute(ctx context.Context, userID, mcpID, url, grantID, routeRevision string, oauthConf *oauth2.Config, token *oauth2.Token) error {
	return c.saveMCPOAuthToken(ctx, userID, mcpID, url, "", routeRevision, oauthConf, token, &grantID, nil, "", nil)
}

func (c *Client) saveMCPOAuthToken(ctx context.Context, userID, mcpID, url, oauthAuthRequestID, routeRevision string, oauthConf *oauth2.Config, token *oauth2.Token, refreshGrantID, previousGrantID *string, challenge string, validateRoute func() error) error {
	return c.saveMCPOAuthTokenIn(ctx, c.db.WithContext(ctx), userID, mcpID, url, oauthAuthRequestID, routeRevision, oauthConf, token, refreshGrantID, previousGrantID, challenge, validateRoute)
}

// saveMCPOAuthTokenIn is saveMCPOAuthToken through db, which may be a transaction, in which it saves the token in a
// nested one.
func (c *Client) saveMCPOAuthTokenIn(ctx context.Context, db *gorm.DB, userID, mcpID, url, oauthAuthRequestID, routeRevision string, oauthConf *oauth2.Config, token *oauth2.Token, refreshGrantID, previousGrantID *string, challenge string, validateRoute func() error) error {
	t := &types.MCPOAuthToken{
		RouteRevision:      routeRevision,
		GrantID:            rand.Text(),
		UpstreamChallenge:  challenge,
		UserID:             userID,
		MCPID:              mcpID,
		URL:                url,
		OAuthAuthRequestID: oauthAuthRequestID,
		AccessToken:        token.AccessToken,
		TokenType:          token.TokenType,
		RefreshToken:       token.RefreshToken,
		Expiry:             token.Expiry,
		ExpiresIn:          token.ExpiresIn,
		ClientID:           oauthConf.ClientID,
		ClientSecret:       oauthConf.ClientSecret,
		Endpoint:           oauthConf.Endpoint,
		RedirectURL:        oauthConf.RedirectURL,
		Scopes:             strings.Join(oauthConf.Scopes, " "),
	}

	if err := c.encryptMCPOAuthToken(ctx, t); err != nil {
		return fmt.Errorf("failed to encrypt token: %w", err)
	}

	checkInsideTransaction := validateRoute != nil && db.Name() == "postgres"
	if validateRoute != nil && !checkInsideTransaction {
		// SQLite storage shares one connection. The process gate serializes callback saves
		// while the route check uses that connection before starting the transaction.
		if err := validateRoute(); err != nil {
			return err
		}
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		// Insert first so concurrent callbacks also serialize when no grant exists yet.
		if refreshGrantID == nil && (previousGrantID == nil || *previousGrantID == "") {
			result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(t)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 1 {
				if checkInsideTransaction {
					return validateRoute()
				}
				return nil
			}
		}

		var current types.MCPOAuthToken
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("URL", "AuthURL", "TokenURL", "Scopes", "GrantID", "OAuthAuthRequestID", "UpstreamChallenge", "AuthorizedBy", "AuthorizedAt", "InvalidatedAt", "InvalidReason", "RouteRevision").
			Where("user_id = ? AND mcp_id = ?", userID, mcpID).Take(&current).Error; err != nil {
			if refreshGrantID != nil && errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: it was revoked", ErrMCPOAuthGrantChanged)
			}
			if refreshGrantID == nil && errors.Is(err, gorm.ErrRecordNotFound) {
				// The grant this authorization saw, or the row another callback was inserting, is gone, so there is no
				// grant left to protect: the user's completed authorization is stored, if its route is still current.
				if checkInsideTransaction {
					if err := validateRoute(); err != nil {
						return err
					}
				}
				return tx.Create(t).Error
			}
			return err
		}

		// Callers with a live route check can replace a superseded grant after validating below.
		// An empty previousGrantID expects no grant, so whatever is stored is simply replaced.
		if validateRoute == nil && previousGrantID != nil && *previousGrantID != "" && current.GrantID != *previousGrantID && current.RouteRevision != routeRevision {
			return fmt.Errorf("upstream OAuth route grant changed during authorization")
		}
		if routeRevision == "" && current.RouteRevision != "" {
			if refreshGrantID != nil {
				// The grant moved to a route this refresh is not for, so retrying cannot succeed.
				return fmt.Errorf("%w: it belongs to a versioned route", ErrMCPOAuthGrantChanged)
			}
			return fmt.Errorf("upstream OAuth grant belongs to a versioned route")
		}
		// A callback or refresh started before another grant must not erase its permissions.
		if current.RouteRevision == routeRevision && current.URL == url && current.AuthURL == oauthConf.Endpoint.AuthURL && current.TokenURL == oauthConf.Endpoint.TokenURL {
			for scope := range strings.FieldsSeq(current.Scopes) {
				if !slices.Contains(oauthConf.Scopes, scope) {
					return fmt.Errorf("upstream OAuth permissions changed; start a new authorization")
				}
			}
		}

		if refreshGrantID != nil {
			if current.GrantID != *refreshGrantID || current.URL != url || current.RouteRevision != routeRevision {
				return fmt.Errorf("%w: it was authorized again", ErrMCPOAuthGrantChanged)
			}
			// A grant marked invalid stays invalid until it is authorized again; a refresh never revives it.
			if current.InvalidatedAt != nil {
				return fmt.Errorf("%w: it is invalid", ErrMCPOAuthGrantChanged)
			}

			t.GrantID = current.GrantID
			t.OAuthAuthRequestID = current.OAuthAuthRequestID
			t.UpstreamChallenge = current.UpstreamChallenge
			t.AuthorizedBy = current.AuthorizedBy
			t.AuthorizedAt = current.AuthorizedAt
		}

		// Validate with the grant row locked so a superseded callback cannot replace a newer grant.
		if checkInsideTransaction {
			if err := validateRoute(); err != nil {
				return err
			}
		}
		return tx.Save(t).Error
	}); err != nil {
		return err
	}

	return c.triggerMCPOAuthTokenChange(ctx, mcpID)
}

// CopyMCPOAuthTokens preserves a migrated connection's upstream authorization.
// Existing destination tokens take precedence, including tokens refreshed after
// a partially completed migration.
func (c *Client) CopyMCPOAuthTokens(ctx context.Context, userID, sourceID, targetID string) error {
	var tokens []types.MCPOAuthToken
	if err := c.db.WithContext(ctx).Where("mcp_id = ? AND user_id = ?", sourceID, userID).Find(&tokens).Error; err != nil {
		return err
	}
	if len(tokens) == 0 || sourceID == targetID {
		return nil
	}
	for i := range tokens {
		if err := c.decryptMCPOAuthToken(ctx, &tokens[i]); err != nil {
			return fmt.Errorf("failed to decrypt source MCP OAuth token: %w", err)
		}
		tokens[i].MCPID = targetID
		if err := c.encryptMCPOAuthToken(ctx, &tokens[i]); err != nil {
			return fmt.Errorf("failed to encrypt destination MCP OAuth token: %w", err)
		}
	}
	if err := c.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&tokens).Error; err != nil {
		return err
	}
	return c.triggerMCPOAuthTokenChange(ctx, targetID)
}

func (c *Client) DeleteMCPOAuthTokenForURL(ctx context.Context, userID, mcpID, mcpURL string) error {
	if err := c.db.WithContext(ctx).Delete(&types.MCPOAuthToken{}, "user_id = ? AND mcp_id = ? AND (url = ? OR url = ?)", userID, mcpID, mcpURL, "").Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return c.triggerMCPOAuthTokenChange(ctx, mcpID)
}

func (c *Client) DeleteMCPOAuthTokenForRoute(ctx context.Context, userID, mcpID, url, routeRevision string) error {
	if err := c.db.WithContext(ctx).Delete(&types.MCPOAuthToken{}, "user_id = ? AND mcp_id = ? AND (url = ? OR url = '') AND COALESCE(route_revision, '') = ?", userID, mcpID, url, routeRevision).Error; err != nil {
		return err
	}
	return c.triggerMCPOAuthTokenChange(ctx, mcpID)
}

// PruneMCPOAuthTokensForRoute removes grants for revisions that the backing server superseded.
func (c *Client) PruneMCPOAuthTokensForRoute(ctx context.Context, mcpIDs []string, currentRoute func() (string, error)) error {
	var revisions []string
	db := c.db.WithContext(ctx)
	if err := db.Model(&types.MCPOAuthToken{}).Where("mcp_id IN ?", mcpIDs).
		Select("DISTINCT COALESCE(route_revision, '')").Scan(&revisions).Error; err != nil || len(revisions) == 0 {
		return err
	}
	// Read the deployed revision after listing grants. A concurrent callback for a
	// later route can then only write a revision outside this deletion set.
	current, err := currentRoute()
	if err != nil || current == "" {
		return err
	}
	revisions = slices.DeleteFunc(revisions, func(revision string) bool { return revision == current })
	if len(revisions) == 0 {
		return nil
	}
	return db.Delete(&types.MCPOAuthToken{}, "mcp_id IN ? AND COALESCE(route_revision, '') IN ?", mcpIDs, revisions).Error
}

func (c *Client) DeleteMCPOAuthTokens(ctx context.Context, userID, mcpID string) error {
	if err := c.db.WithContext(ctx).Delete(&types.MCPOAuthToken{}, "user_id = ? AND mcp_id = ?", userID, mcpID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return c.triggerMCPOAuthTokenChange(ctx, mcpID)
}

func (c *Client) DeleteMCPOAuthTokenForAllUsers(ctx context.Context, mcpID string) error {
	if err := c.db.WithContext(ctx).Delete(&types.MCPOAuthToken{}, "mcp_id = ?", mcpID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return c.triggerMCPOAuthTokenChange(ctx, mcpID)
}

func (c *Client) triggerMCPOAuthTokenChange(ctx context.Context, mcpID string) error {
	// A vMCP preconfigured OAuth grant's MCPID is "<vmcpID>/<componentID>", which names no MCPServer.
	if mcpID == "" || strings.Contains(mcpID, "/") || c.mcpOAuthTokenTrigger == nil {
		return nil
	}
	return c.mcpOAuthTokenTrigger(ctx, mcpID)
}

// Pending state methods

func (c *Client) CreateMCPOAuthPendingState(ctx context.Context, userID, initiatorUserID, mcpID, mcpURL, tunnelName, oauthAuthRequestID, state, verifier, resourceURL string, oauthConf *oauth2.Config, upstreamChallenge ...string) error {
	return c.CreateMCPOAuthPendingStateForRoute(ctx, userID, initiatorUserID, mcpID, mcpURL, tunnelName, "", oauthAuthRequestID, state, verifier, resourceURL, oauthConf, upstreamChallenge...)
}

func (c *Client) CreateMCPOAuthPendingStateForRoute(ctx context.Context, userID, initiatorUserID, mcpID, mcpURL, tunnelName, routeRevision, oauthAuthRequestID, state, verifier, resourceURL string, oauthConf *oauth2.Config, upstreamChallenge ...string) error {
	hashedState := fmt.Sprintf("%x", sha256.Sum256([]byte(state)))
	ps := &types.MCPOAuthPendingState{
		RouteRevision:      routeRevision,
		HashedState:        hashedState,
		State:              state,
		Verifier:           verifier,
		UserID:             userID,
		InitiatorUserID:    initiatorUserID,
		MCPID:              mcpID,
		URL:                mcpURL,
		TunnelName:         tunnelName,
		ResourceURL:        resourceURL,
		OAuthAuthRequestID: oauthAuthRequestID,
		ClientID:           oauthConf.ClientID,
		ClientSecret:       oauthConf.ClientSecret,
		AuthURL:            oauthConf.Endpoint.AuthURL,
		TokenURL:           oauthConf.Endpoint.TokenURL,
		AuthStyle:          oauthConf.Endpoint.AuthStyle,
		RedirectURL:        oauthConf.RedirectURL,
		Scopes:             strings.Join(oauthConf.Scopes, " "),
	}

	if len(upstreamChallenge) > 0 {
		ps.UpstreamChallenge = upstreamChallenge[0]
	}

	if err := c.encryptMCPOAuthPendingState(ctx, ps); err != nil {
		return fmt.Errorf("failed to encrypt pending state: %w", err)
	}

	return c.db.WithContext(ctx).Create(ps).Error
}

func (c *Client) GetMCPOAuthPendingState(ctx context.Context, state string) (*types.MCPOAuthPendingState, error) {
	hashedState := fmt.Sprintf("%x", sha256.Sum256([]byte(state)))
	ps := new(types.MCPOAuthPendingState)
	if err := c.db.WithContext(ctx).Where("hashed_state = ?", hashedState).First(ps).Error; err != nil {
		return nil, err
	}

	if err := c.decryptMCPOAuthPendingState(ctx, ps); err != nil {
		return nil, fmt.Errorf("failed to decrypt pending state: %w", err)
	}

	return ps, nil
}

// ConsumeMCPOAuthPendingState elects one callback across replicas before code exchange.
// Decrypt first so a storage/decryption failure leaves the attempt available to its owner.
func (c *Client) ConsumeMCPOAuthPendingState(ctx context.Context, state string) (*types.MCPOAuthPendingState, error) {
	pending, err := c.GetMCPOAuthPendingState(ctx, state)
	if err != nil {
		return nil, err
	}

	result := c.db.WithContext(ctx).Delete(&types.MCPOAuthPendingState{}, "hashed_state = ?", pending.HashedState)
	if result.Error != nil {
		return nil, result.Error
	}

	if result.RowsAffected != 1 {
		return nil, gorm.ErrRecordNotFound
	}

	return pending, nil
}

// FindMCPOAuthPendingState retrieves the same live attempt after a transaction URL save failed.
func (c *Client) FindMCPOAuthPendingState(ctx context.Context, userID, mcpID, mcpURL, requestID, challenge string) (*types.MCPOAuthPendingState, error) {
	pending := new(types.MCPOAuthPendingState)
	binding := &types.MCPOAuthPendingState{
		UserID:             userID,
		MCPID:              mcpID,
		URL:                mcpURL,
		OAuthAuthRequestID: requestID,
		UpstreamChallenge:  challenge,
	}
	if err := c.db.WithContext(ctx).
		Where(binding, "UserID", "MCPID", "URL", "OAuthAuthRequestID", "UpstreamChallenge").
		Where("created_at > ?", time.Now().Add(-pendingStateTTL)).
		First(pending).Error; err != nil {
		return nil, err
	}

	if err := c.decryptMCPOAuthPendingState(ctx, pending); err != nil {
		return nil, fmt.Errorf("failed to decrypt pending state: %w", err)
	}

	return pending, nil
}

func (c *Client) DeleteMCPOAuthPendingState(ctx context.Context, hashedState string) error {
	return c.db.WithContext(ctx).Delete(&types.MCPOAuthPendingState{}, "hashed_state = ?", hashedState).Error
}

func (c *Client) CleanupExpiredMCPOAuthPendingStates(ctx context.Context, olderThan time.Duration) error {
	cutoff := time.Now().Add(-olderThan)
	if err := c.db.WithContext(ctx).Delete(&types.MCPOAuthChallenge{}, "expires_at < ?", time.Now()).Error; err != nil {
		return err
	}

	if err := c.db.WithContext(ctx).Delete(&types.MCPOAuthAttemptBudget{}, "expires_at < ?", time.Now()).Error; err != nil {
		return err
	}

	return c.db.WithContext(ctx).Delete(&types.MCPOAuthPendingState{}, "created_at < ?", cutoff).Error
}

func (c *Client) runPendingStateCleanup(ctx context.Context) {
	timer := time.NewTimer(pendingStateTTL)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		if err := c.CleanupExpiredMCPOAuthPendingStates(ctx, pendingStateTTL); err != nil {
			slog.Error("Failed to cleanup expired MCP OAuth pending states", "error", err)
		}

		timer.Reset(pendingStateTTL)
	}
}

// Encryption for MCPOAuthToken

func (c *Client) encryptMCPOAuthToken(ctx context.Context, token *types.MCPOAuthToken) error {
	if c.encryptionConfig == nil {
		return nil
	}

	transformer := c.encryptionConfig.Transformers[mcpOAuthTokenGroupResource]
	if transformer == nil {
		return nil
	}

	var (
		b    []byte
		err  error
		errs []error

		dataCtx = mcpOAuthTokenCtx(token)
	)
	if b, err = transformer.TransformToStorage(ctx, []byte(token.AccessToken), dataCtx); err != nil {
		errs = append(errs, err)
	} else {
		token.AccessToken = base64.StdEncoding.EncodeToString(b)
	}
	if b, err = transformer.TransformToStorage(ctx, []byte(token.RefreshToken), dataCtx); err != nil {
		errs = append(errs, err)
	} else {
		token.RefreshToken = base64.StdEncoding.EncodeToString(b)
	}
	if b, err = transformer.TransformToStorage(ctx, []byte(token.ClientID), dataCtx); err != nil {
		errs = append(errs, err)
	} else {
		token.ClientID = base64.StdEncoding.EncodeToString(b)
	}
	if b, err = transformer.TransformToStorage(ctx, []byte(token.ClientSecret), dataCtx); err != nil {
		errs = append(errs, err)
	} else {
		token.ClientSecret = base64.StdEncoding.EncodeToString(b)
	}

	token.Encrypted = true

	return errors.Join(errs...)
}

func (c *Client) decryptMCPOAuthToken(ctx context.Context, token *types.MCPOAuthToken) error {
	if !token.Encrypted || c.encryptionConfig == nil {
		return nil
	}

	transformer := c.encryptionConfig.Transformers[mcpOAuthTokenGroupResource]
	if transformer == nil {
		return nil
	}

	var (
		out, decoded []byte
		n            int
		err          error
		errs         []error

		dataCtx = mcpOAuthTokenCtx(token)
	)

	decoded = make([]byte, base64.StdEncoding.DecodedLen(len(token.AccessToken)))
	n, err = base64.StdEncoding.Decode(decoded, []byte(token.AccessToken))
	if err == nil {
		if out, _, err = transformer.TransformFromStorage(ctx, decoded[:n], dataCtx); err != nil {
			errs = append(errs, err)
		} else {
			token.AccessToken = string(out)
		}
	} else {
		errs = append(errs, err)
	}

	decoded = make([]byte, base64.StdEncoding.DecodedLen(len(token.RefreshToken)))
	n, err = base64.StdEncoding.Decode(decoded, []byte(token.RefreshToken))
	if err == nil {
		if out, _, err = transformer.TransformFromStorage(ctx, decoded[:n], dataCtx); err != nil {
			errs = append(errs, err)
		} else {
			token.RefreshToken = string(out)
		}
	} else {
		errs = append(errs, err)
	}

	decoded = make([]byte, base64.StdEncoding.DecodedLen(len(token.ClientID)))
	n, err = base64.StdEncoding.Decode(decoded, []byte(token.ClientID))
	if err == nil {
		if out, _, err = transformer.TransformFromStorage(ctx, decoded[:n], dataCtx); err != nil {
			errs = append(errs, err)
		} else {
			token.ClientID = string(out)
		}
	} else {
		errs = append(errs, err)
	}

	decoded = make([]byte, base64.StdEncoding.DecodedLen(len(token.ClientSecret)))
	n, err = base64.StdEncoding.Decode(decoded, []byte(token.ClientSecret))
	if err == nil {
		if out, _, err = transformer.TransformFromStorage(ctx, decoded[:n], dataCtx); err != nil {
			errs = append(errs, err)
		} else {
			token.ClientSecret = string(out)
		}
	} else {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

func mcpOAuthTokenCtx(token *types.MCPOAuthToken) value.Context {
	return value.DefaultContext(fmt.Sprintf("%s/%s", mcpOAuthTokenGroupResource.String(), token.MCPID))
}

// Encryption for MCPOAuthPendingState

func (c *Client) encryptMCPOAuthPendingState(ctx context.Context, ps *types.MCPOAuthPendingState) error {
	if c.encryptionConfig == nil {
		return nil
	}

	transformer := c.encryptionConfig.Transformers[mcpOAuthPendingStateGroupResource]
	if transformer == nil {
		// Fall back to using the token transformer if no specific one is configured
		transformer = c.encryptionConfig.Transformers[mcpOAuthTokenGroupResource]
		if transformer == nil {
			return nil
		}
	}

	var (
		b    []byte
		err  error
		errs []error

		dataCtx = mcpOAuthPendingStateCtx(ps)
	)
	if b, err = transformer.TransformToStorage(ctx, []byte(ps.State), dataCtx); err != nil {
		errs = append(errs, err)
	} else {
		ps.State = base64.StdEncoding.EncodeToString(b)
	}
	if b, err = transformer.TransformToStorage(ctx, []byte(ps.Verifier), dataCtx); err != nil {
		errs = append(errs, err)
	} else {
		ps.Verifier = base64.StdEncoding.EncodeToString(b)
	}
	if b, err = transformer.TransformToStorage(ctx, []byte(ps.ClientID), dataCtx); err != nil {
		errs = append(errs, err)
	} else {
		ps.ClientID = base64.StdEncoding.EncodeToString(b)
	}
	if b, err = transformer.TransformToStorage(ctx, []byte(ps.ClientSecret), dataCtx); err != nil {
		errs = append(errs, err)
	} else {
		ps.ClientSecret = base64.StdEncoding.EncodeToString(b)
	}

	ps.Encrypted = true

	return errors.Join(errs...)
}

func (c *Client) decryptMCPOAuthPendingState(ctx context.Context, ps *types.MCPOAuthPendingState) error {
	if !ps.Encrypted || c.encryptionConfig == nil {
		return nil
	}

	transformer := c.encryptionConfig.Transformers[mcpOAuthPendingStateGroupResource]
	if transformer == nil {
		transformer = c.encryptionConfig.Transformers[mcpOAuthTokenGroupResource]
		if transformer == nil {
			return nil
		}
	}

	var (
		out, decoded []byte
		n            int
		err          error
		errs         []error

		dataCtx = mcpOAuthPendingStateCtx(ps)
	)

	decoded = make([]byte, base64.StdEncoding.DecodedLen(len(ps.State)))
	n, err = base64.StdEncoding.Decode(decoded, []byte(ps.State))
	if err == nil {
		if out, _, err = transformer.TransformFromStorage(ctx, decoded[:n], dataCtx); err != nil {
			errs = append(errs, err)
		} else {
			ps.State = string(out)
		}
	} else {
		errs = append(errs, err)
	}

	decoded = make([]byte, base64.StdEncoding.DecodedLen(len(ps.Verifier)))
	n, err = base64.StdEncoding.Decode(decoded, []byte(ps.Verifier))
	if err == nil {
		if out, _, err = transformer.TransformFromStorage(ctx, decoded[:n], dataCtx); err != nil {
			errs = append(errs, err)
		} else {
			ps.Verifier = string(out)
		}
	} else {
		errs = append(errs, err)
	}

	decoded = make([]byte, base64.StdEncoding.DecodedLen(len(ps.ClientID)))
	n, err = base64.StdEncoding.Decode(decoded, []byte(ps.ClientID))
	if err == nil {
		if out, _, err = transformer.TransformFromStorage(ctx, decoded[:n], dataCtx); err != nil {
			errs = append(errs, err)
		} else {
			ps.ClientID = string(out)
		}
	} else {
		errs = append(errs, err)
	}

	decoded = make([]byte, base64.StdEncoding.DecodedLen(len(ps.ClientSecret)))
	n, err = base64.StdEncoding.Decode(decoded, []byte(ps.ClientSecret))
	if err == nil {
		if out, _, err = transformer.TransformFromStorage(ctx, decoded[:n], dataCtx); err != nil {
			errs = append(errs, err)
		} else {
			ps.ClientSecret = string(out)
		}
	} else {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

func mcpOAuthPendingStateCtx(ps *types.MCPOAuthPendingState) value.Context {
	return value.DefaultContext(fmt.Sprintf("%s/%s", mcpOAuthPendingStateGroupResource.String(), ps.MCPID))
}
