package recovery

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/obot-platform/obot/pkg/gateway/types"
)

const (
	testAudience = "https://obot.example.com"
	testSourceIP = "203.0.113.7"
)

func TestDecodeGrant(t *testing.T) {
	pub, priv := newTestKey(t)
	_, otherPriv := newTestKey(t)
	mldsa65Key, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatal(err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, otherEdPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	// Trust a key for every other alg too, so their grants are refused by alg rather than for want of a key.
	keys := jwt.VerificationKeySet{Keys: []jwt.VerificationKey{pub, mldsa65Key.PublicKey(), edPub, &ecKey.PublicKey}}

	now := time.Now().Truncate(time.Second)
	valid := func() jwt.MapClaims {
		return jwt.MapClaims{
			"jti":    "grant-1",
			"aud":    []string{testAudience},
			"sub":    "admin@example.com",
			"act":    map[string]any{"sub": "support@obot.ai"},
			"reason": "locked out",
			"iat":    now.Unix(),
			"exp":    now.Add(time.Hour).Unix(),
		}
	}
	with := func(edit func(jwt.MapClaims)) jwt.MapClaims {
		c := valid()
		edit(c)
		return c
	}

	tests := []struct {
		name     string
		token    string
		sourceIP string
		want     *types.RecoveryGrant
	}{
		{
			name:  "valid",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, valid()),
			want: &types.RecoveryGrant{
				JTI:       "grant-1",
				Audience:  testAudience,
				Subject:   "admin@example.com",
				Actor:     "support@obot.ai",
				Reason:    "locked out",
				IssuedAt:  now,
				ExpiresAt: now.Add(time.Hour),
				SourceIP:  testSourceIP,
			},
		},
		{
			name:     "source IP with a port",
			token:    sign(t, jwt.SigningMethodMLDSA44, priv, valid()),
			sourceIP: "[2001:db8::1]:51234",
			want: &types.RecoveryGrant{
				JTI:       "grant-1",
				Audience:  testAudience,
				Subject:   "admin@example.com",
				Actor:     "support@obot.ai",
				Reason:    "locked out",
				IssuedAt:  now,
				ExpiresAt: now.Add(time.Hour),
				SourceIP:  "2001:db8::1",
			},
		},
		{
			name:     "invalid source IP",
			token:    sign(t, jwt.SigningMethodMLDSA44, priv, valid()),
			sourceIP: "not-an-ip",
		},
		{
			name:     "empty source IP",
			token:    sign(t, jwt.SigningMethodMLDSA44, priv, valid()),
			sourceIP: " ",
		},
		{
			name:  "wrong key",
			token: sign(t, jwt.SigningMethodMLDSA44, otherPriv, valid()),
		},
		{
			name:  "ML-DSA-65 signed with a trusted key",
			token: sign(t, jwt.SigningMethodMLDSA65, mldsa65Key, valid()),
		},
		{
			name:  "EdDSA",
			token: sign(t, jwt.SigningMethodEdDSA, edPriv, valid()),
			want: &types.RecoveryGrant{
				JTI:       "grant-1",
				Audience:  testAudience,
				Subject:   "admin@example.com",
				Actor:     "support@obot.ai",
				Reason:    "locked out",
				IssuedAt:  now,
				ExpiresAt: now.Add(time.Hour),
				SourceIP:  testSourceIP,
			},
		},
		{
			name:  "EdDSA signed with an untrusted key",
			token: sign(t, jwt.SigningMethodEdDSA, otherEdPriv, valid()),
		},
		{
			name:  "ES256 signed with a trusted key",
			token: sign(t, jwt.SigningMethodES256, ecKey, valid()),
		},
		{
			name:  "HS256 signed with the key bytes",
			token: sign(t, jwt.SigningMethodHS256, pub.Bytes(), valid()),
		},
		{
			name:  "wrong aud",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { c["aud"] = []string{"https://other.example.com"} })),
		},
		{
			name:  "extra aud",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { c["aud"] = []string{testAudience, "https://other.example.com"} })),
		},
		{
			name:  "lifetime over 24h",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { c["exp"] = now.Add(maxGrantLifetime + time.Second).Unix() })),
		},
		{
			name:  "future iat",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { c["iat"] = now.Add(time.Minute).Unix() })),
		},
		{
			name:  "no jti",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { delete(c, "jti") })),
		},
		{
			name:  "no sub",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { delete(c, "sub") })),
		},
		{
			name:  "no act",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { delete(c, "act") })),
		},
		{
			name:  "act without sub",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { c["act"] = map[string]any{} })),
		},
		{
			name:  "act as a string",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { c["act"] = "support@obot.ai" })),
		},
		{
			name:  "over maxGrantSize",
			token: sign(t, jwt.SigningMethodMLDSA44, priv, with(func(c jwt.MapClaims) { c["reason"] = strings.Repeat("x", maxGrantSize) })),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeGrant(keys, testAudience, cmp.Or(tt.sourceIP, testSourceIP), tt.token)
			if tt.want == nil {
				if !errors.Is(err, ErrInvalidGrant) {
					t.Fatalf("decodeGrant() error = %v, want ErrInvalidGrant", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("decodeGrant() error = %v", err)
			}
			if *got != *tt.want {
				t.Fatalf("decodeGrant() = %+v, want %+v", *got, *tt.want)
			}
		})
	}
}

