package oauth

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	gatewayclient "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/jwt/persistent"
	"github.com/obot-platform/obot/pkg/storage"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	sservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	gmailConnectID = "msi1gmail"
	gmailURL       = "https://gmail.example.com/mcp"
)

type consumeOAuthTokenAfterGetStorage struct {
	storage.Client
}

func (s *consumeOAuthTokenAfterGetStorage) Get(ctx context.Context, key kclient.ObjectKey, obj kclient.Object, opts ...kclient.GetOption) error {
	if err := s.Client.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	if _, ok := obj.(*v1.OAuthToken); ok {
		return s.Delete(ctx, obj)
	}
	return nil
}

func newOAuthTokenTestServices(t *testing.T, objects ...kclient.Object) (storage.Client, *gatewayclient.Client, *persistent.TokenService) {
	t.Helper()

	objects = append(objects, &v1.VMCP{
		Namespace: system.DefaultNamespace,
		Name:      system.VMCPPrefix + "test",
		Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
			Components: []types.VMCPComponent{{ID: "component"}},
			Profiles:   []types.VMCPProfile{{Subjects: []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}}, Permissions: types.VMCPProfilePermissions{AllowAllComponents: true}}},
		}},
	}, &v1.VMCPInstance{
		Name:      system.VMCPInstancePrefix + "test",
		Namespace: system.DefaultNamespace,
		Spec:      v1.VMCPInstanceSpec{UserID: "42", Manifest: types.VMCPInstanceManifest{VMCPID: system.VMCPPrefix + "test"}},
	})
	storage := clientfake.NewClientBuilder().
		WithScheme(scheme.Scheme).
		WithIndex(&v1.VMCP{}, "spec.legacySlug", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCP).Spec.LegacySlug} }).
		WithIndex(&v1.VMCPInstance{}, "spec.legacySlug", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.LegacySlug} }).
		WithIndex(&v1.VMCPInstance{}, "spec.userID", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.UserID} }).
		WithIndex(&v1.VMCPInstance{}, "spec.manifest.vmcpID", func(obj kclient.Object) []string { return []string{obj.(*v1.VMCPInstance).Spec.Manifest.VMCPID} }).
		WithIndex(&v1.OAuthAuthRequest{}, "spec.hashedAuthCode", func(obj kclient.Object) []string { return []string{obj.(*v1.OAuthAuthRequest).Spec.HashedAuthCode} }).
		WithObjects(objects...).
		Build()

	services, err := sservices.New(sservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())

	gatewayClient := gatewayclient.New(t.Context(), db, storage, nil, nil, time.Hour, 10, 90, 90, 90, true)
	t.Cleanup(func() { require.NoError(t, gatewayClient.Close()) })
	require.NoError(t, db.WithContext(t.Context()).Create(&gatewaytypes.User{
		ID:       42,
		Username: "alice",
		Email:    "alice@example.com",
		Role:     types.RoleBasic,
	}).Error)

	_, privateKey, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: system.JWKCredentialContext,
		Name:    system.JWKCredentialContext,
		Secrets: map[string]string{
			"JWK_KEY": base64.StdEncoding.EncodeToString(privateKey),
		},
	}))
	tokenService, err := persistent.NewTokenService("https://obot.example.com", gatewayClient)
	require.NoError(t, err)

	return storage, gatewayClient, tokenService
}

