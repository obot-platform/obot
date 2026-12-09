package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/system"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"k8s.io/apiserver/pkg/storage/value"
)

const (
	// recoverySessionID is the ID of the only row in the recovery session table.
	recoverySessionID uint = 1
	// recoveryCleanupInterval is how often expired support recovery data is deleted.
	recoveryCleanupInterval = time.Hour
)

var (
	// ErrRecoveryGrantUsed refuses a recovery grant that was already exchanged.
	ErrRecoveryGrantUsed = errors.New("recovery grant was already exchanged")
	// ErrRecoveryGrantSuperseded refuses a recovery grant older than one that was already exchanged.
	ErrRecoveryGrantSuperseded = errors.New("a newer recovery grant was already exchanged")
	// ErrRecoverySessionNotFound reports a recovery session that does not exist, or no longer does.
	ErrRecoverySessionNotFound = errors.New("recovery session not found")
	// ErrRecoveryGrantNotFound reports that no recovery grant was exchanged in the time asked about.
	ErrRecoveryGrantNotFound = errors.New("recovery grant not found")
)

// RedeemRecoveryGrant records grant, which the caller verified, as exchanged, and replaces the recovery session with
// one for the grant that expires at expiresAt. tokenHash is the hash of the new session's token.
// It refuses a grant that was already exchanged (ErrRecoveryGrantUsed) or that's older than one that was
// (ErrRecoveryGrantSuperseded), and changes nothing when it does.
// The grant's PII is encrypted at rest when encryption is configured.
func (c *Client) RedeemRecoveryGrant(ctx context.Context, grant types.RecoveryGrant, tokenHash string, expiresAt time.Time) error {
	// Encrypt before the transaction.
	if err := c.encryptRecoveryGrant(ctx, &grant); err != nil {
		return fmt.Errorf("failed to encrypt recovery grant %s: %w", grant.JTI, err)
	}

	return c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant.IssuedAt, grant.ExpiresAt, grant.CreatedAt = grant.IssuedAt.UTC(), grant.ExpiresAt.UTC(), time.Now().UTC()
		// Record the grant. Its jti is unique, so each grant is exchanged once.
		if err := tx.Create(&grant).Error; IsUniqueViolation(err) {
			return ErrRecoveryGrantUsed
		} else if err != nil {
			return fmt.Errorf("failed to record recovery grant %s: %w", grant.JTI, err)
		}

		// Replace the session. Writing its single row locks it until we commit, which the check below relies on.
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{"token_hash", "recovery_grant_id", "expires_at"}),
		}).Create(&types.RecoverySession{
			ID:              recoverySessionID,
			TokenHash:       tokenHash,
			RecoveryGrantID: grant.ID,
			ExpiresAt:       expiresAt.UTC(),
		}).Error; err != nil {
			return fmt.Errorf("failed to replace recovery session: %w", err)
		}

		// Refuse the grant if a newer one was exchanged. One issued at the same time is allowed.
		// Running after the session write is what makes this safe when exchanges overlap. A newer exchange still waiting
		// on that write replaces our session once we commit. One that got there first is visible here:
		//   - On PostgreSQL, the write waits for any exchange ahead of us, even when the row doesn't exist yet. At READ
		//     COMMITTED, this count then takes a fresh snapshot, so it sees that exchange's grant, and the rollback undoes
		//     our write. A stricter isolation level fails our write with a serialization error instead.
		//   - On SQLite, the grant insert above takes the database's write lock for the whole transaction, so exchanges
		//     don't overlap at all. One that can't get the lock fails.
		// Either way, an older grant never takes the session from a newer one. The PostgreSQL case is tested in
		// recovery_postgres_test.go.
		var newer int64
		if err := tx.Model(new(types.RecoveryGrant)).Where("issued_at > ?", grant.IssuedAt).Count(&newer).Error; err != nil {
			return fmt.Errorf("failed to read recovery grants: %w", err)
		}
		if newer > 0 {
			return ErrRecoveryGrantSuperseded
		}
		return nil
	})
}

// GetRecoveryGrant returns the grant, decrypted, that started the recovery session if tokenHash is the hash of the
// session's token and the session hasn't expired. Otherwise it returns ErrRecoverySessionNotFound.
// Expiry is checked against Go's clock rather than the database's, since SQLite has no now().
func (c *Client) GetRecoveryGrant(ctx context.Context, tokenHash string) (*types.RecoveryGrant, error) {
	grant := new(types.RecoveryGrant)
	if err := c.db.WithContext(ctx).
		Joins("JOIN recovery_sessions ON recovery_sessions.recovery_grant_id = recovery_grants.id").
		Where("recovery_sessions.id = ? AND recovery_sessions.token_hash = ? AND recovery_sessions.expires_at > ?", recoverySessionID, tokenHash, time.Now().UTC()).
		Take(grant).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRecoverySessionNotFound
	} else if err != nil {
		return nil, fmt.Errorf("failed to read recovery session: %w", err)
	}
	if err := c.decryptRecoveryGrant(ctx, grant); err != nil {
		return nil, fmt.Errorf("failed to decrypt recovery grant %s: %w", grant.JTI, err)
	}
	return grant, nil
}

// DeleteRecoverySessionWithToken ends the recovery session only if tokenHash is the hash of its token, so a stale token
// can't end a newer session.
func (c *Client) DeleteRecoverySessionWithToken(ctx context.Context, tokenHash string) error {
	if err := c.db.WithContext(ctx).Where("id = ? AND token_hash = ?", recoverySessionID, tokenHash).Delete(new(types.RecoverySession)).Error; err != nil {
		return fmt.Errorf("failed to end recovery session: %w", err)
	}
	return nil
}

