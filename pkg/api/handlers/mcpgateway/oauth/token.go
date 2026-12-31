package oauth

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authz"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/jwt/persistent"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/selectors"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/util/retry"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	tokenExpiration = 10 * time.Minute
	obotErrorSource = "Obot"
	obotErrorPrefix = obotErrorSource + ": "
)

func (h *handler) token(req api.Context) (err error) {
	if err := req.ParseForm(); err != nil {
		return types.NewErrBadRequest("failed to parse request body: %v", err)
	}

	if id := req.PathValue("mcp_id"); id != "" {
		if _, _, err := resolveOAuthConnection(req, id); err != nil {
			return newOAuthErrHTTP(http.StatusBadRequest, newOAuthError(ErrInvalidRequest, "mcp_id must identify a vMCP or vMCP instance", ""))
		}
	}

	var clientSecret string
	clientID := req.FormValue("client_id")
	if clientID == "" {
		creds := strings.TrimPrefix(req.Request.Header.Get("Authorization"), "Basic ")
		if creds != "" {
			c, err := base64.StdEncoding.DecodeString(creds)
			if err != nil {
				slog.Info("Denied OAuth token request due to invalid basic auth encoding")
				return newInvalidClientErr("invalid client credentials")
			}

			idx := bytes.LastIndex(c, []byte{':'})
			if idx == -1 {
				slog.Info("Denied OAuth token request due to malformed basic auth credentials")
				return newInvalidClientErr("invalid client credentials")
			}

			clientID, clientSecret = string(c[:idx]), string(c[idx+1:])
			if clientID == "" {
				return newInvalidClientErr("client_id is required")
			}

			clientID, err = url.QueryUnescape(clientID)
			if err != nil {
				return newOAuthErrHTTP(http.StatusBadRequest, newOAuthError(ErrInvalidClient, "client_id is invalid", ""))
			}
		}
	} else {
		clientSecret = req.FormValue("client_secret")
	}

	if clientID == "" && req.FormValue("client_assertion_type") == clientAssertionTypeJWTBearer {
		var err error
		clientID, err = clientIDFromClientAssertion(req.Form)
		if err != nil {
			return newInvalidClientErr(err.Error())
		}
	}

	if clientID == "" {
		slog.Info("Denied OAuth token request due to missing client credentials")
		return newInvalidClientErr("invalid client credentials")
	}

	client, err := h.resolveClient(req.Context(), req.Storage, clientID, true)
	if err != nil {
		if oauthErr, ok := errors.AsType[oauthError](err); ok {
			switch oauthErr.Code {
			case ErrInvalidClient:
				return newOAuthErrHTTP(http.StatusUnauthorized, oauthErr)
			case ErrTemporarilyUnavailable:
				return newOAuthErrHTTP(http.StatusServiceUnavailable, oauthErr)
			case ErrServerError:
				return newOAuthErrHTTP(http.StatusInternalServerError, oauthErr)
			default:
				return newOAuthErrHTTP(http.StatusBadRequest, oauthErr)
			}
		}
		return err
	}

	switch client.Spec.Manifest.TokenEndpointAuthMethod {
	case "client_secret_basic", "client_secret_post":
		if bcrypt.CompareHashAndPassword(client.Spec.ClientSecretHash, []byte(clientSecret)) != nil {
			slog.Info("Denied OAuth token request due to invalid client secret", "clientNamespace", client.Namespace, "clientName", client.Name)
			return newInvalidClientErr("invalid client credentials")
		}
	case "private_key_jwt":
		if err := h.validatePrivateKeyJWT(req.Context(), req.Form, client, clientID, req.PathValue("mcp_id")); err != nil {
			slog.Info("Denied OAuth token request due to invalid private_key_jwt client assertion", "clientNamespace", client.Namespace, "clientName", client.Name, "error", err)
			return newInvalidClientErr(err.Error())
		}
	}

	grantType := req.FormValue("grant_type")
	if !slices.Contains(h.oauthConfig.GrantTypesSupported, grantType) {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, fmt.Sprintf("grant_type must be one of %s, not %s", strings.Join(h.oauthConfig.GrantTypesSupported, ", "), grantType), ""))
	}

	if len(client.Spec.Manifest.GrantTypes) > 0 && !slices.Contains(client.Spec.Manifest.GrantTypes, grantType) || len(client.Spec.Manifest.GrantTypes) == 0 && grantType != "authorization_code" {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidClient, "client is not allowed to use authorization_code grant type", ""))
	}
	slog.Debug("Processing OAuth token request", "clientNamespace", client.Namespace, "clientName", client.Name, "grantType", grantType)

	switch grantType {
	case "authorization_code":
		return h.doAuthorizationCode(req, client, req.FormValue("code"), req.FormValue("code_verifier"))
	case "refresh_token":
		return h.doRefreshToken(req, client, req.FormValue("refresh_token"))
	default:
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, fmt.Sprintf("grant_type must be one of %s, not %s", strings.Join(h.oauthConfig.GrantTypesSupported, ", "), grantType), ""))
	}
}

