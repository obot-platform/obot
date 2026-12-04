package client

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/hash"
	"github.com/obot-platform/obot/pkg/system"
	"gorm.io/gorm"
)

const (
	RecoverySessionDuration = time.Hour

	supportRecoveryDisabledProperty = "support-recovery-disabled"
)

var (
	ErrRecoveryGrantRejected = errors.New("recovery grant rejected")
)

type ExchangeRequest struct {
	ID          string
	Subject     string
	Actor       string
	Reason      string
	IssuedAt    time.Time
	Expiry      time.Time
	SourceIP    string
	SessionHash string
	Now         time.Time
}

type RecoveryGrantRecord struct {
	ID          string
	Email       string
	Actor       string
	Reason      string
	ExchangedAt time.Time
}

// RecoveryIdentity prefixes the username so it can't collide with email usernames.
func RecoveryIdentity(email string) *types.Identity {
	return &types.Identity{
		AuthProviderName:     system.RecoveryAuthProviderName,
		ProviderUserID:       email,
		HashedProviderUserID: hash.String(email),
		ProviderUsername:     system.RecoveryAuthProviderName + ":" + email,
		Email:                email,
	}
}

func (c *Client) EnsureRecoveryUser(ctx context.Context, email string) (*types.User, error) {
	return c.EnsureIdentityWithRole(ctx, RecoveryIdentity(email), "", types2.RoleBasic, UserLimit{Unlimited: true})
}

// ExchangeRecoveryGrant holds a cross-replica lock so its checks can't race.
func (c *Client) ExchangeRecoveryGrant(ctx context.Context, req ExchangeRequest) (*types.RecoveryGrant, error) {
	var grant *types.RecoveryGrant
	err := c.withReplicaLock(ctx, recoveryAdvisoryLockID, func() error {
		disabled, err := c.SupportRecoveryDisabled(ctx)
		if err != nil {
			return err
		}
		if disabled {
			return fmt.Errorf("%w: support recovery is disabled", ErrRecoveryGrantRejected)
		}

		var latest []types.RecoveryGrant
		if err := c.db.WithContext(ctx).Order("issued_at DESC").Limit(1).Find(&latest).Error; err != nil {
			return fmt.Errorf("failed to read the latest recovery grant: %w", err)
		}
		if len(latest) > 0 && req.IssuedAt.Before(latest[0].IssuedAt) {
			return fmt.Errorf("%w: issued before the latest exchanged grant", ErrRecoveryGrantRejected)
		}

		var reused int64
		if err := c.db.WithContext(ctx).Model(new(types.RecoveryGrant)).Where("jti = ?", req.ID).Count(&reused).Error; err != nil {
			return fmt.Errorf("failed to look up the recovery grant: %w", err)
		}
		if reused > 0 {
			return fmt.Errorf("%w: already exchanged", ErrRecoveryGrantRejected)
		}

		user, err := c.EnsureRecoveryUser(ctx, req.Subject)
		if err != nil {
			return fmt.Errorf("failed to ensure the recovery user: %w", err)
		}

		now := req.Now.UTC()
		grant = &types.RecoveryGrant{
			JTI:              req.ID,
			Actor:            req.Actor,
			Reason:           req.Reason,
			IssuedAt:         req.IssuedAt.UTC(),
			ExpiresAt:        req.Expiry.UTC(),
			UserID:           user.ID,
			SourceIP:         req.SourceIP,
			ExchangedAt:      now,
			SessionHash:      req.SessionHash,
			SessionExpiresAt: now.Add(RecoverySessionDuration),
		}
		return c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := endRecoverySessions(tx, now).Error; err != nil {
				return fmt.Errorf("failed to end live recovery sessions: %w", err)
			}
			return tx.Create(grant).Error
		})
	})
	if err != nil {
		return nil, err
	}
	return grant, nil
}

