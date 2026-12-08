package types

import "time"

// RecoveryGrant records the claims of an exchanged support recovery grant. The signed grant itself is never stored.
type RecoveryGrant struct {
	ID        uint      `json:"-" gorm:"primaryKey"`
	JTI       string    `json:"jti" gorm:"not null;uniqueIndex"`
	Audience  string    `json:"audience" gorm:"not null"`
	Subject   string    `json:"subject" gorm:"not null"`
	Actor     string    `json:"actor" gorm:"not null"`
	Reason    string    `json:"reason" gorm:"not null"`
	IssuedAt  time.Time `json:"issuedAt" gorm:"not null"`
	ExpiresAt time.Time `json:"expiresAt" gorm:"not null"`
	SourceIP  string    `json:"sourceIP" gorm:"not null"`
	CreatedAt time.Time `json:"createdAt"`
	// Encrypted reports whether Subject, Actor and Reason are ciphertext. Rows from before the column read as false.
	Encrypted bool `json:"-" gorm:"not null;default:false"`
}

// RecoverySession is the recovery session started by the most recently exchanged grant. There is at most one: its
// table holds a single row, which each exchange replaces. TokenHash is the hex SHA-256 digest of the session token the
// browser holds.
// RecoveryGrantID is the ID of the grant that started it, which holds the subject. It's a plain column, without a
// foreign key, since SQLite doesn't enforce them. Cleanup deletes a session whose grant is gone.
type RecoverySession struct {
	ID              uint      `json:"-" gorm:"primaryKey;autoIncrement:false"`
	TokenHash       string    `json:"-" gorm:"not null;uniqueIndex"`
	RecoveryGrantID uint      `json:"-" gorm:"not null"`
	ExpiresAt       time.Time `json:"expiresAt" gorm:"not null"`
}

