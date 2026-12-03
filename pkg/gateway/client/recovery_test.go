package client

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	apitypes "github.com/obot-platform/obot/apiclient/types"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
)

func recoveryExchange(id string, issuedAt, now time.Time) ExchangeRequest {
	return ExchangeRequest{
		ID:          id,
		Subject:     "contact@example.com",
		Actor:       "support@example.com",
		Reason:      "Restore access",
		IssuedAt:    issuedAt,
		Expiry:      issuedAt.Add(time.Hour),
		SourceIP:    "192.0.2.10",
		SessionHash: "session-" + id,
		Now:         now,
	}
}

func countRecoveryTestUsers(t *testing.T, c *Client) int64 {
	t.Helper()
	var count int64
	require.NoError(t, c.db.WithContext(t.Context()).Model(new(gatewaytypes.User)).Count(&count).Error)
	return count
}

func TestEnsureRecoveryUser(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()

	user, err := c.EnsureRecoveryUser(ctx, "contact@example.com")
	require.NoError(t, err)
	require.True(t, user.Recovery)
	require.Equal(t, apitypes.RoleBasic, user.Role)
	require.Equal(t, "obot-recovery:contact@example.com", user.Username)
	require.Equal(t, "contact@example.com", user.Email)

	again, err := c.EnsureRecoveryUser(ctx, "contact@example.com")
	require.NoError(t, err)
	require.Equal(t, user.ID, again.ID)

	other, err := c.EnsureRecoveryUser(ctx, "other@example.com")
	require.NoError(t, err)
	require.NotEqual(t, user.ID, other.ID)

	stored, err := c.UserByID(ctx, fmt.Sprint(user.ID))
	require.NoError(t, err)
	require.True(t, stored.Recovery)
}

func TestEnsureRecoveryUserLeavesAnExistingUserAlone(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()

	existing, err := ensureUserLimitTestIdentity(ctx, c, "contact@example.com", "contact@example.com", UserLimit{Unlimited: true})
	require.NoError(t, err)

	recoveryUser, err := c.EnsureRecoveryUser(ctx, "contact@example.com")
	require.NoError(t, err)
	require.NotEqual(t, existing.ID, recoveryUser.ID)

	stored, err := c.UserByID(ctx, fmt.Sprint(existing.ID))
	require.NoError(t, err)
	require.False(t, stored.Recovery)
	require.Equal(t, "contact@example.com", stored.Username)
	require.Equal(t, existing.Role, stored.Role)

	identities, err := c.FindIdentitiesForUser(ctx, existing.ID)
	require.NoError(t, err)
	require.Len(t, identities, 1)
}

func TestFirstSignInAfterARecoveryUserGetsItsOwnUser(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()

	recoveryUser, err := c.EnsureRecoveryUser(ctx, "contact@example.com")
	require.NoError(t, err)

	// Local, among others, uses the email as the username.
	signedIn, err := c.EnsureIdentityWithRole(ctx, &gatewaytypes.Identity{
		AuthProviderName:      system.LocalAuthProvider,
		AuthProviderNamespace: system.DefaultNamespace,
		ProviderUsername:      "contact@example.com",
		ProviderUserID:        "contact@example.com",
		Email:                 "contact@example.com",
	}, "", apitypes.RoleBasic, UserLimit{Unlimited: true})
	require.NoError(t, err)
	require.False(t, signedIn.Recovery)
	require.NotEqual(t, recoveryUser.ID, signedIn.ID)
	require.Equal(t, "contact@example.com", signedIn.Username)
}

func TestRecoveryUsersDoNotCountTowardTheUserLimit(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()

	_, err := ensureUserLimitTestIdentity(ctx, c, "member", "member@example.com", UserLimit{Maximum: 1})
	require.NoError(t, err)

	recoveryUser, err := c.EnsureRecoveryUser(ctx, "contact@example.com")
	require.NoError(t, err)
	require.True(t, recoveryUser.Recovery)

	require.EqualValues(t, 1, countIdentityUserLimitTestUsers(t, c, true))
	require.EqualValues(t, 2, countIdentityUserLimitTestUsers(t, c, false))
}

