package recovery

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/obot-platform/obot/pkg/gateway/client"
)

const (
	GrantType = "obot-recovery+jwt"

	maxIssuedAtSkew = 60 * time.Second
	maxLifetime     = 24 * time.Hour
	maxTextLength   = 256
	minIDBytes      = 16
	maxIDLength     = 64
)

var (
	ErrInvalidGrant = errors.New("invalid recovery grant")
)

type Claims struct {
	Subject  string
	ID       string
	Actor    string
	Reason   string
	IssuedAt time.Time
	Expiry   time.Time
}

type Verifier struct {
	keys     map[string]ed25519.PublicKey
	audience string
}

type grantClaims struct {
	Actor  *string `json:"act"`
	Reason *string `json:"reason"`
}

func NewVerifier(keys map[string]ed25519.PublicKey, serverURL string) *Verifier {
	return &Verifier{
		keys:     keys,
		audience: strings.TrimSuffix(serverURL, "/"),
	}
}

// Verify checks signature and claims; single use is checked at exchange.
func (v *Verifier) Verify(token string, now time.Time) (Claims, error) {
	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.EdDSA})
	if err != nil {
		return Claims{}, invalid("malformed or not EdDSA: %v", err)
	}
	if len(parsed.Headers) != 1 {
		return Claims{}, invalid("%d signatures", len(parsed.Headers))
	}
	header := parsed.Headers[0]
	if typ, _ := header.ExtraHeaders[jose.HeaderType].(string); typ != GrantType {
		return Claims{}, invalid("typ %q", typ)
	}
	// Only the key the header names is tried.
	key, ok := v.keys[header.KeyID]
	if !ok {
		return Claims{}, invalid("unknown kid %q", header.KeyID)
	}

	var (
		std   jwt.Claims
		extra grantClaims
	)
	if err := parsed.Claims(key, &std, &extra); err != nil {
		return Claims{}, invalid("signature or claims: %v", err)
	}

	if len(std.Audience) != 1 || strings.TrimSuffix(std.Audience[0], "/") != v.audience {
		return Claims{}, invalid("aud %q", []string(std.Audience))
	}

	email := client.NormalizeEmail(std.Subject)
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email {
		return Claims{}, invalid("sub is not an email address")
	}

	if len(std.ID) > maxIDLength {
		return Claims{}, invalid("jti longer than %d characters", maxIDLength)
	}
	if id, err := base64.RawURLEncoding.DecodeString(std.ID); err != nil || len(id) < minIDBytes {
		return Claims{}, invalid("jti is not base64url of at least %d bytes", minIDBytes)
	}

	if std.IssuedAt == nil {
		return Claims{}, invalid("no iat")
	}
	issuedAt := std.IssuedAt.Time()
	// Allow for clock skew.
	if issuedAt.After(now.Add(maxIssuedAtSkew)) {
		return Claims{}, invalid("iat %s is in the future", issuedAt.UTC().Format(time.RFC3339))
	}
	if std.NotBefore != nil && std.NotBefore.Time().After(now.Add(maxIssuedAtSkew)) {
		return Claims{}, invalid("nbf %s is in the future", std.NotBefore.Time().UTC().Format(time.RFC3339))
	}
	if std.Expiry == nil {
		return Claims{}, invalid("no exp")
	}
	expiry := std.Expiry.Time()
	if !expiry.After(now) {
		return Claims{}, invalid("expired at %s", expiry.UTC().Format(time.RFC3339))
	}
	if expiry.Sub(issuedAt) > maxLifetime {
		return Claims{}, invalid("lifetime %s exceeds %s", expiry.Sub(issuedAt), maxLifetime)
	}

	if err := checkText("act", extra.Actor); err != nil {
		return Claims{}, err
	}
	if err := checkText("reason", extra.Reason); err != nil {
		return Claims{}, err
	}

	return Claims{
		Subject:  email,
		ID:       std.ID,
		Actor:    *extra.Actor,
		Reason:   *extra.Reason,
		IssuedAt: issuedAt,
		Expiry:   expiry,
	}, nil
}

func checkText(name string, value *string) error {
	if value == nil {
		return invalid("no %s", name)
	}
	if n := utf8.RuneCountInString(*value); n < 1 || n > maxTextLength {
		return invalid("%s has %d characters", name, n)
	}
	return nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidGrant, fmt.Sprintf(format, args...))
}
