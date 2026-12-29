package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	"github.com/obot-platform/obot/pkg/principal"
	sservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

const (
	grantTestPostgresDSNEnv = "OBOT_TEST_POSTGRES_DSN"
	grantTestURL            = "https://provider.example.com/mcp"
)

// rotatingTokenEndpoint is an OAuth token endpoint that rotates refresh tokens, as many providers do: each refresh
// token works once, and using it again is invalid_grant. It counts refreshes, and can be told to fail.
type rotatingTokenEndpoint struct {
	server *httptest.Server

	lock      sync.Mutex
	current   string
	refreshes atomic.Int32
	// status, when set, answers every refresh with this status and a server error.
	status int
	// during, when set, runs while a refresh is answered, before the new token is returned.
	during func()
}

func newRotatingTokenEndpoint(t *testing.T, refreshToken string) *rotatingTokenEndpoint {
	t.Helper()
	endpoint := &rotatingTokenEndpoint{current: refreshToken}
	endpoint.server = httptest.NewServer(http.HandlerFunc(endpoint.serve))
	t.Cleanup(endpoint.server.Close)
	return endpoint
}

func (e *rotatingTokenEndpoint) serve(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.Form.Get("grant_type") != "refresh_token" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	e.lock.Lock()
	defer e.lock.Unlock()
	if e.during != nil {
		e.during()
	}
	w.Header().Set("Content-Type", "application/json")
	if e.status != 0 {
		w.WriteHeader(e.status)
		_, _ = w.Write([]byte(`{"error":"server_error"}`))
		return
	}
	if r.Form.Get("refresh_token") != e.current {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		return
	}
	n := e.refreshes.Add(1)
	e.current = "refresh-" + string('a'+n)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  "access-" + string('a'+n),
		"refresh_token": e.current,
		"token_type":    "Bearer",
		"expires_in":    3600,
	})
}

func (e *rotatingTokenEndpoint) fail(status int) {
	e.lock.Lock()
	defer e.lock.Unlock()
	e.status = status
}

// endpointContext lets refreshes reach the test's token endpoint, on a loopback address that the default strict
// egress client refuses.
func endpointContext(t *testing.T) context.Context {
	t.Helper()
	return context.WithValue(t.Context(), oauth2.HTTPClient, http.DefaultClient)
}

// newGrantTestGateway returns a gateway client over a new SQLite database.
func newGrantTestGateway(t *testing.T) *gatewayclient.Client {
	t.Helper()
	gateway, _ := newGrantTestGatewayDB(t)
	return gateway
}

// newGrantTestGatewayDB is newGrantTestGateway, with its database, for rows that no gateway client method writes on
// their own, such as a delegation of an agent and a user that exist only as IDs.
func newGrantTestGatewayDB(t *testing.T) (*gatewayclient.Client, *gorm.DB) {
	t.Helper()
	services, err := sservices.New(sservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())
	gateway := gatewayclient.New(t.Context(), db, nil, nil, nil, time.Hour, 10, 90, 90, 90, true)
	t.Cleanup(func() { require.NoError(t, gateway.Close()) })
	return gateway, services.DB.DB
}

// storeExpiredGrant stores a vMCP preconfigured OAuth grant whose access token has expired, issued by endpoint.
func storeExpiredGrant(t *testing.T, gateway *gatewayclient.Client, owner, mcpID string, endpoint *rotatingTokenEndpoint) {
	t.Helper()
	require.NoError(t, gateway.ReplaceMCPOAuthGrant(t.Context(), owner, mcpID, grantTestURL, "", "grant-1", "1", &oauth2.Config{
		ClientID: "client",
		Endpoint: oauth2.Endpoint{TokenURL: endpoint.server.URL, AuthStyle: oauth2.AuthStyleInParams},
		Scopes:   []string{"read"},
	}, &oauth2.Token{
		AccessToken:  "access-expired",
		RefreshToken: endpoint.current,
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(-time.Hour),
	}))
}

