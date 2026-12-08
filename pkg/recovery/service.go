package recovery

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/hash"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/system"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
)

const (
	sessionDuration = time.Hour

	// usernamePrefix keeps a recovery user's username from matching the subject's own.
	usernamePrefix = system.RecoveryAuthProvider + ":"
)

type Config struct {
	RecoveryPublicKeys []string `usage:"Base64 DER (SPKI) public keys that verify support recovery grants. ML-DSA-44 and Ed25519 keys are supported"`
}

// Service runs support recovery sessions. It exchanges grants for sessions, ends them, and authenticates the requests
// that carry them.
type Service struct {
	gatewayClient *client.Client
	keys          jwt.VerificationKeySet
	serverURL     string
	secure        bool
}

// NewService returns a Service that verifies grants with keys, base64 DER (SPKI) public keys. serverURL is the audience
// grants must name, and decides whether the session cookie is secure.
// It returns nil when keys has none, which leaves support recovery off, and an error when any key is malformed.
func NewService(gatewayClient *client.Client, serverURL string, keys []string) (*Service, error) {
	parsed, err := parseKeys(keys)
	if err != nil {
		return nil, err
	}
	if len(parsed.Keys) == 0 {
		return nil, nil
	}

	return &Service{
		gatewayClient: gatewayClient,
		keys:          parsed,
		serverURL:     serverURL,
		secure:        strings.HasPrefix(serverURL, "https://"),
	}, nil
}

// Exchange redeems a grant for a new recovery session and returns the session's token and when it expires. The session
// replaces any other and lasts an hour. Only the hash of its token is stored.
// Every refused grant wraps ErrInvalidGrant, including one already exchanged and one older than the last exchanged.
func (s *Service) Exchange(ctx context.Context, grant, sourceIP string) (string, time.Time, error) {
	g, err := decodeGrant(s.keys, s.serverURL, sourceIP, grant)
	if err != nil {
		return "", time.Time{}, err
	}

	token, err := newSessionToken()
	if err != nil {
		return "", time.Time{}, fmt.Errorf("failed to generate recovery session token: %w", err)
	}
	expiresAt := time.Now().Add(sessionDuration)
	err = s.gatewayClient.RedeemRecoveryGrant(ctx, *g, hash.String(token), expiresAt)
	if errors.Is(err, client.ErrRecoveryGrantUsed) || errors.Is(err, client.ErrRecoveryGrantSuperseded) {
		return "", time.Time{}, fmt.Errorf("%w: %w", ErrInvalidGrant, err)
	} else if err != nil {
		return "", time.Time{}, err
	}

	return token, expiresAt, nil
}

// SignOut ends the recovery session token belongs to. A stale token ends nothing, so a newer session started elsewhere
// survives.
func (s *Service) SignOut(ctx context.Context, token string) error {
	return s.gatewayClient.DeleteRecoverySessionWithToken(ctx, hash.String(token))
}

// AuthenticateRequest authenticates a request that carries the cookie of the live recovery session as the user for the
// session's subject, creating that user on first use. It declines everything else, so the authenticators behind it
// handle the request.
// The principal has no groups. Its auth_provider_name marks it as a recovery session (principal.IsRecoverySession),
// which confines it to authz.RecoveryRoutes.
func (s *Service) AuthenticateRequest(req *http.Request) (*authenticator.Response, bool, error) {
	if strings.HasPrefix(req.URL.Path, "/api/oauth/redirect/") {
		// Leave the staged provider's callback to the identity it signs in. Verifying a switch needs it.
		return nil, false, nil
	}

	token := auth.RecoverySessionToken(req, s.secure)
	if token == "" {
		return nil, false, nil
	}

	grant, err := s.gatewayClient.GetRecoveryGrant(req.Context(), hash.String(token))
	if errors.Is(err, client.ErrRecoverySessionNotFound) {
		// Expired, signed out, or replaced by a newer exchange.
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}

	// Ensure the recovery user, as bootstrap does. It's Basic and doesn't count toward the user limit, and the switch
	// to another auth provider needs its ID.
	u, err := s.gatewayClient.EnsureIdentityWithRole(
		req.Context(),
		&types.Identity{
			AuthProviderName:      system.RecoveryAuthProvider,
			AuthProviderNamespace: system.DefaultNamespace,
			ProviderUserID:        grant.Subject,
			ProviderUsername:      usernamePrefix + grant.Subject,
			Email:                 grant.Subject,
		},
		req.Header.Get("X-Obot-User-Timezone"),
		types2.RoleBasic,
		client.UserLimit{Unlimited: true},
	)
	if err != nil {
		return nil, false, err
	}

	extra := map[string][]string{
		"auth_provider_name": {system.RecoveryAuthProvider},
	}
	// Admission refuses a principal without a status.
	principal.RecordPrincipal(extra, types2.PrincipalKindUser, u.Status())

	return &authenticator.Response{
		User: &user.DefaultInfo{
			Name:  u.Username,
			UID:   fmt.Sprintf("%d", u.ID),
			Extra: extra,
		},
	}, true, nil
}

// newSessionToken returns a random, URL-safe session token.
func newSessionToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