func TestDoAuthorizationCodeScopesTokenToAudience(t *testing.T) {
	const (
		baseURL    = "https://obot.example.com"
		clientName = "oauth-client"
		mcpID      = system.VMCPPrefix + "test"
		code       = "authorization-code"
	)

	tests := []struct {
		name           string
		audience       string
		wantAuthorized persistent.StringSlice
	}{
		{
			name:           "distinct audience",
			audience:       system.VMCPInstancePrefix + "test",
			wantAuthorized: persistent.StringSlice{system.VMCPInstancePrefix + "test"},
		},
		{
			name: "empty audience",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			authRequest := &v1.OAuthAuthRequest{
				Namespace: system.DefaultNamespace,
				Name:      "oauth-request",
				Spec: v1.OAuthAuthRequestSpec{
					ClientID:       clientName,
					Resource:       baseURL + "/mcp-connect/" + mcpID,
					Scope:          "profile email",
					HashedAuthCode: fmt.Sprintf("%x", sha256.Sum256([]byte(code))),
					UserID:         42,
					MCPID:          mcpID,
					Audience:       tt.audience,
				},
			}
			storage, gatewayClient, tokenService := newOAuthTokenTestServices(t, authRequest)
			recorder := httptest.NewRecorder()
			h := &handler{tokenService: tokenService}
			err := h.doAuthorizationCode(api.Context{
				ResponseWriter: recorder,
				Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
				Storage:        storage,
				GatewayClient:  gatewayClient,
			}, v1.OAuthClient{Namespace: system.DefaultNamespace, Name: clientName}, code, "")
			require.NoError(t, err)

			var response types.OAuthToken
			require.NoError(t, json.NewDecoder(recorder.Body).Decode(&response))
			claims, err := tokenService.DecodeToken(t.Context(), response.AccessToken)
			require.NoError(t, err)
			assert.Equal(t, mcpID, claims.MCPID)
			assert.Equal(t, tt.wantAuthorized, claims.AuthorizedMCPIDs)

			var refreshToken v1.OAuthToken
			require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{
				Namespace: system.DefaultNamespace,
				Name:      fmt.Sprintf("%x", sha256.Sum256([]byte(response.RefreshToken))),
			}, &refreshToken))
			assert.Equal(t, tt.audience, refreshToken.Spec.Audience)
		})
	}
}