func (h *handler) doAuthorizationCode(req api.Context, oauthClient v1.OAuthClient, code, codeVerifier string) error {
	if code == "" {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, "code is required", ""))
	}

	var oauthAuthRequestList v1.OAuthAuthRequestList
	if err := req.Storage.List(req.Context(), &oauthAuthRequestList, &kclient.ListOptions{
		FieldSelector: fields.SelectorFromSet(selectors.RemoveEmpty(map[string]string{
			"spec.hashedAuthCode": fmt.Sprintf("%x", sha256.Sum256([]byte(code))),
		})),
	}); err != nil {
		return err
	}

	if len(oauthAuthRequestList.Items) != 1 {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, "code is invalid", ""))
	}

	oauthAuthRequest := oauthAuthRequestList.Items[0]
	if oauthAuthRequest.Spec.ClientID != oauthClient.Name {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, "code is invalid", ""))
	}

	// Authorization codes are one-time use
	if err := req.Storage.Delete(req.Context(), &oauthAuthRequest); err != nil {
		// Don't return an error if we can't delete the auth request
		slog.Warn("failed to delete auth request", "error", err)
	}

	if oauthAuthRequest.Spec.CodeChallenge != "" {
		switch oauthAuthRequest.Spec.CodeChallengeMethod {
		case "S256":
			hashedCodeVerifier := sha256.Sum256([]byte(codeVerifier))
			if oauthAuthRequest.Spec.CodeChallenge != base64.RawURLEncoding.EncodeToString(hashedCodeVerifier[:]) {
				return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, "code_verifier is invalid", ""))
			}
		case "plain":
			if oauthAuthRequest.Spec.CodeChallenge != codeVerifier {
				return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, "code_verifier is invalid", ""))
			}
		default:
			return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, "code_challenge_method must be S256 or plain.", ""))
		}
	}

	userID := fmt.Sprintf("%d", oauthAuthRequest.Spec.UserID)
	user, err := req.GatewayClient.UserByID(req.Context(), userID)
	if err != nil {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, "invalid user", ""))
	}

	if user.Status() != types.UserStatusActive {
		// The user was disabled after approving the request.
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidGrant, "invalid user", ""))
	}

	if valid, err := validOAuthConnection(req, oauthAuthRequest.Spec.MCPID, oauthAuthRequest.Spec.Audience, oauthAuthRequest.Spec.Resource, userID); apierrors.IsNotFound(err) || !valid && err == nil {
		return newOAuthErrHTTP(http.StatusBadRequest, newOAuthError(ErrInvalidGrant, "invalid vMCP connection", ""))
	} else if err != nil {
		return err
	}

	// Access may have been revoked after the code was issued.
	userInfo, err := req.GatewayClient.UserInfoByID(req.Context(), oauthAuthRequest.Spec.UserID)
	if err != nil {
		return newOAuthError(ErrServerError, fmt.Sprintf("failed to retrieve user: %v", err), "")
	}
	allowed, err := authz.CheckMCPIDAccess(req.Context(), req.Storage, h.acrHelper, userInfo, oauthAuthRequest.Spec.MCPID)
	if apierrors.IsNotFound(err) || err == nil && !allowed {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidGrant, "invalid MCP server", ""))
	} else if err != nil {
		return newOAuthError(ErrServerError, fmt.Sprintf("failed to check access to MCP server: %v", err), "")
	}

	if err := requireUserTokenSubject(userID); err != nil {
		return err
	}

	now := time.Now()
	tknCtx := persistent.TokenContext{
		Audience:              oauthAuthRequest.Spec.Resource,
		OAuthScope:            oauthAuthRequest.Spec.Scope,
		OAuthClientID:         oauthAuthRequest.Spec.ClientID,
		IssuedAt:              persistent.NewTime(now),
		ExpiresAt:             persistent.NewTime(now.Add(tokenExpiration)),
		UserID:                userID,
		PrincipalKind:         string(types.PrincipalKindUser),
		UserName:              user.Username,
		UserEmail:             user.Email,
		Picture:               user.IconURL,
		UserGroups:            []string{types.GroupMCP, types.GroupAuthenticated},
		AuthProviderName:      oauthAuthRequest.Spec.AuthProviderName,
		AuthProviderNamespace: oauthAuthRequest.Spec.AuthProviderNamespace,
		AuthProviderUserID:    oauthAuthRequest.Spec.AuthProviderUserID,
		MCPID:                 oauthAuthRequest.Spec.MCPID,
	}

	if oauthAuthRequest.Spec.Audience != "" && oauthAuthRequest.Spec.MCPID != oauthAuthRequest.Spec.Audience {
		tknCtx.AuthorizedMCPIDs = []string{oauthAuthRequest.Spec.Audience}
	}

	_, tkn, err := h.tokenService.NewToken(req.Context(), tknCtx)
	if err != nil {
		return fmt.Errorf("failed to create auth token: %w", err)
	}

	refreshToken := strings.ToLower(rand.Text() + rand.Text())

	oauthToken := v1.OAuthToken{
		Namespace: oauthClient.Namespace,
		Name:      fmt.Sprintf("%x", sha256.Sum256([]byte(refreshToken))),
		Spec: v1.OAuthTokenSpec{
			ClientID:              oauthClient.Name,
			Resource:              oauthAuthRequest.Spec.Resource,
			UserID:                oauthAuthRequest.Spec.UserID,
			Scope:                 oauthAuthRequest.Spec.Scope,
			AuthProviderNamespace: oauthAuthRequest.Spec.AuthProviderNamespace,
			AuthProviderName:      oauthAuthRequest.Spec.AuthProviderName,
			AuthProviderUserID:    oauthAuthRequest.Spec.AuthProviderUserID,
			MCPID:                 oauthAuthRequest.Spec.MCPID,
			Audience:              oauthAuthRequest.Spec.Audience,
		},
	}

	if err = req.Create(&oauthToken); err != nil {
		return fmt.Errorf("failed to create oauth token: %w", err)
	}

	if err := revokeIfUserDenied(req, &oauthToken); err != nil {
		return err
	}

	// This authorization checked the connection's upstream authorization itself, so challenges
	// issued to the client before it would only make the new grant's refresh fail.
	if err := req.GatewayClient.DeletePendingMCPOAuthChallenges(req.Context(), userID, req.Namespace(), oauthAuthRequest.Spec.MCPID, oauthClient.Name, oauthAuthRequest.Spec.Resource); err != nil {
		slog.Warn("Failed to clear pending upstream authorization challenges", "client", oauthClient.Name, "mcpID", oauthAuthRequest.Spec.MCPID, "error", err)
	}

	slog.Info("Issued OAuth access and refresh token via authorization_code", "client", oauthClient.Name, "userID", oauthAuthRequest.Spec.UserID, "mcpID", oauthAuthRequest.Spec.MCPID)

	return req.Write(types.OAuthToken{
		AccessToken:  tkn,
		TokenType:    "bearer",
		ExpiresIn:    int(time.Until(tknCtx.ExpiresAt.Time).Milliseconds() / 1000),
		RefreshToken: refreshToken,
		Scope:        tknCtx.OAuthScope,
	})
}

