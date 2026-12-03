package recoverytest_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/obot-platform/obot/pkg/recovery"
	"github.com/obot-platform/obot/pkg/recovery/recoverytest"
)

// ExampleMint prints a key setting and link for manual testing.
func ExampleMint() {
	const serverURL = "http://localhost:8080"

	key := recoverytest.KeyFromSeed("local recovery testing")
	fmt.Println("OBOT_SERVER_RECOVERY_PUBLIC_KEYS=" + recoverytest.EncodePublicKey(key.Public().(ed25519.PublicKey)))

	id := make([]byte, 16)
	_, _ = rand.Read(id)
	now := time.Now()
	grant := recoverytest.Mint(key, recovery.Claims{
		Subject:  "contact@example.com",
		ID:       base64.RawURLEncoding.EncodeToString(id),
		Actor:    "support@example.com",
		Reason:   "Local end-to-end test",
		IssuedAt: now,
		Expiry:   now.Add(time.Hour),
	}, recoverytest.Audience(serverURL))
	fmt.Println(serverURL + "/recover#" + grant)
}
