package recovery

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/gateway/types"
)

const (
	maxGrantLifetime = 24 * time.Hour
	// maxGrantSize leaves room for an ML-DSA-44 signature, which is about 3.2 KiB once encoded.
	maxGrantSize = 8 << 10
)

var (
	// ErrInvalidGrant refuses a support recovery grant. Every refusal wraps it.
	ErrInvalidGrant = errors.New("invalid recovery grant")
)

// grantClaims are a support recovery grant's claims. act names the operator who issued it (RFC 8693).
type grantClaims struct {
	jwt.RegisteredClaims
	Actor struct {
		Subject string `json:"sub"`
	} `json:"act"`
	Reason string `json:"reason"`
}

// decodeGrant verifies token, a grant signed by one of keys for audience and presented from sourceIP, and returns its
// claims. Every refusal wraps ErrInvalidGrant.
// A grant must be unexpired, issued in the past, live at most 24 hours, and name its jti, subject and operator.
// Its subject is normalized as sign-in normalizes emails, and sourceIP must be an IP address, with or without a port.
func decodeGrant(keys jwt.VerificationKeySet, audience, sourceIP, token string) (*types.RecoveryGrant, error) {
	if len(token) > maxGrantSize {
		return nil, fmt.Errorf("%w: grant is too large", ErrInvalidGrant)
	}

	ip, err := netip.ParseAddr(sourceIP)
	if err != nil {
		addrPort, portErr := netip.ParseAddrPort(sourceIP)
		if portErr != nil {
			return nil, fmt.Errorf("%w: invalid source IP: %w", ErrInvalidGrant, err)
		}
		ip = addrPort.Addr()
	}

	var claims grantClaims
	if _, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return keys, nil
	},
		jwt.WithValidMethods(grantAlgorithmNames()),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
	); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidGrant, err)
	}

	// Check what the parser doesn't. It accepts any aud list that includes ours, and an iat that's missing.
	subject := client.NormalizeEmail(claims.Subject)
	switch {
	case len(claims.Audience) != 1:
		return nil, fmt.Errorf("%w: grant must have exactly one aud", ErrInvalidGrant)
	case claims.IssuedAt == nil:
		return nil, fmt.Errorf("%w: grant has no iat", ErrInvalidGrant)
	case claims.ExpiresAt.Sub(claims.IssuedAt.Time) > maxGrantLifetime:
		return nil, fmt.Errorf("%w: grant lifetime exceeds 24 hours", ErrInvalidGrant)
	case claims.ID == "":
		return nil, fmt.Errorf("%w: grant has no jti", ErrInvalidGrant)
	case subject == "":
		return nil, fmt.Errorf("%w: grant has no sub", ErrInvalidGrant)
	case strings.TrimSpace(claims.Actor.Subject) == "":
		return nil, fmt.Errorf("%w: grant has no act", ErrInvalidGrant)
	}

	return &types.RecoveryGrant{
		JTI:       claims.ID,
		Audience:  claims.Audience[0],
		Subject:   subject,
		Actor:     claims.Actor.Subject,
		Reason:    claims.Reason,
		IssuedAt:  claims.IssuedAt.Time,
		ExpiresAt: claims.ExpiresAt.Time,
		SourceIP:  ip.String(),
	}, nil
}