// connectionNeedsAuthorization reports whether a token's vMCP connection waits on something only
// a new authorization collects from the user: an upstream authorization challenge issued to the
// token's OAuth client that is not yet claimed or met, or configuration the user has not supplied.
func connectionNeedsAuthorization(req api.Context, token v1.OAuthToken, userID string) (bool, error) {
	challenges, err := req.GatewayClient.PendingMCPOAuthChallenges(req.Context(), userID, req.Namespace(), token.Spec.MCPID, token.Spec.ClientID, token.Spec.Resource)
	if err != nil {
		return false, err
	}
	for _, challenge := range challenges {
		if unmet, err := challengeUnmet(req, challenge, userID); err != nil || unmet {
			return unmet, err
		}
	}

	vmcp, instance, err := vmcpconfig.ResolveConnectID(req.Context(), req.Storage, token.Spec.MCPID, userID)
	if err != nil || vmcp == nil {
		return false, err
	}
	if instance == nil {
		if instance, err = vmcpconfig.FindInstance(req.Context(), req.Storage, vmcp.Namespace, vmcp.Name, userID); err != nil || instance == nil {
			return false, err
		}
	}

	return len(instance.Status.MissingRequiredConfiguration) > 0, nil
}

// challengeUnmet reports whether any of a challenge's requirements still lacks the upstream
// authorization it asked for. A requirement is met once the user holds a different token for the
// component than when it was challenged, for example after authorizing it in another client.
func challengeUnmet(req api.Context, challenge gatewaytypes.MCPOAuthChallenge, userID string) (bool, error) {
	if len(challenge.Requirements) == 0 {
		return true, nil
	}
	for _, requirement := range challenge.Requirements {
		upstream, err := req.GatewayClient.GetMCPOAuthToken(req.Context(), userID, requirement.ConnectID, requirement.URL, requirement.TunnelName)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return true, nil
		} else if err != nil {
			return false, err
		}
		// The same token was rejected or lacked a scope when the challenge was issued.
		if upstream.AccessToken == "" || gateway.MCPOAuthTokenFingerprint(upstream.AccessToken) == requirement.TokenFingerprint {
			return true, nil
		}
	}
	return false, nil
}