func TestDoRefreshTokenRotatesTokenAndPreservesScope(t *testing.T) {
	const (
		baseURL      = "https://obot.example.com"
		clientName   = "oauth-client"
		mcpID        = system.VMCPPrefix + "test"
		audience     = system.VMCPInstancePrefix + "test"
		refreshToken = "old-refresh-token"
	)

	tokenName := fmt.Sprintf("%x", sha256.Sum256([]byte(refreshToken)))
	storageToken := &v1.OAuthToken{
		Namespace: system.DefaultNamespace,
		Name:      tokenName,
		Spec: v1.OAuthTokenSpec{
			ClientID: clientName,
			Resource: baseURL + "/mcp-connect/" + audience,
			Scope:    "profile email",
			UserID:   42,
			MCPID:    mcpID,
			Audience: audience,
		},
	}
	storage, gatewayClient, tokenService := newOAuthTokenTestServices(t, storageToken)
	recorder := httptest.NewRecorder()
	req := api.Context{
		ResponseWriter: recorder,
		Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
		Storage:        storage,
		GatewayClient:  gatewayClient,
	}
	oauthClient := v1.OAuthClient{
		Namespace: system.DefaultNamespace,
		Name:      clientName,
	}
	h := &handler{baseURL: baseURL, tokenService: tokenService}
	err := h.doRefreshToken(req, oauthClient, refreshToken)
	require.NoError(t, err)

	var response types.OAuthToken
	require.NoError(t, json.NewDecoder(recorder.Body).Decode(&response))
	require.NotEmpty(t, response.RefreshToken)
	claims, err := tokenService.DecodeToken(t.Context(), response.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, mcpID, claims.MCPID)
	assert.Equal(t, persistent.StringSlice{audience}, claims.AuthorizedMCPIDs)

	var refreshed v1.OAuthToken
	refreshedName := tokenName
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: refreshedName}, &refreshed))
	assert.Equal(t, "profile email", refreshed.Spec.Scope)
	assert.Equal(t, audience, refreshed.Spec.Audience)

	emptyAudienceRefreshToken := "empty-audience-refresh-token"
	require.NoError(t, storage.Create(t.Context(), &v1.OAuthToken{
		Namespace: system.DefaultNamespace,
		Name:      fmt.Sprintf("%x", sha256.Sum256([]byte(emptyAudienceRefreshToken))),
		Spec: v1.OAuthTokenSpec{
			ClientID: clientName,
			Resource: baseURL + "/mcp-connect/" + audience,
			UserID:   42,
			MCPID:    mcpID,
		},
	}))
	emptyAudienceRecorder := httptest.NewRecorder()
	err = h.doRefreshToken(api.Context{
		ResponseWriter: emptyAudienceRecorder,
		Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
		Storage:        storage,
		GatewayClient:  gatewayClient,
	}, oauthClient, emptyAudienceRefreshToken)
	require.NoError(t, err)
	require.NoError(t, json.NewDecoder(emptyAudienceRecorder.Body).Decode(&response))
	claims, err = tokenService.DecodeToken(t.Context(), response.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, persistent.StringSlice{audience}, claims.AuthorizedMCPIDs)

	var legacyRefreshed v1.OAuthToken
	legacyRefreshedName := fmt.Sprintf("%x", sha256.Sum256([]byte(emptyAudienceRefreshToken)))
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: legacyRefreshedName}, &legacyRefreshed))
	assert.Equal(t, audience, legacyRefreshed.Spec.Audience)

	// A retry of the legacy token recovers the same successor without extending its deadline.
	retryRecorder := httptest.NewRecorder()
	err = h.doRefreshToken(api.Context{
		ResponseWriter: retryRecorder,
		Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
		Storage:        storage,
		GatewayClient:  gatewayClient,
	}, oauthClient, refreshToken)
	require.NoError(t, err)
	require.NoError(t, json.NewDecoder(retryRecorder.Body).Decode(&response))
	assert.Equal(t, refreshed.Spec.CurrentTokenHash, refreshTokenHash(response.RefreshToken))

	refreshed.Spec.PreviousValidUntil.Time = time.Now().Add(-time.Second)
	require.NoError(t, storage.Update(t.Context(), &refreshed))

	err = h.doRefreshToken(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
		Storage:        storage,
	}, oauthClient, refreshToken)
	require.Error(t, err)

	var errHTTP *types.ErrHTTP
	require.ErrorAs(t, err, &errHTTP)
	assert.Equal(t, http.StatusBadRequest, errHTTP.Code)

	var oauthErr oauthError
	require.NoError(t, json.Unmarshal([]byte(errHTTP.Message), &oauthErr))
	assert.Equal(t, "invalid_grant", string(oauthErr.Code))
	assert.Equal(t, "Obot: refresh_token is invalid", oauthErr.Description)

	staleRefreshToken := "deleted-server-refresh-token"
	require.NoError(t, storage.Create(t.Context(), &v1.OAuthToken{
		Namespace: system.DefaultNamespace,
		Name:      fmt.Sprintf("%x", sha256.Sum256([]byte(staleRefreshToken))),
		Spec: v1.OAuthTokenSpec{
			ClientID: clientName,
			Resource: baseURL,
			UserID:   42,
			MCPID:    system.MCPServerPrefix + "deleted",
		},
	}))

	err = h.doRefreshToken(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
		Storage:        storage,
		GatewayClient:  gatewayClient,
	}, oauthClient, staleRefreshToken)
	require.Error(t, err)
	require.ErrorAs(t, err, &errHTTP)
	require.NoError(t, json.Unmarshal([]byte(errHTTP.Message), &oauthErr))
	assert.Equal(t, "invalid_grant", string(oauthErr.Code))
	assert.Equal(t, "Obot: invalid vMCP connection", oauthErr.Description)
	err = storage.Get(t.Context(), kclient.ObjectKey{
		Namespace: system.DefaultNamespace,
		Name:      fmt.Sprintf("%x", sha256.Sum256([]byte(staleRefreshToken))),
	}, &v1.OAuthToken{})
	require.True(t, apierrors.IsNotFound(err), "expected NotFound after consuming stale refresh token, got %v", err)

	racedRefreshToken := "concurrently-consumed-refresh-token"
	require.NoError(t, storage.Create(t.Context(), &v1.OAuthToken{
		Namespace: system.DefaultNamespace,
		Name:      fmt.Sprintf("%x", sha256.Sum256([]byte(racedRefreshToken))),
		Spec: v1.OAuthTokenSpec{
			ClientID: clientName,
			Resource: baseURL,
			UserID:   42,
			MCPID:    system.MCPServerPrefix + "deleted",
		},
	}))

	err = h.doRefreshToken(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
		Storage:        &consumeOAuthTokenAfterGetStorage{Client: storage},
		GatewayClient:  gatewayClient,
	}, oauthClient, racedRefreshToken)
	require.Error(t, err)
	require.ErrorAs(t, err, &errHTTP)
	require.NoError(t, json.Unmarshal([]byte(errHTTP.Message), &oauthErr))
	assert.Equal(t, "invalid_grant", string(oauthErr.Code))
	assert.Equal(t, "Obot: refresh_token is invalid", oauthErr.Description)
}