// refreshConcurrently gets a token for the grant from callers goroutines on each gateway, each through a token source
// of its own, as every agent's connection has, and returns the access tokens they got.
func refreshConcurrently(t *testing.T, gateways []*gatewayclient.Client, owner, mcpID string, callers int) []string {
	t.Helper()
	var (
		wait    sync.WaitGroup
		start   = make(chan struct{})
		lock    sync.Mutex
		results []string
		errs    []error
	)
	for _, gateway := range gateways {
		store := NewGlobalTokenStore(gateway)
		for range callers {
			wait.Go(func() {
				<-start
				source, err := store.ForUserAndMCP(owner, mcpID, grantTestURL, "").TokenSource(endpointContext(t))
				var token *oauth2.Token
				if err == nil {
					token, err = source.Token()
				}
				lock.Lock()
				defer lock.Unlock()
				if err != nil {
					errs = append(errs, err)
					return
				}
				results = append(results, token.AccessToken)
			})
		}
	}
	close(start)
	wait.Wait()
	require.Empty(t, errs)
	return results
}

// postgresGrantGateways returns the gateway clients of n replicas, each with a connection pool of its own, on one
// PostgreSQL schema of their own. It skips the test unless OBOT_TEST_POSTGRES_DSN names a PostgreSQL URL whose user
// can create schemas.
func postgresGrantGateways(t *testing.T, n int) []*gatewayclient.Client {
	t.Helper()
	dsn := os.Getenv(grantTestPostgresDSNEnv)
	if dsn == "" {
		t.Skipf("set %s to a PostgreSQL URL whose user can create schemas", grantTestPostgresDSNEnv)
	}
	admin, err := sservices.New(sservices.Config{DSN: dsn})
	require.NoError(t, err)
	schema := "obot_grant_refresh_" + strings.ReplaceAll(uuid.New().String(), "-", "")
	require.NoError(t, admin.DB.DB.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		require.NoError(t, admin.DB.DB.Exec("DROP SCHEMA "+schema+" CASCADE").Error)
		require.NoError(t, admin.DB.SQLDB.Close())
	})
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()

	replica := func(migrate bool) *gatewayclient.Client {
		services, err := sservices.New(sservices.Config{DSN: u.String()})
		require.NoError(t, err)
		db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, migrate)
		require.NoError(t, err)
		require.NoError(t, db.AutoMigrate())
		gateway := gatewayclient.New(t.Context(), db, nil, nil, nil, time.Hour, 10, 90, 90, 90, true)
		t.Cleanup(func() {
			require.NoError(t, gateway.Close())
			require.NoError(t, services.DB.SQLDB.Close())
		})
		return gateway
	}
	gateways := make([]*gatewayclient.Client, 0, n)
	for i := range n {
		gateways = append(gateways, replica(i == 0))
	}
	return gateways
}

// TestSharedGrantRefreshesOnce checks that many agents whose shared vMCP grant expired at once refresh it once:
// every caller but the first finds the token the first stored, rather than refreshing a refresh token the provider
// has already rotated, which would fail and invalidate the grant for everyone.
func TestSharedGrantRefreshesOnce(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := principal.PreconfiguredOAuthOwner("vmcp1test"), "vmcp1test/component"
	storeExpiredGrant(t, gateway, owner, mcpID, endpoint)

	results := refreshConcurrently(t, []*gatewayclient.Client{gateway}, owner, mcpID, 20)
	require.Len(t, results, 20)
	for _, token := range results {
		require.Equal(t, "access-b", token)
	}
	require.EqualValues(t, 1, endpoint.refreshes.Load())

	// The refresh was saved with the rotated refresh token, and kept who authorized the grant.
	stored, err := gateway.GetMCPOAuthToken(t.Context(), owner, mcpID, grantTestURL, "")
	require.NoError(t, err)
	require.Equal(t, "access-b", stored.AccessToken)
	require.Equal(t, "refresh-b", stored.RefreshToken)
	require.Equal(t, "grant-1", stored.GrantID)
	require.Equal(t, "1", stored.AuthorizedBy)
	require.NotNil(t, stored.AuthorizedAt)
}