// TestDecodeGrantKeyRotation checks that every trusted key verifies grants at once, as a rotation from one key to
// another needs.
func TestDecodeGrantKeyRotation(t *testing.T) {
	type signer struct {
		name string
		priv *mldsa.PrivateKey
		pub  *mldsa.PublicKey
	}
	oldPub, oldPriv := newTestKey(t)
	newPub, newPriv := newTestKey(t)
	signers := []signer{
		{
			name: "old key",
			priv: oldPriv,
			pub:  oldPub,
		},
		{
			name: "new key",
			priv: newPriv,
			pub:  newPub,
		},
	}

	var encoded []string
	for _, s := range signers {
		encoded = append(encoded, encodeKey(t, s.pub))
	}
	keys, err := parseKeys(encoded)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for _, s := range signers {
		t.Run(s.name, func(t *testing.T) {
			token := sign(t, jwt.SigningMethodMLDSA44, s.priv, jwt.MapClaims{
				"jti": "grant-" + s.name,
				"aud": []string{testAudience},
				"sub": "admin@example.com",
				"act": map[string]any{"sub": "support@obot.ai"},
				"iat": now.Unix(),
				"exp": now.Add(time.Hour).Unix(),
			})
			if _, err := decodeGrant(keys, testAudience, testSourceIP, token); err != nil {
				t.Fatalf("decodeGrant() error = %v", err)
			}
		})
	}

	t.Run("untrusted key", func(t *testing.T) {
		_, other := newTestKey(t)
		token := sign(t, jwt.SigningMethodMLDSA44, other, jwt.MapClaims{
			"jti": "grant-untrusted",
			"aud": []string{testAudience},
			"sub": "admin@example.com",
			"act": map[string]any{"sub": "support@obot.ai"},
			"iat": now.Unix(),
			"exp": now.Add(time.Hour).Unix(),
		})
		if _, err := decodeGrant(keys, testAudience, testSourceIP, token); !errors.Is(err, ErrInvalidGrant) {
			t.Fatalf("decodeGrant() error = %v, want ErrInvalidGrant", err)
		}
	})
}

// TestParseKeys checks that blank entries are skipped, and malformed keys and keys other than ML-DSA-44 and Ed25519
// refused.
func TestParseKeys(t *testing.T) {
	pub, _ := newTestKey(t)
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := parseKeys([]string{" ", encodeKey(t, pub) + "\n", encodeKey(t, edPub)})
	if err != nil {
		t.Fatal(err)
	}
	if len(keys.Keys) != 2 {
		t.Fatalf("parseKeys() returned %d keys, want 2", len(keys.Keys))
	}

	if _, err := parseKeys([]string{"not base64"}); err == nil {
		t.Fatal("parseKeys() accepted invalid base64")
	}
	if _, err := parseKeys([]string{base64.StdEncoding.EncodeToString([]byte("not a key"))}); err == nil {
		t.Fatal("parseKeys() accepted an invalid key")
	}

	mldsa65Key, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseKeys([]string{encodeKey(t, mldsa65Key.PublicKey())}); err == nil {
		t.Fatal("parseKeys() accepted an ML-DSA-65 key")
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseKeys([]string{encodeKey(t, &ecKey.PublicKey)}); err == nil {
		t.Fatal("parseKeys() accepted a P-256 key")
	}
}

func encodeKey(t *testing.T, pub any) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func newTestKey(t *testing.T) (*mldsa.PublicKey, *mldsa.PrivateKey) {
	t.Helper()
	priv, err := mldsa.GenerateKey(mldsa.MLDSA44())
	if err != nil {
		t.Fatal(err)
	}
	return priv.PublicKey(), priv
}

func sign(t *testing.T, method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
	t.Helper()
	token, err := jwt.NewWithClaims(method, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return token
}
