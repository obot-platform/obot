package recovery

import (
	"crypto"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/go-jose/go-jose/v4"
)

// ParsePublicKeys errors on a value with no keys rather than disabling recovery.
func ParsePublicKeys(entries []string) (map[string]ed25519.PublicKey, error) {
	keys := make(map[string]ed25519.PublicKey, len(entries))
	for i, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		der, err := base64.StdEncoding.DecodeString(entry)
		if err != nil {
			return nil, fmt.Errorf("recovery public key %d is not base64: %w", i+1, err)
		}
		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, fmt.Errorf("recovery public key %d is not a DER SubjectPublicKeyInfo: %w", i+1, err)
		}
		key, ok := parsed.(ed25519.PublicKey)
		if !ok {
			return nil, fmt.Errorf("recovery public key %d is a %T, not an Ed25519 key", i+1, parsed)
		}

		kid, err := KeyID(key)
		if err != nil {
			return nil, fmt.Errorf("recovery public key %d: %w", i+1, err)
		}
		keys[kid] = key
	}
	if len(entries) > 0 && len(keys) == 0 {
		return nil, errors.New("recovery public keys are set but contain no key")
	}
	return keys, nil
}

// KeyID is the RFC 7638 thumbprint grants put in kid.
func KeyID(key ed25519.PublicKey) (string, error) {
	thumbprint, err := (&jose.JSONWebKey{Key: key}).Thumbprint(crypto.SHA256)
	if err != nil {
		return "", fmt.Errorf("failed to compute the key's thumbprint: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(thumbprint), nil
}
