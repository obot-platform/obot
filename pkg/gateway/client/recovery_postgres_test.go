package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"uuid"

	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	storageservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/stretchr/testify/require"
)

func newRecoveryPostgresClients(t *testing.T) (*Client, *Client) {
	t.Helper()

	postgresDSN := os.Getenv(postgresUserLimitTestDSNEnv)
	if postgresDSN == "" {
		t.Skipf("set %s to a PostgreSQL URL whose user can create schemas", postgresUserLimitTestDSNEnv)
	}

	adminServices, err := storageservices.New(storageservices.Config{DSN: postgresDSN})
	require.NoError(t, err)
	schema := "obot_recovery_" + strings.ReplaceAll(uuid.New().String(), "-", "")
	require.NoError(t, adminServices.DB.DB.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		if err := adminServices.DB.DB.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Errorf("dropping isolated PostgreSQL schema: %v", err)
		}
		_ = adminServices.DB.SQLDB.Close()
	})

	scopedDSN := postgresUserLimitTestDSN(t, postgresDSN, schema)
	dbA := newPostgresUserLimitTestDB(t, scopedDSN)
	dbB := newPostgresUserLimitTestDB(t, scopedDSN)
	migrator, err := storageservices.New(storageservices.Config{DSN: scopedDSN})
	require.NoError(t, err)
	t.Cleanup(func() { _ = migrator.DB.SQLDB.Close() })
	migrationDB, err := gatewaydb.New(migrator.DB.DB, migrator.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, migrationDB.AutoMigrate())

	return newPostgresUserLimitTestClient(dbA), newPostgresUserLimitTestClient(dbB)
}

func runRecoveryExchanges(ctx context.Context, t *testing.T, requests map[*Client][]ExchangeRequest) (int, int) {
	t.Helper()

	start := make(chan struct{})
	results := make(chan error)
	var total int
	for c, reqs := range requests {
		for _, req := range reqs {
			total++
			go func() {
				<-start
				_, err := c.ExchangeRecoveryGrant(ctx, req)
				results <- err
			}()
		}
	}
	close(start)

	var succeeded, rejected int
	for range total {
		err := <-results
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrRecoveryGrantRejected):
			rejected++
		default:
			t.Fatalf("unexpected exchange error: %v", err)
		}
	}
	return succeeded, rejected
}

func TestExchangeRecoveryGrantAcrossPostgresClients(t *testing.T) {
	clientA, clientB := newRecoveryPostgresClients(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	now := time.Now()

	sameGrant := func(i int) ExchangeRequest {
		req := recoveryExchange("same-grant", now, now)
		req.SessionHash = fmt.Sprintf("same-grant-session-%d", i)
		return req
	}
	succeeded, rejected := runRecoveryExchanges(ctx, t, map[*Client][]ExchangeRequest{
		clientA: {sameGrant(0), sameGrant(1), sameGrant(2)},
		clientB: {sameGrant(3), sameGrant(4), sameGrant(5)},
	})
	require.Equal(t, 1, succeeded)
	require.Equal(t, 5, rejected)

	later := now.Add(time.Second)
	succeeded, _ = runRecoveryExchanges(ctx, t, map[*Client][]ExchangeRequest{
		clientA: {recoveryExchange("grant-a", later, later)},
		clientB: {recoveryExchange("grant-b", later, later)},
	})
	require.Equal(t, 2, succeeded)

	var live int64
	require.NoError(t, liveRecoveryGrants(clientA.db.WithContext(ctx), later).Count(&live).Error)
	require.EqualValues(t, 1, live)
}
