package recovery

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

var (
	// grantAlgorithms are the algorithms grants may be signed with. To accept another, add it here: parseKeys then
	// trusts its keys, and decodeGrant its grants.
	grantAlgorithms = []grantAlgorithm{
		{
			method: jwt.SigningMethodMLDSA44,
			verifies: func(key any) bool {
				pub, ok := key.(*mldsa.PublicKey)
				return ok && pub.Parameters() == mldsa.MLDSA44()
			},
		},
		{
			method: jwt.SigningMethodEdDSA,
			verifies: func(key any) bool {
				_, ok := key.(ed25519.PublicKey)
				return ok
			},
		},
	}
)

// grantAlgorithm is an algorithm that support recovery grants may be signed with.
type grantAlgorithm struct {
	method jwt.SigningMethod
	// verifies reports whether key is a public key that verifies grants signed with method.
	verifies func(key any) bool
}

// grantAlgorithmNames returns the alg names of grantAlgorithms.
func grantAlgorithmNames() []string {
	names := make([]string, 0, len(grantAlgorithms))
	for _, a := range grantAlgorithms {
		names = append(names, a.method.Alg())
	}
	return names
}

// parseKeys parses base64 DER (SPKI) public keys into the set that verifies support recovery grants. Blank entries are
// skipped, and keys for no algorithm in grantAlgorithms are refused.
func parseKeys(encoded []string) (jwt.VerificationKeySet, error) {
	var keys jwt.VerificationKeySet
	for i, e := range encoded {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}

		der, err := base64.StdEncoding.DecodeString(e)
		if err != nil {
			return jwt.VerificationKeySet{}, fmt.Errorf("recovery public key %d is not valid base64: %w", i, err)
		}
		key, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return jwt.VerificationKeySet{}, fmt.Errorf("recovery public key %d is not a valid public key: %w", i, err)
		}
		if !slices.ContainsFunc(grantAlgorithms, func(a grantAlgorithm) bool { return a.verifies(key) }) {
			return jwt.VerificationKeySet{}, fmt.Errorf("recovery public key %d is not a key for %s", i, strings.Join(grantAlgorithmNames(), " or "))
		}
		keys.Keys = append(keys.Keys, key)
	}
	return keys, nil
}