// requireUserTokenSubject returns an error unless subject, the subject of an MCP OAuth access token about to be
// issued, is a user. MCP OAuth is interactive, and only users complete it: an agent authenticates with its own API
// key, so it is never issued an MCP OAuth token, even should a grant somehow name one. The token's PrincipalKind is
// set to user too, so that NewToken refuses any other subject as well.
func requireUserTokenSubject(subject string) error {
	if p, err := principal.Parse(subject); err != nil || p.Kind != types.PrincipalKindUser {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidGrant, "invalid user", ""))
	}
	return nil
}

// revokeIfUserDenied checks the owner again before delivering tokens. A disable
// event can finish scanning grants before an authorization-code exchange creates
// its grant, so issuance must also revoke a grant whose owner is now denied.
func revokeIfUserDenied(req api.Context, token *v1.OAuthToken) error {
	err := req.GatewayClient.CheckCredentialOwner(req.Context(), token.Spec.UserID)
	if err == nil {
		return nil
	}

	// A canceled or unavailable lookup is not a revocation decision.
	if _, denied := errors.AsType[*gateway.UserAccessDeniedError](err); !denied {
		return err
	}
	if deleteErr := req.Storage.Delete(req.Context(), token); deleteErr != nil && !apierrors.IsNotFound(deleteErr) {
		return errors.Join(err, fmt.Errorf("failed to revoke oauth token: %w", deleteErr))
	}
	return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidGrant, "invalid user", ""))
}

func (h *handler) doRefreshToken(req api.Context, oauthClient v1.OAuthClient, refreshToken string) error {
	// Revalidate the grant after conflicts; another replica may have rotated or revoked it.
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		return h.doRefreshTokenAttempt(req, oauthClient, refreshToken)
	})
}