// TestSharedGrantRefreshesOnceAcrossPostgresReplicas runs TestSharedGrantRefreshesOnce with 20 agents spread over two
// replicas, each with its own connection pool, which only the advisory lock serializes. Set OBOT_TEST_POSTGRES_DSN to
// a PostgreSQL URL whose user can create schemas to run it.
func TestSharedGrantRefreshesOnceAcrossPostgresReplicas(t *testing.T) {
	replicas := postgresGrantGateways(t, 2)
	first, second := replicas[0], replicas[1]

	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := principal.PreconfiguredOAuthOwner("vmcp1test"), "vmcp1test/component"
	storeExpiredGrant(t, first, owner, mcpID, endpoint)

	results := refreshConcurrently(t, []*gatewayclient.Client{first, second}, owner, mcpID, 10)
	require.Len(t, results, 20)
	for _, token := range results {
		require.Equal(t, "access-b", token)
	}
	require.EqualValues(t, 1, endpoint.refreshes.Load())

	stored, err := second.GetMCPOAuthToken(t.Context(), owner, mcpID, grantTestURL, "")
	require.NoError(t, err)
	require.Equal(t, "refresh-b", stored.RefreshToken)
	require.Nil(t, stored.InvalidatedAt)
}

// TestSharedGrantRefreshFailures checks that a refresh the provider refuses with invalid_grant marks the grant invalid
// for every agent, and that one that fails for a reason that may pass leaves it valid.
func TestSharedGrantRefreshFailures(t *testing.T) {
	for _, tt := range []struct {
		name        string
		status      int
		refresh     string
		wantErr     error
		wantInvalid bool
	}{
		{
			name:        "refused refresh token",
			refresh:     "refresh-stale",
			wantErr:     ErrOAuthGrantInvalid,
			wantInvalid: true,
		},
		{
			name:    "provider outage",
			status:  http.StatusServiceUnavailable,
			wantErr: ErrOAuthGrantUnavailable,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newGrantTestGateway(t)
			if os.Getenv(grantTestPostgresDSNEnv) != "" {
				// The refresh runs in the lock's transaction there, which must not roll back the grant's invalidation.
				gateway = postgresGrantGateways(t, 1)[0]
			}
			endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
			owner, mcpID := principal.PreconfiguredOAuthOwner("vmcp1test"), "vmcp1test/component"
			storeExpiredGrant(t, gateway, owner, mcpID, endpoint)
			if tt.refresh != "" {
				endpoint.lock.Lock()
				endpoint.current = tt.refresh
				endpoint.lock.Unlock()
			}
			if tt.status != 0 {
				endpoint.fail(tt.status)
			}

			store := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "")
			source, err := store.TokenSource(endpointContext(t))
			require.NoError(t, err)
			_, err = source.Token()
			require.ErrorIs(t, err, tt.wantErr)
			// The failure never carries the provider's body or a token.
			require.NotContains(t, err.Error(), "refresh-")
			require.NotContains(t, err.Error(), "access-")

			stored, err := gateway.GetMCPOAuthToken(t.Context(), owner, mcpID, grantTestURL, "")
			require.NoError(t, err)
			require.Equal(t, tt.wantInvalid, stored.InvalidatedAt != nil)

			// Every later agent is refused outright while the grant is invalid, and the others may try again.
			_, err = store.TokenSource(endpointContext(t))
			if tt.wantInvalid {
				require.ErrorIs(t, err, ErrOAuthGrantInvalid)
				require.NotEmpty(t, stored.InvalidReason)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestSharedGrantChangedDuringRefresh checks that a token refreshed while an administrator revoked the grant, or
// authorized it again, is never used: it is of an account the vMCP no longer uses.
func TestSharedGrantChangedDuringRefresh(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(t *testing.T, gateway *gatewayclient.Client, owner, mcpID string)
	}{
		{
			name: "revoked",
			change: func(t *testing.T, gateway *gatewayclient.Client, owner, mcpID string) {
				t.Helper()
				require.NoError(t, gateway.DeleteMCPOAuthGrants(t.Context(), owner, mcpID, []string{"grant-1"}))
			},
		},
		{
			name: "authorized again",
			change: func(t *testing.T, gateway *gatewayclient.Client, owner, mcpID string) {
				t.Helper()
				require.NoError(t, gateway.ReplaceMCPOAuthGrant(t.Context(), owner, mcpID, grantTestURL, "", "grant-2", "1", &oauth2.Config{
					ClientID: "client",
					Endpoint: oauth2.Endpoint{TokenURL: "https://provider.example.com/token"},
				}, &oauth2.Token{AccessToken: "access-other", Expiry: time.Now().Add(time.Hour)}))
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newGrantTestGateway(t)
			if os.Getenv(grantTestPostgresDSNEnv) != "" {
				gateway = postgresGrantGateways(t, 1)[0]
			}
			endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
			owner, mcpID := principal.PreconfiguredOAuthOwner("vmcp1test"), "vmcp1test/component"
			storeExpiredGrant(t, gateway, owner, mcpID, endpoint)
			endpoint.during = func() { tt.change(t, gateway, owner, mcpID) }

			source, err := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "").TokenSource(endpointContext(t))
			require.NoError(t, err)
			_, err = source.Token()
			require.ErrorIs(t, err, ErrOAuthGrantInvalid)
			require.Equal(t, int32(1), endpoint.refreshes.Load())
		})
	}
}

// TestSharedGrantTargetBinding checks that a grant is never used for an upstream other than the one it was authorized
// for, and that a revoked grant is refused rather than read as having no token.
func TestSharedGrantTargetBinding(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := principal.PreconfiguredOAuthOwner("vmcp1test"), "vmcp1test/component"
	storeExpiredGrant(t, gateway, owner, mcpID, endpoint)
	store := NewGlobalTokenStore(gateway)

	_, err := store.ForUserAndMCP(owner, mcpID, "https://elsewhere.example.com/mcp", "").TokenSource(t.Context())
	require.ErrorIs(t, err, ErrOAuthGrantInvalid)

	require.NoError(t, gateway.DeleteMCPOAuthGrants(t.Context(), owner, mcpID, []string{"grant-1"}))
	_, err = store.ForUserAndMCP(owner, mcpID, grantTestURL, "").TokenSource(t.Context())
	require.ErrorIs(t, err, ErrOAuthGrantInvalid)
	require.False(t, errors.Is(err, ErrOAuthGrantUnavailable))
}

// TestSharedGrantRefreshesOfManyGrantsKeepThePool refreshes more distinct grants at once than the connection pool has
// connections: each refresh holds one, and only a few refresh at a time, so none waits for a connection another holds.
func TestSharedGrantRefreshesOfManyGrantsKeepThePool(t *testing.T) {
	gateway := postgresGrantGateways(t, 1)[0]
	endpoints := make([]*rotatingTokenEndpoint, 8)
	owner := principal.PreconfiguredOAuthOwner("vmcp1test")
	mcpIDs := make([]string, len(endpoints))
	for i := range endpoints {
		endpoints[i] = newRotatingTokenEndpoint(t, "refresh-initial")
		mcpIDs[i] = "vmcp1test/component-" + string('a'+rune(i))
		storeExpiredGrant(t, gateway, owner, mcpIDs[i], endpoints[i])
	}
	store := NewGlobalTokenStore(gateway)
	ctx, cancel := context.WithTimeout(endpointContext(t), 30*time.Second)
	defer cancel()
	var (
		wait sync.WaitGroup
		lock sync.Mutex
		errs []error
	)
	for i := range endpoints {
		for range 3 {
			wait.Go(func() {
				source, err := store.ForUserAndMCP(owner, mcpIDs[i], grantTestURL, "").TokenSource(ctx)
				if err == nil {
					_, err = source.Token()
				}
				if err != nil {
					lock.Lock()
					errs = append(errs, err)
					lock.Unlock()
				}
			})
		}
	}
	wait.Wait()
	require.Empty(t, errs)
	for _, endpoint := range endpoints {
		require.EqualValues(t, 1, endpoint.refreshes.Load())
	}
}

// TestPairTokenRefreshesOnce checks that an upstream account a user connected through an agent, which the agent uses
// for the user in many requests at once, is refreshed once when it expires: every request but the first finds the
// token the first stored, so that a provider that rotates refresh tokens never refuses the old one, which would read
// as the account being revoked.
func TestPairTokenRefreshesOnce(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := principal.DelegatedOwner{AgentID: 7, UserID: 9}.String(), "ms1vmcpi1pair-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, grantTestURL, endpoint)

	results := refreshConcurrently(t, []*gatewayclient.Client{gateway}, owner, mcpID, 20)
	require.Len(t, results, 20)
	for _, token := range results {
		require.Equal(t, "access-b", token)
	}
	require.EqualValues(t, 1, endpoint.refreshes.Load())
	stored, err := gateway.GetMCPOAuthToken(t.Context(), owner, mcpID, grantTestURL, "")
	require.NoError(t, err)
	require.Equal(t, "refresh-b", stored.RefreshToken)
}

// storeExpiredUserToken stores a token of owner, a user or a user connected through an agent, for url, whose access
// token has expired, issued by endpoint.
func storeExpiredUserToken(t *testing.T, gateway *gatewayclient.Client, owner, mcpID, url string, endpoint *rotatingTokenEndpoint) {
	t.Helper()
	require.NoError(t, NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, url, "").SetTokenConfig(t.Context(), &oauth2.Config{
		ClientID: "client",
		Endpoint: oauth2.Endpoint{TokenURL: endpoint.server.URL, AuthStyle: oauth2.AuthStyleInParams},
	}, &oauth2.Token{
		AccessToken:  "access-expired",
		RefreshToken: endpoint.current,
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(-time.Hour),
	}))
}

