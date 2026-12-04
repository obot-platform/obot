package recovery

import (
	"crypto/ed25519"
	"strings"
	"time"

	"github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/hash"
)

const (
	ExchangePath = "/api/recovery/exchange"
)

type Service struct {
	verifier      *Verifier
	gatewayClient *client.Client
	serverURL     string
	secureCookies bool
	now           func() time.Time
}

func New(keys map[string]ed25519.PublicKey, gatewayClient *client.Client, serverURL string) *Service {
	return &Service{
		verifier:      NewVerifier(keys, serverURL),
		gatewayClient: gatewayClient,
		serverURL:     serverURL,
		secureCookies: strings.HasPrefix(serverURL, "https://"),
		now:           time.Now,
	}
}

func SessionHash(token string) string {
	return hash.String(token)
}
