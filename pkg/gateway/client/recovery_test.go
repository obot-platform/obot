package client

import (
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/hash"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
)

// TestRecoveryPIIIsEncryptedAtRest checks that grants recorded before encryption was configured stay plaintext and
// still read, and that later ones store their PII as ciphertext while reads return plaintext.
func TestRecoveryPIIIsEncryptedAtRest(t *testing.T) {
	c := newTestClient(t)
	ctx := t.Context()

	redeem := func(jti, subject string) {
		t.Helper()
		require.NoError(t, c.RedeemRecoveryGrant(ctx, types.RecoveryGrant{
			JTI:       jti,
			Audience:  "https://obot.example.com",
			Subject:   subject,
			Actor:     "operator@example.com",
			Reason:    "TICKET-1",
			IssuedAt:  time.Now(),
			ExpiresAt: time.Now().Add(time.Hour),
			SourceIP:  "203.0.113.7",
		}, jti+"-token", time.Now().Add(time.Hour)))
	}
	readGrant := func(jti, subject string) {
		t.Helper()
		grant, err := c.GetRecoveryGrant(ctx, jti+"-token")
		require.NoError(t, err)
		require.Equal(t, jti, grant.JTI)
		require.Equal(t, subject, grant.Subject)
		require.Equal(t, "operator@example.com", grant.Actor)
		require.Equal(t, "TICKET-1", grant.Reason)
		require.False(t, grant.Encrypted)
	}
	stored := func(jti string) types.RecoveryGrant {
		t.Helper()
		var grant types.RecoveryGrant
		require.NoError(t, c.db.WithContext(ctx).Take(&grant, "jti = ?", jti).Error)
		return grant
	}
	requireCiphertext := func(plaintext, value string) {
		t.Helper()
		require.NotEqual(t, plaintext, value)
		_, err := base64.StdEncoding.DecodeString(value)
		require.NoError(t, err)
	}

	// Without encryption, every column is plaintext.
	redeem("plaintext", "before@example.com")
	grant := stored("plaintext")
	require.False(t, grant.Encrypted)
	require.Equal(t, "before@example.com", grant.Subject)
	require.Equal(t, "operator@example.com", grant.Actor)
	require.Equal(t, "TICKET-1", grant.Reason)

	// Turning encryption on leaves the existing plaintext grant readable.
	encryptResources(t, c, userGroupResource)
	readGrant("plaintext", "before@example.com")

	// Replace that session: the PII is now ciphertext, and the source IP isn't.
	redeem("encrypted", "after@example.com")
	grant = stored("encrypted")
	require.True(t, grant.Encrypted)
	requireCiphertext("after@example.com", grant.Subject)
	requireCiphertext("operator@example.com", grant.Actor)
	requireCiphertext("TICKET-1", grant.Reason)
	require.Equal(t, "203.0.113.7", grant.SourceIP)
	readGrant("encrypted", "after@example.com")
}

// TestRedeemRecoveryGrant checks that a grant is exchanged once, never after a newer one, and that only the latest
// exchange's unexpired session reads back its grant.
func TestRedeemRecoveryGrant(t *testing.T) {
	c := newTestClient(t)
	ctx := t.Context()
	issuedAt := time.Now().Add(-time.Minute)

	redeem := func(jti string, issuedAt, sessionExpiresAt time.Time) error {
		t.Helper()
		return c.RedeemRecoveryGrant(ctx, types.RecoveryGrant{
			JTI:       jti,
			Audience:  "https://obot.example.com",
			Subject:   jti + "@example.com",
			Actor:     "operator@example.com",
			IssuedAt:  issuedAt,
			ExpiresAt: issuedAt.Add(time.Hour),
		}, jti+"-token", sessionExpiresAt)
	}
	grantSubject := func(token string) (string, error) {
		t.Helper()
		grant, err := c.GetRecoveryGrant(ctx, token)
		if err != nil {
			return "", err
		}
		return grant.Subject, nil
	}

	_, err := grantSubject("missing-token")
	require.ErrorIs(t, err, ErrRecoverySessionNotFound)

	require.NoError(t, redeem("first", issuedAt, time.Now().Add(time.Hour)))
	subject, err := grantSubject("first-token")
	require.NoError(t, err)
	require.Equal(t, "first@example.com", subject)

	// The same jti again is refused, and the first session survives.
	require.ErrorIs(t, redeem("first", issuedAt, time.Now().Add(time.Hour)), ErrRecoveryGrantUsed)
	_, err = grantSubject("first-token")
	require.NoError(t, err)

	// An older grant is refused, and the first session survives.
	require.ErrorIs(t, redeem("older", issuedAt.Add(-time.Second), time.Now().Add(time.Hour)), ErrRecoveryGrantSuperseded)
	_, err = grantSubject("first-token")
	require.NoError(t, err)
	_, err = grantSubject("older-token")
	require.ErrorIs(t, err, ErrRecoverySessionNotFound)

	// A grant issued at the same time replaces the first session.
	require.NoError(t, redeem("same", issuedAt, time.Now().Add(time.Hour)))
	_, err = grantSubject("first-token")
	require.ErrorIs(t, err, ErrRecoverySessionNotFound)
	subject, err = grantSubject("same-token")
	require.NoError(t, err)
	require.Equal(t, "same@example.com", subject)

	// An expired session reads as missing.
	require.NoError(t, redeem("expired", issuedAt.Add(time.Second), time.Now().Add(-time.Second)))
	_, err = grantSubject("expired-token")
	require.ErrorIs(t, err, ErrRecoverySessionNotFound)

	// Sign-out with a stale token ends nothing; with the current one, it ends the session.
	require.NoError(t, redeem("current", issuedAt.Add(2*time.Second), time.Now().Add(time.Hour)))
	require.NoError(t, c.DeleteRecoverySessionWithToken(ctx, "same-token"))
	_, err = grantSubject("current-token")
	require.NoError(t, err)
	require.NoError(t, c.DeleteRecoverySessionWithToken(ctx, "current-token"))
	_, err = grantSubject("current-token")
	require.ErrorIs(t, err, ErrRecoverySessionNotFound)
}