// TestUserTokenRefreshesOnce checks that requests that find a user's own token expired at once, each with a token
// source of its own as every proxied request has, refresh it once (#8746). With a provider that rotates refresh
// tokens, every refresh but the first would be refused.
func TestUserTokenRefreshesOnce(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, grantTestURL, endpoint)

	results := refreshConcurrently(t, []*gatewayclient.Client{gateway}, owner, mcpID, 20)
	require.Len(t, results, 20)
	for _, token := range results {
		require.Equal(t, "access-b", token)
	}
	require.EqualValues(t, 1, endpoint.refreshes.Load())
	stored, err := gateway.GetMCPOAuthToken(t.Context(), owner, mcpID, grantTestURL, "")
	require.NoError(t, err)
	require.Equal(t, "refresh-b", stored.RefreshToken)
}

// TestUserTokenRefreshesOnceAcrossPostgresReplicas runs TestUserTokenRefreshesOnce over two replicas, which only the
// advisory lock serializes. Set OBOT_TEST_POSTGRES_DSN to run it.
func TestUserTokenRefreshesOnceAcrossPostgresReplicas(t *testing.T) {
	replicas := postgresGrantGateways(t, 2)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, replicas[0], owner, mcpID, grantTestURL, endpoint)

	results := refreshConcurrently(t, replicas, owner, mcpID, 10)
	require.Len(t, results, 20)
	for _, token := range results {
		require.Equal(t, "access-b", token)
	}
	require.EqualValues(t, 1, endpoint.refreshes.Load())
}