// DeleteRecoverySession ends the recovery session, if there is one.
func (c *Client) DeleteRecoverySession(ctx context.Context) error {
	if err := c.db.WithContext(ctx).Where("id = ?", recoverySessionID).Delete(new(types.RecoverySession)).Error; err != nil {
		return fmt.Errorf("failed to end recovery session: %w", err)
	}
	return nil
}

// RecoveryUsers returns the users that a support recovery session signed in as, which have an obot-recovery identity.
// There's one per subject support ever recovered as, so it reads them all rather than the users a caller lists. It
// filters on the identity's plaintext provider columns only.
func (c *Client) RecoveryUsers(ctx context.Context) (map[uint]struct{}, error) {
	var ids []uint
	if err := c.db.WithContext(ctx).Model(new(types.Identity)).
		Where("auth_provider_namespace = ? AND auth_provider_name = ?", system.DefaultNamespace, system.RecoveryAuthProvider).
		Pluck("user_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("failed to list support recovery users: %w", err)
	}
	recovery := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		recovery[id] = struct{}{}
	}
	return recovery, nil
}

// LatestRecoveryGrant returns the latest exchanged recovery grant, decrypted: the one issued last. Otherwise it returns
// ErrRecoveryGrantNotFound.
// It orders by issued_at only, since the PII columns may be ciphertext.
func (c *Client) LatestRecoveryGrant(ctx context.Context) (*types.RecoveryGrant, error) {
	grant := new(types.RecoveryGrant)
	if err := c.db.WithContext(ctx).Order("issued_at DESC, id DESC").Take(grant).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRecoveryGrantNotFound
	} else if err != nil {
		return nil, fmt.Errorf("failed to read recovery grants: %w", err)
	}
	if err := c.decryptRecoveryGrant(ctx, grant); err != nil {
		return nil, fmt.Errorf("failed to decrypt recovery grant %s: %w", grant.JTI, err)
	}
	return grant, nil
}

// runRecoveryCleanup deletes support recovery data that's no longer needed now, and again every hour.
func (c *Client) runRecoveryCleanup(ctx context.Context) {
	ticker := time.NewTicker(recoveryCleanupInterval)
	defer ticker.Stop()
	for {
		if err := c.deleteExpiredRecoveryData(ctx, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("Failed to delete expired support recovery data", "error", err)
		}

		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

// deleteExpiredRecoveryData deletes the support recovery data that's no longer needed at now:
//   - expired grants, except those issued last. An expired grant can't be exchanged again, but the newer-grant check
//     and the notice read the latest.
//   - the session, if it expired or its grant is gone.
func (c *Client) deleteExpiredRecoveryData(ctx context.Context, now time.Time) error {
	now = now.UTC()
	db := c.db.WithContext(ctx)
	if err := db.Where("expires_at <= ? AND issued_at < (?)", now, db.Model(new(types.RecoveryGrant)).Select("MAX(issued_at)")).
		Delete(new(types.RecoveryGrant)).Error; err != nil {
		return fmt.Errorf("failed to delete expired recovery grants: %w", err)
	}
	if err := db.Where("expires_at <= ? OR NOT EXISTS (SELECT 1 FROM recovery_grants WHERE recovery_grants.id = recovery_sessions.recovery_grant_id)", now).
		Delete(new(types.RecoverySession)).Error; err != nil {
		return fmt.Errorf("failed to delete expired recovery sessions: %w", err)
	}
	return nil
}

// recoveryGrantDataCtx binds a grant's ciphertext to its jti.
func recoveryGrantDataCtx(grant *types.RecoveryGrant) value.Context {
	return value.DefaultContext(fmt.Sprintf("%s/recovery-grants/%s", userGroupResource.String(), grant.JTI))
}

// encryptRecoveryGrant encrypts the grant's PII in place with the users' transformer, as encryptSCIMUserBinding does.
// With encryption off, it leaves the grant as it is.
func (c *Client) encryptRecoveryGrant(ctx context.Context, grant *types.RecoveryGrant) error {
	if c.encryptionConfig == nil {
		return nil
	}
	transformer := c.encryptionConfig.Transformers[userGroupResource]
	if transformer == nil {
		return nil
	}

	dataCtx := recoveryGrantDataCtx(grant)
	for _, field := range []*string{&grant.Subject, &grant.Actor, &grant.Reason} {
		if err := encryptStringField(ctx, transformer, dataCtx, field); err != nil {
			return err
		}
	}
	grant.Encrypted = true
	return nil
}

// decryptRecoveryGrant decrypts the grant's PII in place, if it's encrypted. Like decryptStoredUser, it refuses an
// encrypted grant once encryption is off rather than pass ciphertext off as plaintext.
func (c *Client) decryptRecoveryGrant(ctx context.Context, grant *types.RecoveryGrant) error {
	if !grant.Encrypted {
		return nil
	}
	if c.encryptionConfig == nil || c.encryptionConfig.Transformers[userGroupResource] == nil {
		return errors.New("recovery grant is encrypted but encryption is not configured")
	}
	transformer := c.encryptionConfig.Transformers[userGroupResource]

	dataCtx := recoveryGrantDataCtx(grant)
	for _, field := range []*string{&grant.Subject, &grant.Actor, &grant.Reason} {
		if err := decryptStringField(ctx, transformer, dataCtx, field); err != nil {
			return err
		}
	}
	grant.Encrypted = false
	return nil
}