func (h *handler) doRefreshTokenAttempt(req api.Context, oauthClient v1.OAuthClient, refreshToken string) error {
	if refreshToken == "" {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidRequest, "refresh_token is required", ""))
	}

	name, err := refreshTokenName(refreshToken)
	if err != nil {
		return err
	}

	var oauthToken v1.OAuthToken
	if err := req.Storage.Get(req.Context(), kclient.ObjectKey{
		Namespace: oauthClient.Namespace,
		Name:      name,
	}, &oauthToken); err != nil {
		if apierrors.IsNotFound(err) {
			return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidGrant, "refresh_token is invalid", ""))
		}

		return fmt.Errorf("failed to retrieve oauth token: %w", err)
	}

	if oauthToken.Spec.ClientID != oauthClient.Name || !validRefreshToken(&oauthToken, refreshToken) {
		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidGrant, "refresh_token is invalid", ""))
	}

	// Consume terminally invalid grants so they cannot become usable again if the referenced resource is recreated.
	invalidGrant := func(description string) error {
		if err := req.Storage.Delete(req.Context(), &oauthToken); apierrors.IsNotFound(err) {
			return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidGrant, "refresh_token is invalid", ""))
		} else if err != nil {
			return fmt.Errorf("failed to invalidate oauth token: %w", err)
		}

		return types.NewErrBadRequest("%v", newOAuthError(ErrInvalidGrant, description, ""))
	}

	user, err := req.GatewayClient.UserInfoByID(req.Context(), oauthToken.Spec.UserID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return invalidGrant("invalid user")
		}

		return newOAuthError(ErrServerError, fmt.Sprintf("failed to retrieve user: %v", err), "")
	}

	if status, _ := principal.UserStatus(user); status != types.UserStatusActive {
		// Consuming the refresh token keeps it revoked if the user is reactivated.
		return invalidGrant("invalid user")
	}

	if valid, err := validOAuthConnection(req, oauthToken.Spec.MCPID, oauthToken.Spec.Audience, oauthToken.Spec.Resource, user.GetUID()); apierrors.IsNotFound(err) || !valid && err == nil {
		return invalidGrant("invalid vMCP connection")
	} else if err != nil {
		return err
	}

	allowed, err := authz.CheckMCPIDAccess(req.Context(), req.Storage, h.acrHelper, user, oauthToken.Spec.MCPID)
	if apierrors.IsNotFound(err) {
		return invalidGrant("invalid MCP server")
	} else if err != nil {
		return newOAuthError(ErrServerError, fmt.Sprintf("failed to check access to MCP server: %v", err), "")
	}

	if !allowed {
		return invalidGrant("invalid MCP server")
	}

	// A client that refreshes instead of answering a component's authorization challenge, or a
	// connection's configuration request, would otherwise retry with a new token forever. Only a
	// new authorization asks the user for them, so the client must start one.
	if needed, err := connectionNeedsAuthorization(req, oauthToken, user.GetUID()); err != nil {
		return newOAuthError(ErrServerError, fmt.Sprintf("failed to check the vMCP connection: %v", err), "")
	} else if needed {
		return invalidGrant("the vMCP connection requires authorization or configuration; authorize again")
	}

	// For backwards compatibility, if the Audience field isn't set on the oauthToken, then set it from the Resource field.
	if oauthToken.Spec.Audience == "" {
		oauthToken.Spec.Audience, _ = strings.CutPrefix(oauthToken.Spec.Resource, h.baseURL+"/mcp-connect/")
	}

	// MCP OAuth tokens are only issued to users (see requireUserTokenSubject). A grant is only ever stored for a user,
	// so one that names anything else is consumed.
	if p, ok := principal.FromUserInfo(user); !ok || p.Kind != types.PrincipalKindUser {
		return invalidGrant("invalid user")
	}

	now := time.Now()
	tknCtx := persistent.TokenContext{
		OAuthScope:            oauthToken.Spec.Scope,
		OAuthClientID:         oauthToken.Spec.ClientID,
		Audience:              oauthToken.Spec.Resource,
		IssuedAt:              persistent.NewTime(now),
		ExpiresAt:             persistent.NewTime(now.Add(tokenExpiration)),
		UserID:                user.GetUID(),
		PrincipalKind:         string(types.PrincipalKindUser),
		UserName:              user.GetName(),
		UserEmail:             cmp.Or(user.GetExtra()["email"]...),
		UserGroups:            []string{types.GroupMCP, types.GroupAuthenticated},
		AuthProviderName:      oauthToken.Spec.AuthProviderName,
		AuthProviderNamespace: oauthToken.Spec.AuthProviderNamespace,
		AuthProviderUserID:    oauthToken.Spec.AuthProviderUserID,
		MCPID:                 oauthToken.Spec.MCPID,
	}

	if oauthToken.Spec.Audience != "" && oauthToken.Spec.MCPID != oauthToken.Spec.Audience {
		tknCtx.AuthorizedMCPIDs = []string{oauthToken.Spec.Audience}
	}

	// Mint the access token first so a signing or owner-check failure leaves the
	// current refresh token usable. Neither token is delivered until rotation succeeds.
	_, tkn, err := h.tokenService.NewToken(req.Context(), tknCtx)
	if err != nil {
		return fmt.Errorf("failed to create auth token: %w", err)
	}

	refreshToken, err = rotateRefreshToken(req, &oauthToken, refreshToken)
	if err != nil {
		return err
	}

	if err := revokeIfUserDenied(req, &oauthToken); err != nil {
		return err
	}

	slog.Info("Issued OAuth access and refresh token via refresh_token", "client", oauthClient.Name, "userID", oauthToken.Spec.UserID, "mcpID", oauthToken.Spec.MCPID)

	return req.Write(types.OAuthToken{
		AccessToken:  tkn,
		TokenType:    "bearer",
		ExpiresIn:    int(time.Until(tknCtx.ExpiresAt.Time).Milliseconds() / 1000),
		RefreshToken: refreshToken,
		Scope:        tknCtx.OAuthScope,
	})
}