// TestUserTokenSourcePicksUpAnotherRefresh checks that a token source that outlives a refresh made through another,
// as a long-lived session's does, uses the token that was saved instead of refreshing a rotated refresh token.
func TestUserTokenSourcePicksUpAnotherRefresh(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, grantTestURL, endpoint)
	store := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "")

	first, err := store.TokenSource(endpointContext(t))
	require.NoError(t, err)
	second, err := store.TokenSource(endpointContext(t))
	require.NoError(t, err)

	token, err := second.Token()
	require.NoError(t, err)
	require.Equal(t, "access-b", token.AccessToken)
	token, err = first.Token()
	require.NoError(t, err)
	require.Equal(t, "access-b", token.AccessToken)
	require.EqualValues(t, 1, endpoint.refreshes.Load())
}

// TestUserTokenRefreshRefusesAnotherURL checks that the refresher neither refreshes nor uses a stored token for another
// URL than its connection's, which the store's read falls back to when the user has only one token.
func TestUserTokenRefreshRefusesAnotherURL(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, "https://other.example.com/mcp", endpoint)

	store := &tokenStore{gatewayClient: gateway, userID: owner, mcpID: mcpID, mcpURL: grantTestURL}
	expired := &oauth2.Token{AccessToken: "access-expired", RefreshToken: "refresh-initial", Expiry: time.Now().Add(-time.Hour)}
	_, err := oauth2.ReuseTokenSource(expired, &lockedTokenRefresher{store: store, httpClient: http.DefaultClient}).Token()
	require.Error(t, err)
	require.Zero(t, endpoint.refreshes.Load())
}