func TestOpaqueScopesEchoAndRefreshWithoutChallengeRecords(t *testing.T) {
	const code = "captured-code"
	const scopes = "profile obot:upstream:deleted obot:upstream:unknown"
	authRequest := &v1.OAuthAuthRequest{
		Name:      "oauth-captured",
		Namespace: system.DefaultNamespace,
		Spec: v1.OAuthAuthRequestSpec{
			ClientID:       "client",
			Resource:       "https://obot.example.com/mcp-connect/" + system.VMCPPrefix + "test",
			MCPID:          system.VMCPPrefix + "test",
			Scope:          scopes,
			UserID:         42,
			HashedAuthCode: fmt.Sprintf("%x", sha256.Sum256([]byte(code))),
		},
	}
	storage, gateway, tokens := newOAuthTokenTestServices(t, authRequest)
	h := &handler{
		baseURL:      "https://obot.example.com",
		tokenService: tokens,
	}
	recorder := httptest.NewRecorder()
	req := api.Context{
		Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
		ResponseWriter: recorder,
		Storage:        storage,
		GatewayClient:  gateway,
	}
	client := v1.OAuthClient{
		Name:      "client",
		Namespace: system.DefaultNamespace,
	}
	require.NoError(t, h.doAuthorizationCode(req, client, code, ""))

	var response types.OAuthToken
	require.NoError(t, json.NewDecoder(recorder.Body).Decode(&response))
	require.Equal(t, scopes, response.Scope)

	claims, err := tokens.DecodeToken(t.Context(), response.AccessToken)
	require.NoError(t, err)
	require.Equal(t, "client", claims.OAuthClientID)
	require.Equal(t, scopes, claims.OAuthScope)

	recorder = httptest.NewRecorder()
	req.ResponseWriter = recorder
	require.NoError(t, h.doRefreshToken(req, client, response.RefreshToken))
	require.NoError(t, json.NewDecoder(recorder.Body).Decode(&response))
	require.Equal(t, scopes, response.Scope)

	claims, err = tokens.DecodeToken(t.Context(), response.AccessToken)
	require.NoError(t, err)
	require.Equal(t, "client", claims.OAuthClientID)
	require.Equal(t, scopes, claims.OAuthScope)
}

