package recovery_test

import (
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/obot-platform/obot/pkg/recovery"
	"github.com/obot-platform/obot/pkg/recovery/recoverytest"
	"github.com/stretchr/testify/require"
)

const (
	testServerURL = "https://obot.example.com"
	testGrantID   = "AAECAwQFBgcICQoLDA0ODw"
)

func TestVerify(t *testing.T) {
	key := recoverytest.KeyFromSeed("signing key")
	other := recoverytest.KeyFromSeed("another key")
	keys, err := recovery.ParsePublicKeys([]string{recoverytest.EncodePublicKey(key.Public().(ed25519.PublicKey))})
	require.NoError(t, err)
	verifier := recovery.NewVerifier(keys, testServerURL+"/")
	kid, err := recovery.KeyID(key.Public().(ed25519.PublicKey))
	require.NoError(t, err)

	now := time.Unix(1_800_000_000, 0)
	valid := recovery.Claims{
		Subject:  "Contact@Example.com",
		ID:       testGrantID,
		Actor:    "support@example.com",
		Reason:   "Restore access",
		IssuedAt: now.Add(-time.Minute),
		Expiry:   now.Add(time.Hour),
	}
	with := func(change func(*recovery.Claims)) recovery.Claims {
		c := valid
		change(&c)
		return c
	}
	aud := recoverytest.Audience(testServerURL)

	tests := []struct {
		name    string
		token   string
		wantErr bool
	}{
		{
			name:  "valid",
			token: recoverytest.Mint(key, valid, aud),
		},
		{
			name:    "RSA signature",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.SignWithRSA()),
			wantErr: true,
		},
		{
			name:    "HMAC signature",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.SignWithHMAC([]byte("0123456789abcdef0123456789abcdef"))),
			wantErr: true,
		},
		{
			name:    "wrong typ",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.Type("JWT")),
			wantErr: true,
		},
		{
			name:    "missing kid",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.NoKeyID()),
			wantErr: true,
		},
		{
			name:    "unknown kid",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.KeyID("unknown")),
			wantErr: true,
		},
		{
			name:    "another key under a known kid",
			token:   recoverytest.Mint(other, valid, aud, recoverytest.KeyID(kid)),
			wantErr: true,
		},
		{
			name:    "wrong aud",
			token:   recoverytest.Mint(key, valid, recoverytest.Audience("https://other.example.com")),
			wantErr: true,
		},
		{
			name:  "aud with a trailing slash",
			token: recoverytest.Mint(key, valid, recoverytest.Audience(testServerURL+"/")),
		},
		{
			name:    "several aud values",
			token:   recoverytest.Mint(key, valid, recoverytest.Audience(testServerURL, "https://other.example.com")),
			wantErr: true,
		},
		{
			name:    "no aud",
			token:   recoverytest.Mint(key, valid),
			wantErr: true,
		},
		{
			name:    "sub is not an email",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.Subject = "not-an-email" }), aud),
			wantErr: true,
		},
		{
			name:    "sub with a display name",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.Subject = "Contact <contact@example.com>" }), aud),
			wantErr: true,
		},
		{
			name:    "short jti",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.ID = "AAECAwQFBgcICQoLDA0O" }), aud),
			wantErr: true,
		},
		{
			name:    "long jti",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.ID = strings.Repeat("A", 65) }), aud),
			wantErr: true,
		},
		{
			name:    "jti is not base64url",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.ID = "AAECAwQFBgcICQoLDA0ODw+/" }), aud),
			wantErr: true,
		},
		{
			name:    "iat 61 s ahead",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.IssuedAt = now.Add(61 * time.Second) }), aud),
			wantErr: true,
		},
		{
			name:  "iat 59 s ahead",
			token: recoverytest.Mint(key, with(func(c *recovery.Claims) { c.IssuedAt = now.Add(59 * time.Second) }), aud),
		},
		{
			name:    "nbf 61 s ahead",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.Claim("nbf", now.Add(61*time.Second).Unix())),
			wantErr: true,
		},
		{
			name:  "nbf 59 s ahead",
			token: recoverytest.Mint(key, valid, aud, recoverytest.Claim("nbf", now.Add(59*time.Second).Unix())),
		},
		{
			name:    "no iat",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.Claim("iat", nil)),
			wantErr: true,
		},
		{
			name:    "expired",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.Expiry = now }), aud),
			wantErr: true,
		},
		{
			name:    "no exp",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.Claim("exp", nil)),
			wantErr: true,
		},
		{
			name: "lifetime exactly 24 h",
			token: recoverytest.Mint(key, with(func(c *recovery.Claims) {
				c.IssuedAt = now.Add(-time.Hour)
				c.Expiry = now.Add(23 * time.Hour)
			}), aud),
		},
		{
			name: "lifetime 24 h and 1 s",
			token: recoverytest.Mint(key, with(func(c *recovery.Claims) {
				c.IssuedAt = now.Add(-time.Hour)
				c.Expiry = now.Add(23*time.Hour + time.Second)
			}), aud),
			wantErr: true,
		},
		{
			name:    "missing act",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.Actor = "" }), aud),
			wantErr: true,
		},
		{
			name:    "empty act",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.Claim("act", "")),
			wantErr: true,
		},
		{
			name:    "act of 257 characters",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.Actor = strings.Repeat("é", 257) }), aud),
			wantErr: true,
		},
		{
			name:  "act of 256 characters",
			token: recoverytest.Mint(key, with(func(c *recovery.Claims) { c.Actor = strings.Repeat("é", 256) }), aud),
		},
		{
			name:    "act is not a string",
			token:   recoverytest.Mint(key, valid, aud, recoverytest.Claim("act", map[string]string{"sub": "support"})),
			wantErr: true,
		},
		{
			name:    "missing reason",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.Reason = "" }), aud),
			wantErr: true,
		},
		{
			name:    "reason of 257 characters",
			token:   recoverytest.Mint(key, with(func(c *recovery.Claims) { c.Reason = strings.Repeat("r", 257) }), aud),
			wantErr: true,
		},
		{
			name:    "garbage",
			token:   "not.a.token",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := verifier.Verify(tt.token, now)
			if tt.wantErr {
				require.ErrorIs(t, err, recovery.ErrInvalidGrant)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "contact@example.com", got.Subject)
			require.Equal(t, testGrantID, got.ID)
		})
	}
}

func TestVerifyReturnsTheClaims(t *testing.T) {
	key := recoverytest.KeyFromSeed("signing key")
	keys, err := recovery.ParsePublicKeys([]string{recoverytest.EncodePublicKey(key.Public().(ed25519.PublicKey))})
	require.NoError(t, err)

	now := time.Unix(1_800_000_000, 0)
	got, err := recovery.NewVerifier(keys, testServerURL).Verify(recoverytest.Mint(key, recovery.Claims{
		Subject:  " Contact@Example.COM ",
		ID:       testGrantID,
		Actor:    "support@example.com",
		Reason:   "Restore access",
		IssuedAt: now,
		Expiry:   now.Add(time.Hour),
	}, recoverytest.Audience(testServerURL)), now)
	require.NoError(t, err)
	require.Equal(t, recovery.Claims{
		Subject:  "contact@example.com",
		ID:       testGrantID,
		Actor:    "support@example.com",
		Reason:   "Restore access",
		IssuedAt: now,
		Expiry:   now.Add(time.Hour),
	}, got)
}