// TestUserTokenRefreshAfterDisconnect checks that a token source whose token was removed meanwhile, as when the user
// disconnects the account, fails without refreshing it.
func TestUserTokenRefreshAfterDisconnect(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, grantTestURL, endpoint)
	store := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "")

	source, err := store.TokenSource(endpointContext(t))
	require.NoError(t, err)
	require.NoError(t, store.DeleteTokenConfig(t.Context()))
	_, err = source.Token()
	require.Error(t, err)
	require.Zero(t, endpoint.refreshes.Load())
}

// TestUserTokenRefreshRetriesSave checks that a refreshed token whose save fails once is saved again, without
// refreshing the refresh token that the provider has already rotated.
func TestUserTokenRefreshRetriesSave(t *testing.T) {
	gateway, db := newGrantTestGatewayDB(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, grantTestURL, endpoint)

	var updates atomic.Int32
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:fail-first-token-save", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "MCPOAuthToken" && updates.Add(1) == 1 {
			_ = tx.AddError(errors.New("temporary database error"))
		}
	}))

	source, err := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "").TokenSource(endpointContext(t))
	require.NoError(t, err)
	token, err := source.Token()
	require.NoError(t, err)
	require.Equal(t, "access-b", token.AccessToken)
	require.EqualValues(t, 1, endpoint.refreshes.Load())
	require.GreaterOrEqual(t, updates.Load(), int32(2))
	stored, err := gateway.GetMCPOAuthToken(t.Context(), owner, mcpID, grantTestURL, "")
	require.NoError(t, err)
	require.Equal(t, "refresh-b", stored.RefreshToken)
}

// TestUserTokenRefreshRefusesLocalTokenEndpointWithoutClient checks that, with no HTTP client in its context, a
// refresh uses the strict egress client, which refuses a loopback token endpoint.
func TestUserTokenRefreshRefusesLocalTokenEndpointWithoutClient(t *testing.T) {
	gateway := newGrantTestGateway(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, grantTestURL, endpoint)

	source, err := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "").TokenSource(t.Context())
	require.NoError(t, err)
	_, err = source.Token()
	require.Error(t, err)
	require.Zero(t, endpoint.refreshes.Load())
}