// A client that refreshes instead of answering an upstream authorization challenge, or a
// configuration request, would retry with a new token forever. Refusing the refresh makes it
// start a new authorization, which asks the user for what the connection still needs.
func TestDoRefreshTokenRequiresNewAuthorizationForPendingConnectionSetup(t *testing.T) {
	const (
		baseURL      = "https://obot.example.com"
		clientName   = "oauth-client"
		mcpID        = system.VMCPPrefix + "test"
		resource     = baseURL + "/mcp-connect/" + mcpID
		refreshToken = "refresh-token"
	)

	for _, tt := range []struct {
		name        string
		prepare     func(t *testing.T, storage storage.Client, gateway *gatewayclient.Client)
		wantRefusal bool
	}{
		{
			name:    "nothing pending",
			prepare: func(*testing.T, storage.Client, *gatewayclient.Client) {},
		},
		{
			name: "component authorization pending for this client",
			prepare: func(t *testing.T, _ storage.Client, gateway *gatewayclient.Client) {
				t.Helper()
				require.NoError(t, gateway.CreateMCPOAuthChallenge(t.Context(), &gatewaytypes.MCPOAuthChallenge{
					UserID: "42", Namespace: system.DefaultNamespace, MCPID: mcpID, ClientID: clientName, Resource: resource,
				}))
			},
			wantRefusal: true,
		},
		{
			name: "component authorization pending for another client",
			prepare: func(t *testing.T, _ storage.Client, gateway *gatewayclient.Client) {
				t.Helper()
				require.NoError(t, gateway.CreateMCPOAuthChallenge(t.Context(), &gatewaytypes.MCPOAuthChallenge{
					UserID: "42", Namespace: system.DefaultNamespace, MCPID: mcpID, ClientID: "other-client", Resource: resource,
				}))
			},
		},
		{
			name: "component authorization already under way",
			prepare: func(t *testing.T, _ storage.Client, gateway *gatewayclient.Client) {
				t.Helper()
				batch := &gatewaytypes.MCPOAuthChallenge{
					UserID: "42", Namespace: system.DefaultNamespace, MCPID: mcpID, ClientID: clientName, Resource: resource,
				}
				require.NoError(t, gateway.CreateMCPOAuthChallenge(t.Context(), batch))
				_, err := gateway.ClaimMCPOAuthChallenge(t.Context(), batch.ID, "42", system.DefaultNamespace, mcpID, clientName, resource, "oauth-request")
				require.NoError(t, err)
			},
		},
		{
			name: "component still unauthorized",
			prepare: func(t *testing.T, _ storage.Client, gateway *gatewayclient.Client) {
				t.Helper()
				createGmailChallenge(t, gateway, "")
			},
			wantRefusal: true,
		},
		{
			name: "component token unchanged since the challenge",
			prepare: func(t *testing.T, _ storage.Client, gateway *gatewayclient.Client) {
				t.Helper()
				storeGmailToken(t, gateway, "rejected-token")
				createGmailChallenge(t, gateway, gatewayclient.MCPOAuthTokenFingerprint("rejected-token"))
			},
			wantRefusal: true,
		},
		{
			// The user authorized the component elsewhere, such as in another client, after this client was challenged.
			name: "component authorized since the challenge",
			prepare: func(t *testing.T, _ storage.Client, gateway *gatewayclient.Client) {
				t.Helper()
				createGmailChallenge(t, gateway, gatewayclient.MCPOAuthTokenFingerprint("rejected-token"))
				storeGmailToken(t, gateway, "new-token")
			},
		},
		{
			name: "configuration missing",
			prepare: func(t *testing.T, storage storage.Client, _ *gatewayclient.Client) {
				t.Helper()
				var instance v1.VMCPInstance
				require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: system.VMCPInstancePrefix + "test"}, &instance))
				instance.Status.MissingRequiredConfiguration = []string{"vmcp.v1.component.__url"}
				require.NoError(t, storage.Update(t.Context(), &instance))
			},
			wantRefusal: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tokenName := fmt.Sprintf("%x", sha256.Sum256([]byte(refreshToken)))
			storage, gateway, tokenService := newOAuthTokenTestServices(t, &v1.OAuthToken{
				Namespace: system.DefaultNamespace,
				Name:      tokenName,
				Spec: v1.OAuthTokenSpec{
					ClientID: clientName,
					Resource: resource,
					UserID:   42,
					MCPID:    mcpID,
				},
			})
			tt.prepare(t, storage, gateway)

			recorder := httptest.NewRecorder()
			req := api.Context{
				ResponseWriter: recorder,
				Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
				Storage:        storage,
				GatewayClient:  gateway,
			}
			h := &handler{baseURL: baseURL, tokenService: tokenService}
			err := h.doRefreshToken(req, v1.OAuthClient{Namespace: system.DefaultNamespace, Name: clientName}, refreshToken)
			if !tt.wantRefusal {
				require.NoError(t, err)
				var response types.OAuthToken
				require.NoError(t, json.NewDecoder(recorder.Body).Decode(&response))
				require.NotEmpty(t, response.AccessToken)
				return
			}

			require.ErrorContains(t, err, "invalid_grant")
			// The grant is consumed, so the client cannot keep refreshing it.
			err = storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: tokenName}, &v1.OAuthToken{})
			require.True(t, apierrors.IsNotFound(err), "refresh token still exists: %v", err)
		})
	}
}

// createGmailChallenge records a challenge for the test token's client that requires the Gmail
// component, issued while the user held the token with this fingerprint.
func createGmailChallenge(t *testing.T, gateway *gatewayclient.Client, fingerprint string) {
	t.Helper()
	require.NoError(t, gateway.CreateMCPOAuthChallenge(t.Context(), &gatewaytypes.MCPOAuthChallenge{
		UserID:    "42",
		Namespace: system.DefaultNamespace,
		MCPID:     system.VMCPPrefix + "test",
		ClientID:  "oauth-client",
		Resource:  "https://obot.example.com/mcp-connect/" + system.VMCPPrefix + "test",
		Requirements: []v1.UpstreamOAuthRequirement{{
			Component:        "ms1gmail",
			ConnectID:        gmailConnectID,
			URL:              gmailURL,
			TargetHash:       "target",
			StatusCode:       http.StatusUnauthorized,
			TokenFingerprint: fingerprint,
		}},
	}))
}