// TestRecoveryUsers checks that only obot-recovery identities in the default namespace make their users recovery users.
func TestRecoveryUsers(t *testing.T) {
	c := newTestClient(t)
	ctx := t.Context()

	for _, identity := range []types.Identity{
		{UserID: 1, AuthProviderNamespace: system.DefaultNamespace, AuthProviderName: system.RecoveryAuthProvider},
		{UserID: 2, AuthProviderNamespace: system.DefaultNamespace, AuthProviderName: system.LocalAuthProvider},
		{UserID: 3, AuthProviderNamespace: "other", AuthProviderName: system.RecoveryAuthProvider},
	} {
		identity.HashedProviderUserID = hash.String(fmt.Sprint(identity.UserID))
		require.NoError(t, c.db.WithContext(ctx).Create(&identity).Error)
	}

	recovery, err := c.RecoveryUsers(ctx)
	require.NoError(t, err)
	require.Equal(t, map[uint]struct{}{1: {}}, recovery)
}

// TestLatestRecoveryGrant checks that the notice's read returns the grant issued last, with its PII decrypted.
func TestLatestRecoveryGrant(t *testing.T) {
	c := newTestClient(t)
	ctx := t.Context()
	encryptResources(t, c, userGroupResource)

	start := time.Now()
	_, err := c.LatestRecoveryGrant(ctx)
	require.ErrorIs(t, err, ErrRecoveryGrantNotFound)

	for i, jti := range []string{"older", "newer"} {
		// Issue each grant after the last, or the redeem refuses it as superseded.
		issuedAt := start.Add(time.Duration(i) * time.Minute)
		require.NoError(t, c.RedeemRecoveryGrant(ctx, types.RecoveryGrant{
			JTI:       jti,
			Audience:  "https://obot.example.com",
			Subject:   jti + "@example.com",
			Actor:     "operator@example.com",
			Reason:    "TICKET-" + jti,
			IssuedAt:  issuedAt,
			ExpiresAt: issuedAt.Add(time.Hour),
			SourceIP:  "203.0.113.7",
		}, jti+"-token", time.Now().Add(time.Hour)))
	}

	grant, err := c.LatestRecoveryGrant(ctx)
	require.NoError(t, err)
	require.Equal(t, "newer", grant.JTI)
	require.Equal(t, "newer@example.com", grant.Subject)
	require.Equal(t, "operator@example.com", grant.Actor)
	require.Equal(t, "TICKET-newer", grant.Reason)
	require.False(t, grant.Encrypted)
}

// TestDeleteExpiredRecoveryData checks that cleanup keeps the grants issued last and those that haven't expired, and
// deletes the session once it expires or loses its grant.
func TestDeleteExpiredRecoveryData(t *testing.T) {
	c := newTestClient(t)
	ctx := t.Context()
	now := time.Now()

	redeem := func(jti string, issuedAt, expiresAt, sessionExpiresAt time.Time) {
		t.Helper()
		require.NoError(t, c.RedeemRecoveryGrant(ctx, types.RecoveryGrant{
			JTI:       jti,
			Audience:  "https://obot.example.com",
			Subject:   "admin@example.com",
			Actor:     "operator@example.com",
			IssuedAt:  issuedAt,
			ExpiresAt: expiresAt,
			SourceIP:  "203.0.113.7",
		}, jti+"-token", sessionExpiresAt))
	}
	grants := func() []string {
		t.Helper()
		var jtis []string
		require.NoError(t, c.db.WithContext(ctx).Model(new(types.RecoveryGrant)).Order("issued_at").Pluck("jti", &jtis).Error)
		return jtis
	}
	sessions := func() int64 {
		t.Helper()
		var count int64
		require.NoError(t, c.db.WithContext(ctx).Model(new(types.RecoverySession)).Count(&count).Error)
		return count
	}

	redeem("expired", now.Add(-3*time.Hour), now.Add(-2*time.Hour), now.Add(time.Hour))
	redeem("live", now.Add(-2*time.Hour), now.Add(20*time.Hour), now.Add(time.Hour))
	redeem("expired-latest", now.Add(-time.Hour), now.Add(-30*time.Minute), now.Add(time.Hour))

	require.NoError(t, c.deleteExpiredRecoveryData(ctx, now))
	require.Equal(t, []string{"live", "expired-latest"}, grants())
	require.EqualValues(t, 1, sessions())

	// A session whose grant is gone is deleted.
	require.NoError(t, c.db.WithContext(ctx).Where("jti = ?", "expired-latest").Delete(new(types.RecoveryGrant)).Error)
	require.NoError(t, c.deleteExpiredRecoveryData(ctx, now))
	require.EqualValues(t, 0, sessions())

	// So is an expired session, while its grant, the latest, stays.
	redeem("newest", now, now.Add(time.Hour), now.Add(-time.Minute))
	require.NoError(t, c.deleteExpiredRecoveryData(ctx, now))
	require.EqualValues(t, 0, sessions())
	require.Equal(t, []string{"live", "newest"}, grants())
}