func TestExchangeRecoveryGrant(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()
	now := time.Now().Truncate(time.Second)

	grant, err := c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-1", now.Add(-time.Minute), now))
	require.NoError(t, err)
	require.Equal(t, "grant-1", grant.JTI)
	require.Equal(t, "support@example.com", grant.Actor)
	require.Equal(t, "Restore access", grant.Reason)
	require.Equal(t, "192.0.2.10", grant.SourceIP)
	require.True(t, grant.SessionExpiresAt.Equal(now.Add(time.Hour)))
	require.Nil(t, grant.EndedAt)

	live, err := c.LiveRecoveryGrant(ctx, "session-grant-1", now)
	require.NoError(t, err)
	require.NotNil(t, live)
	require.Equal(t, grant.UserID, live.UserID)
	require.True(t, live.SessionExpiresAt.Equal(now.Add(time.Hour)))

	user, err := c.UserByID(ctx, fmt.Sprint(grant.UserID))
	require.NoError(t, err)
	require.True(t, user.Recovery)

	// Reuse is refused.
	_, err = c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-1", now.Add(-time.Minute), now))
	require.ErrorIs(t, err, ErrRecoveryGrantRejected)

	// An older grant is refused.
	_, err = c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-0", now.Add(-2*time.Minute), now))
	require.ErrorIs(t, err, ErrRecoveryGrantRejected)

	// A grant issued at the same time is accepted, and ends the first session.
	second, err := c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-2", now.Add(-time.Minute), now.Add(time.Second)))
	require.NoError(t, err)
	require.Equal(t, grant.UserID, second.UserID)

	live, err = c.LiveRecoveryGrant(ctx, "session-grant-1", now.Add(time.Second))
	require.NoError(t, err)
	require.Nil(t, live)
	live, err = c.LiveRecoveryGrant(ctx, "session-grant-2", now.Add(time.Second))
	require.NoError(t, err)
	require.NotNil(t, live)
}

func TestExchangeRecoveryGrantRefusedWhileDisabled(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()
	now := time.Now()

	require.NoError(t, c.SetSupportRecoveryDisabled(ctx, true, now))
	_, err := c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-1", now, now))
	require.ErrorIs(t, err, ErrRecoveryGrantRejected)
	require.Zero(t, countRecoveryTestUsers(t, c))

	require.NoError(t, c.SetSupportRecoveryDisabled(ctx, false, now))
	_, err = c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-1", now, now))
	require.NoError(t, err)
}

func TestRefusedRecoveryGrantsCreateNoUser(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()
	now := time.Now()

	_, err := c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-1", now, now))
	require.NoError(t, err)

	older := recoveryExchange("grant-0", now.Add(-time.Minute), now)
	older.Subject = "someone-else@example.com"
	_, err = c.ExchangeRecoveryGrant(ctx, older)
	require.ErrorIs(t, err, ErrRecoveryGrantRejected)
	require.EqualValues(t, 1, countRecoveryTestUsers(t, c))
}

