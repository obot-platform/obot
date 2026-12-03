package types

import (
	"time"
)

// RecoveryGrant stores only the session token's hash.
type RecoveryGrant struct {
	JTI              string    `gorm:"column:jti;primaryKey"`
	Actor            string    `gorm:"not null"`
	Reason           string    `gorm:"not null"`
	IssuedAt         time.Time `gorm:"index;not null"`
	ExpiresAt        time.Time `gorm:"not null"`
	UserID           uint      `gorm:"not null"`
	SourceIP         string
	ExchangedAt      time.Time  `gorm:"index;not null"`
	SessionHash      string     `gorm:"uniqueIndex;not null"`
	SessionExpiresAt time.Time  `gorm:"index;not null"`
	EndedAt          *time.Time `gorm:"index"`
}