func (c *Client) LiveRecoveryGrant(ctx context.Context, sessionHash string, now time.Time) (*types.RecoveryGrant, error) {
	var grants []types.RecoveryGrant
	if err := liveRecoveryGrants(c.db.WithContext(ctx), now).
		Where("session_hash = ?", sessionHash).
		Limit(1).
		Find(&grants).Error; err != nil {
		return nil, err
	}
	if len(grants) == 0 {
		return nil, nil
	}
	return &grants[0], nil
}

// EndRecoverySessions ends all live sessions when no jti is given.
func (c *Client) EndRecoverySessions(ctx context.Context, now time.Time, jti ...string) (int64, error) {
	db := c.db.WithContext(ctx)
	if len(jti) > 0 {
		db = db.Where("jti IN ?", jti)
	}
	result := endRecoverySessions(db, now)
	return result.RowsAffected, result.Error
}

func (c *Client) HasLiveRecoverySession(ctx context.Context, now time.Time) (bool, error) {
	var ids []string
	if err := liveRecoveryGrants(c.db.WithContext(ctx), now).Limit(1).Pluck("jti", &ids).Error; err != nil {
		return false, err
	}
	return len(ids) > 0, nil
}

func (c *Client) RecentRecoveryGrants(ctx context.Context, since time.Time) ([]RecoveryGrantRecord, error) {
	var grants []types.RecoveryGrant
	if err := c.db.WithContext(ctx).
		Where("exchanged_at >= ?", since.UTC()).
		Order("exchanged_at DESC").
		Find(&grants).Error; err != nil {
		return nil, err
	}

	userIDs := make([]uint, 0, len(grants))
	for _, grant := range grants {
		userIDs = append(userIDs, grant.UserID)
	}
	var users []types.User
	if len(userIDs) > 0 {
		if err := c.db.WithContext(ctx).Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			return nil, err
		}
	}
	emails := make(map[uint]string, len(users))
	for i := range users {
		if err := c.decryptUser(ctx, &users[i]); err != nil {
			return nil, fmt.Errorf("failed to decrypt user %d: %w", users[i].ID, err)
		}
		emails[users[i].ID] = users[i].Email
	}

	records := make([]RecoveryGrantRecord, 0, len(grants))
	for _, grant := range grants {
		records = append(records, RecoveryGrantRecord{
			ID:          grant.JTI,
			Email:       emails[grant.UserID],
			Actor:       grant.Actor,
			Reason:      grant.Reason,
			ExchangedAt: grant.ExchangedAt,
		})
	}
	return records, nil
}

func (c *Client) SupportRecoveryDisabled(ctx context.Context) (bool, error) {
	property, err := c.GetProperty(ctx, supportRecoveryDisabledProperty)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("failed to read the support recovery setting: %w", err)
	}
	disabled, err := strconv.ParseBool(property.Value)
	if err != nil {
		return false, fmt.Errorf("invalid support recovery setting %q: %w", property.Value, err)
	}
	return disabled, nil
}

// SetSupportRecoveryDisabled takes the exchange lock so no session opens after opt-out.
func (c *Client) SetSupportRecoveryDisabled(ctx context.Context, disabled bool, now time.Time) error {
	return c.withReplicaLock(ctx, recoveryAdvisoryLockID, func() error {
		if !disabled {
			return c.DeleteProperty(ctx, supportRecoveryDisabledProperty)
		}
		return c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if _, err := c.setProperty(ctx, tx, supportRecoveryDisabledProperty, strconv.FormatBool(true)); err != nil {
				return err
			}
			return endRecoverySessions(tx, now).Error
		})
	})
}

// Expiry is checked on read, so no sweep is needed.
func liveRecoveryGrants(db *gorm.DB, now time.Time) *gorm.DB {
	return db.Model(new(types.RecoveryGrant)).Where("ended_at IS NULL AND session_expires_at > ?", now.UTC())
}

func endRecoverySessions(db *gorm.DB, now time.Time) *gorm.DB {
	return liveRecoveryGrants(db, now).Update("ended_at", now.UTC())
}
