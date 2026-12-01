package license

import (
	"crypto/ed25519"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"strings"
	"time"

	keygen "github.com/keygen-sh/keygen-go/v3"
)

const (
	licenseFileBeginArmor = "-----BEGIN LICENSE FILE-----"
	licenseFileEndArmor   = "-----END LICENSE FILE-----"
)

var (
	// Compiled in so configuration and the database can't change the key license files must be signed with.
	//go:embed keygen.pem
	licenseFilePublicKeyPEM []byte

	// Never include the file's contents in these: it embeds the license key.
	errNotALicenseFile    = &FileError{Message: "not a license file; it must include the BEGIN and END lines"}
	errLicenseFileInvalid = &FileError{Message: "the license file is damaged, encrypted, or wasn't issued for this Obot release; copy the whole file again, or contact Obot"}
	errLicenseFileProduct = &FileError{Message: "the license file isn't for Obot; contact Obot"}
)

// FileError refuses a license file with a message that's safe to show.
type FileError struct {
	Message string
}

// licenseFile holds a verified license file's claims. Expiry is the earlier of the license's and the file's.
type licenseFile struct {
	ID           string
	Expiry       *time.Time
	Entitlements map[keygen.EntitlementCode]struct{}
}

func (e *FileError) Error() string {
	return e.Message
}

// A malformed keygen.pem returns nil, refusing every license file; TestEmbeddedLicenseFilePublicKey catches that.
func productionLicenseFilePublicKey() ed25519.PublicKey {
	return parseLicenseFilePublicKey(licenseFilePublicKeyPEM)
}

func parseLicenseFilePublicKey(data []byte) ed25519.PublicKey {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil
	}
	publicKey, _ := key.(ed25519.PublicKey)
	return publicKey
}

// verifyLicenseFile checks a license file's signature and product offline. It doesn't check expiry; see expired.
func verifyLicenseFile(contents string, publicKey ed25519.PublicKey) (file licenseFile, err error) {
	contents = normalizeLicenseFile(contents)
	if !strings.HasPrefix(contents, licenseFileBeginArmor) {
		return licenseFile{}, errNotALicenseFile
	}

	// keygen-go panics on a file whose envelope is null or names no algorithm.
	defer func() {
		if recover() != nil {
			file, err = licenseFile{}, errLicenseFileInvalid
		}
	}()

	// Decode doesn't check the signature, so Verify first.
	keygenFile := &keygen.LicenseFile{Certificate: contents}
	if err := keygenFile.Verify(keygen.VerifyPublicKey(hex.EncodeToString(publicKey))); err != nil {
		return licenseFile{}, errLicenseFileInvalid
	}
	// Ignore Decode's clock errors, which still return the dataset; the provider checks expiry itself.
	dataset, _ := keygenFile.Decode()
	if dataset == nil {
		return licenseFile{}, errLicenseFileInvalid
	}
	if licenseFileProduct(contents) != keygenProduct {
		return licenseFile{}, errLicenseFileProduct
	}

	entitlements := make(map[keygen.EntitlementCode]struct{}, len(dataset.Entitlements))
	for _, entitlement := range dataset.Entitlements {
		if entitlement.Code != "" {
			entitlements[entitlement.Code] = struct{}{}
		}
	}

	expiry := dataset.License.Expiry
	if fileExpiry := dataset.Expiry; !fileExpiry.IsZero() && (expiry == nil || fileExpiry.Before(*expiry)) {
		expiry = &fileExpiry
	}

	return licenseFile{
		ID:           dataset.License.ID,
		Expiry:       expiry,
		Entitlements: entitlements,
	}, nil
}

// licenseFileProduct returns the product of a verified license file, which keygen-go doesn't expose.
func licenseFileProduct(contents string) string {
	body := strings.TrimSuffix(strings.TrimPrefix(contents, licenseFileBeginArmor), licenseFileEndArmor)
	var envelope struct {
		Enc string `json:"enc"`
	}
	if data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body)); err != nil || json.Unmarshal(data, &envelope) != nil {
		return ""
	}

	var dataset struct {
		Data struct {
			Relationships struct {
				Product struct {
					Data struct {
						ID string `json:"id"`
					} `json:"data"`
				} `json:"product"`
			} `json:"relationships"`
		} `json:"data"`
	}
	if data, err := base64.StdEncoding.DecodeString(envelope.Enc); err != nil || json.Unmarshal(data, &dataset) != nil {
		return ""
	}
	return dataset.Data.Relationships.Product.Data.ID
}

// normalizeLicenseFile trims whitespace and the UTF-8 BOM some editors add.
func normalizeLicenseFile(contents string) string {
	return strings.TrimSpace(strings.TrimPrefix(contents, "\ufeff"))
}

func isLicenseFile(value string) bool {
	return strings.HasPrefix(normalizeLicenseFile(value), licenseFileBeginArmor)
}

func (f licenseFile) expired(now time.Time) bool {
	return f.Expiry != nil && !now.Before(*f.Expiry)
}