// TestUserTokenRefreshOutlastsABriefSaveOutage checks that the attempts to save a refreshed token are spread out, so
// that a database outage of a few milliseconds does not lose a refresh token the provider has already rotated.
func TestUserTokenRefreshOutlastsABriefSaveOutage(t *testing.T) {
	gateway, db := newGrantTestGatewayDB(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, grantTestURL, endpoint)

	var outageStart atomic.Int64
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:brief-token-save-outage", func(tx *gorm.DB) {
		if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "MCPOAuthToken" {
			return
		}
		outageStart.CompareAndSwap(0, time.Now().UnixNano())
		if time.Since(time.Unix(0, outageStart.Load())) < 30*time.Millisecond {
			_ = tx.AddError(errors.New("database unavailable"))
		}
	}))

	source, err := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "").TokenSource(endpointContext(t))
	require.NoError(t, err)
	token, err := source.Token()
	require.NoError(t, err)
	require.Equal(t, "access-b", token.AccessToken)
	require.EqualValues(t, 1, endpoint.refreshes.Load())
}

// TestUserTokenRefreshKeepsTheTokenWhenSavesFail checks that a refreshed token whose every save fails is still used,
// as a vMCP's shared grant's is: the provider may have rotated the refresh token, so failing the request would only
// leave the caller with nothing.
func TestUserTokenRefreshKeepsTheTokenWhenSavesFail(t *testing.T) {
	gateway, db := newGrantTestGatewayDB(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, grantTestURL, endpoint)

	var updates atomic.Int32
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:fail-every-token-save", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "MCPOAuthToken" {
			updates.Add(1)
			_ = tx.AddError(errors.New("database unavailable"))
		}
	}))

	source, err := NewGlobalTokenStore(gateway).ForUserAndMCP(owner, mcpID, grantTestURL, "").TokenSource(endpointContext(t))
	require.NoError(t, err)
	token, err := source.Token()
	require.NoError(t, err)
	require.Equal(t, "access-b", token.AccessToken)
	require.EqualValues(t, 1, endpoint.refreshes.Load())
	require.EqualValues(t, sharedGrantSaveAttempts, updates.Load())
}

// TestUserTokenRefreshWaitersShareTheResult checks that callers in one process that find a token expired while it is
// being refreshed take the refreshing caller's result, rather than each taking the refresh lock, and a database slot,
// only to read the token again.
func TestUserTokenRefreshWaitersShareTheResult(t *testing.T) {
	gateway, db := newGrantTestGatewayDB(t)
	endpoint := newRotatingTokenEndpoint(t, "refresh-initial")
	// Keep the refresh in flight until every caller has asked for a token.
	endpoint.during = func() { time.Sleep(100 * time.Millisecond) }
	owner, mcpID := "9", "ms1user-component"
	storeExpiredUserToken(t, gateway, owner, mcpID, grantTestURL, endpoint)

	store := NewGlobalTokenStore(gateway)
	sources := make([]oauth2.TokenSource, 20)
	for i := range sources {
		source, err := store.ForUserAndMCP(owner, mcpID, grantTestURL, "").TokenSource(endpointContext(t))
		require.NoError(t, err)
		sources[i] = source
	}

	var reads atomic.Int32
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:count-token-reads", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "MCPOAuthToken" {
			reads.Add(1)
		}
	}))

	var wait sync.WaitGroup
	for _, source := range sources {
		wait.Go(func() {
			token, err := source.Token()
			assert.NoError(t, err)
			if token != nil {
				assert.Equal(t, "access-b", token.AccessToken)
			}
		})
	}
	wait.Wait()
	require.EqualValues(t, 1, endpoint.refreshes.Load())
	// One read under the lock, and one by the save.
	require.EqualValues(t, 2, reads.Load(), "only the refreshing caller reads the token under the lock")
}