func TestConcurrentExchangesOfOneGrant(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()
	now := time.Now()

	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
		rejected  int
	)
	for i := range 10 {
		wg.Go(func() {
			req := recoveryExchange("grant-1", now, now)
			req.SessionHash = fmt.Sprintf("session-%d", i)
			_, err := c.ExchangeRecoveryGrant(ctx, req)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrRecoveryGrantRejected):
				rejected++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()

	require.Equal(t, 1, succeeded)
	require.Equal(t, 9, rejected)
}

func TestRecoverySessionQueries(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()
	now := time.Now()

	live, err := c.HasLiveRecoverySession(ctx, now)
	require.NoError(t, err)
	require.False(t, live)

	_, err = c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-1", now, now))
	require.NoError(t, err)

	live, err = c.HasLiveRecoverySession(ctx, now)
	require.NoError(t, err)
	require.True(t, live)

	// The session expires an hour after the exchange without any write.
	expired := now.Add(time.Hour)
	grant, err := c.LiveRecoveryGrant(ctx, "session-grant-1", expired)
	require.NoError(t, err)
	require.Nil(t, grant)
	live, err = c.HasLiveRecoverySession(ctx, expired)
	require.NoError(t, err)
	require.False(t, live)

	// Ending another grant leaves this one live.
	ended, err := c.EndRecoverySessions(ctx, now, "another-grant")
	require.NoError(t, err)
	require.Zero(t, ended)
	grant, err = c.LiveRecoveryGrant(ctx, "session-grant-1", now)
	require.NoError(t, err)
	require.NotNil(t, grant)

	ended, err = c.EndRecoverySessions(ctx, now, "grant-1")
	require.NoError(t, err)
	require.EqualValues(t, 1, ended)
	grant, err = c.LiveRecoveryGrant(ctx, "session-grant-1", now)
	require.NoError(t, err)
	require.Nil(t, grant)

	// Ending every session.
	_, err = c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-2", now, now))
	require.NoError(t, err)
	ended, err = c.EndRecoverySessions(ctx, now)
	require.NoError(t, err)
	require.EqualValues(t, 1, ended)
	live, err = c.HasLiveRecoverySession(ctx, now)
	require.NoError(t, err)
	require.False(t, live)
}

func TestDisablingSupportRecoveryEndsLiveSessions(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()
	now := time.Now()

	disabled, err := c.SupportRecoveryDisabled(ctx)
	require.NoError(t, err)
	require.False(t, disabled)

	_, err = c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-1", now, now))
	require.NoError(t, err)

	require.NoError(t, c.SetSupportRecoveryDisabled(ctx, true, now))
	disabled, err = c.SupportRecoveryDisabled(ctx)
	require.NoError(t, err)
	require.True(t, disabled)
	live, err := c.HasLiveRecoverySession(ctx, now)
	require.NoError(t, err)
	require.False(t, live)

	require.NoError(t, c.SetSupportRecoveryDisabled(ctx, false, now))
	disabled, err = c.SupportRecoveryDisabled(ctx)
	require.NoError(t, err)
	require.False(t, disabled)
}

func TestRecentRecoveryGrants(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()
	now := time.Now().Truncate(time.Second)

	old := recoveryExchange("grant-old", now.Add(-20*24*time.Hour), now.Add(-20*24*time.Hour))
	_, err := c.ExchangeRecoveryGrant(ctx, old)
	require.NoError(t, err)

	first := recoveryExchange("grant-first", now.Add(-2*time.Hour), now.Add(-2*time.Hour))
	_, err = c.ExchangeRecoveryGrant(ctx, first)
	require.NoError(t, err)

	second := recoveryExchange("grant-second", now.Add(-time.Hour), now.Add(-time.Hour))
	second.Subject = "other@example.com"
	second.Actor = "another-support@example.com"
	second.Reason = "Second attempt"
	_, err = c.ExchangeRecoveryGrant(ctx, second)
	require.NoError(t, err)

	records, err := c.RecentRecoveryGrants(ctx, now.Add(-14*24*time.Hour))
	require.NoError(t, err)
	require.Len(t, records, 2)
	require.Equal(t, "grant-second", records[0].ID)
	require.Equal(t, "other@example.com", records[0].Email)
	require.Equal(t, "another-support@example.com", records[0].Actor)
	require.Equal(t, "Second attempt", records[0].Reason)
	require.True(t, records[0].ExchangedAt.Equal(now.Add(-time.Hour)))
	require.Equal(t, "grant-first", records[1].ID)
	require.Equal(t, "contact@example.com", records[1].Email)
}

func TestDisablingSupportRecoveryIsAtomic(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()

	require.NoError(t, c.db.WithContext(ctx).Migrator().DropTable(new(gatewaytypes.RecoveryGrant)))
	require.Error(t, c.SetSupportRecoveryDisabled(ctx, true, time.Now()))

	disabled, err := c.SupportRecoveryDisabled(ctx)
	require.NoError(t, err)
	require.False(t, disabled)
}

func TestMalformedSupportRecoverySettingRefusesGrants(t *testing.T) {
	c := newIdentityUserLimitTestClient(t)
	ctx := t.Context()
	now := time.Now()

	_, err := c.SetProperty(ctx, supportRecoveryDisabledProperty, "garbage")
	require.NoError(t, err)
	_, err = c.SupportRecoveryDisabled(ctx)
	require.Error(t, err)
	_, err = c.ExchangeRecoveryGrant(ctx, recoveryExchange("grant-1", now, now))
	require.Error(t, err)
	require.Zero(t, countRecoveryTestUsers(t, c))
}