func storeGmailToken(t *testing.T, gateway *gatewayclient.Client, accessToken string) {
	t.Helper()
	require.NoError(t, gateway.ReplaceMCPOAuthToken(t.Context(), "42", gmailConnectID, gmailURL, "", "", &oauth2.Config{}, &oauth2.Token{AccessToken: accessToken}))
}

// A new authorization checks the connection's upstream authorization itself, so challenges
// issued to the client before it must not make the new grant's refresh fail.
func TestDoAuthorizationCodeClearsPendingUpstreamChallenges(t *testing.T) {
	const (
		code     = "new-authorization"
		client   = "oauth-client"
		mcpID    = system.VMCPPrefix + "test"
		resource = "https://obot.example.com/mcp-connect/" + mcpID
	)
	storage, gateway, tokens := newOAuthTokenTestServices(t, &v1.OAuthAuthRequest{
		Name:      "oauth-new",
		Namespace: system.DefaultNamespace,
		Spec: v1.OAuthAuthRequestSpec{
			ClientID:       client,
			Resource:       resource,
			MCPID:          mcpID,
			UserID:         42,
			HashedAuthCode: fmt.Sprintf("%x", sha256.Sum256([]byte(code))),
		},
	})
	for _, clientID := range []string{client, "other-client"} {
		require.NoError(t, gateway.CreateMCPOAuthChallenge(t.Context(), &gatewaytypes.MCPOAuthChallenge{
			UserID: "42", Namespace: system.DefaultNamespace, MCPID: mcpID, ClientID: clientID, Resource: resource,
		}))
	}

	recorder := httptest.NewRecorder()
	req := api.Context{
		Request:        httptest.NewRequest(http.MethodPost, "/oauth/token", nil),
		ResponseWriter: recorder,
		Storage:        storage,
		GatewayClient:  gateway,
	}
	h := &handler{baseURL: "https://obot.example.com", tokenService: tokens}
	oauthClient := v1.OAuthClient{Name: client, Namespace: system.DefaultNamespace}
	require.NoError(t, h.doAuthorizationCode(req, oauthClient, code, ""))

	pending, err := gateway.PendingMCPOAuthChallenges(t.Context(), "42", system.DefaultNamespace, mcpID, client, resource)
	require.NoError(t, err)
	require.Empty(t, pending)
	pending, err = gateway.PendingMCPOAuthChallenges(t.Context(), "42", system.DefaultNamespace, mcpID, "other-client", resource)
	require.NoError(t, err)
	require.NotEmpty(t, pending, "another client's challenge is its own")

	// The new grant refreshes.
	var response types.OAuthToken
	require.NoError(t, json.NewDecoder(recorder.Body).Decode(&response))
	req.ResponseWriter = httptest.NewRecorder()
	require.NoError(t, h.doRefreshToken(req, oauthClient, response.RefreshToken))
}

// TestMCPOAuthTokensAreIssuedOnlyToUsers checks that an MCP OAuth access token is never issued with an agent, or
// anything else that is not a user, as its subject.
func TestMCPOAuthTokensAreIssuedOnlyToUsers(t *testing.T) {
	for _, tt := range []struct {
		subject string
		wantErr bool
	}{
		{
			subject: "7",
		},
		{
			subject: "agent:7",
			wantErr: true,
		},
		{
			subject: "system",
			wantErr: true,
		},
		{
			subject: "",
			wantErr: true,
		},
	} {
		t.Run(tt.subject, func(t *testing.T) {
			err := requireUserTokenSubject(tt.subject)
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			var httpErr *types.ErrHTTP
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, http.StatusBadRequest, httpErr.Code)
			assert.Contains(t, httpErr.Message, string(ErrInvalidGrant))
		})
	}
}
