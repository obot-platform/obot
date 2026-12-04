package recoverytest

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/go-jose/go-jose/v4"
	"github.com/obot-platform/obot/pkg/recovery"
)

type Option func(*minter)

type minter struct {
	typ        string
	kid        *string
	audience   []string
	overrides  map[string]any
	signingKey jose.SigningKey
}

// KeyFromSeed gives a stable key across runs.
func KeyFromSeed(seed string) ed25519.PrivateKey {
	sum := sha256.Sum256([]byte(seed))
	return ed25519.NewKeyFromSeed(sum[:])
}

func NewKey(tb testing.TB) ed25519.PrivateKey {
	tb.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		tb.Fatalf("failed to generate an Ed25519 key: %v", err)
	}
	return key
}

func EncodePublicKey(key ed25519.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		panic(fmt.Sprintf("failed to encode an Ed25519 public key: %v", err))
	}
	return base64.StdEncoding.EncodeToString(der)
}

func Audience(audience ...string) Option {
	return func(m *minter) {
		m.audience = audience
	}
}

func Type(typ string) Option {
	return func(m *minter) {
		m.typ = typ
	}
}

func KeyID(kid string) Option {
	return func(m *minter) {
		m.kid = &kid
	}
}

func NoKeyID() Option {
	return KeyID("")
}

func SignWithRSA() Option {
	return func(m *minter) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(fmt.Sprintf("failed to generate an RSA key: %v", err))
		}
		m.signingKey = jose.SigningKey{Algorithm: jose.RS256, Key: key}
	}
}

func SignWithHMAC(secret []byte) Option {
	return func(m *minter) {
		m.signingKey = jose.SigningKey{Algorithm: jose.HS256, Key: secret}
	}
}

func Claim(name string, value any) Option {
	return func(m *minter) {
		m.overrides[name] = value
	}
}

// Mint signs a grant like the provisioner; options break it for tests.
func Mint(key ed25519.PrivateKey, claims recovery.Claims, opts ...Option) string {
	m := &minter{
		typ:        recovery.GrantType,
		overrides:  map[string]any{},
		signingKey: jose.SigningKey{Algorithm: jose.EdDSA, Key: key},
	}
	for _, opt := range opts {
		opt(m)
	}

	kid, err := recovery.KeyID(key.Public().(ed25519.PublicKey))
	if err != nil {
		panic(err)
	}
	if m.kid != nil {
		kid = *m.kid
	}

	payload := map[string]any{}
	setString(payload, "sub", claims.Subject)
	setString(payload, "jti", claims.ID)
	setString(payload, "act", claims.Actor)
	setString(payload, "reason", claims.Reason)
	if !claims.IssuedAt.IsZero() {
		payload["iat"] = claims.IssuedAt.Unix()
	}
	if !claims.Expiry.IsZero() {
		payload["exp"] = claims.Expiry.Unix()
	}
	switch len(m.audience) {
	case 0:
	case 1:
		payload["aud"] = m.audience[0]
	default:
		payload["aud"] = m.audience
	}
	for name, value := range m.overrides {
		if value == nil {
			delete(payload, name)
		} else {
			payload[name] = value
		}
	}

	signerOptions := (&jose.SignerOptions{}).WithType(jose.ContentType(m.typ))
	if kid != "" {
		signerOptions = signerOptions.WithHeader(jose.HeaderKey("kid"), kid)
	}
	signer, err := jose.NewSigner(m.signingKey, signerOptions)
	if err != nil {
		panic(fmt.Sprintf("failed to create a signer: %v", err))
	}
	body, err := json.Marshal(payload)
	if err != nil {
		panic(fmt.Sprintf("failed to encode the grant's claims: %v", err))
	}
	signed, err := signer.Sign(body)
	if err != nil {
		panic(fmt.Sprintf("failed to sign the grant: %v", err))
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		panic(fmt.Sprintf("failed to serialize the grant: %v", err))
	}
	return token
}

func setString(payload map[string]any, name, value string) {
	if value != "" {
		payload[name] = value
	}
}
