package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	apitypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/auth"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	storageservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/request/union"
	"k8s.io/apiserver/pkg/authentication/user"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	testConfiguredProvider = "configured-auth-provider"
	testStagedProvider     = "staged-auth-provider"
)

type fakeDaemon struct {
	server *httptest.Server
	calls  atomic.Int64
}

type fakeDispatcher struct {
	configured, staged string
	verificationOpen   bool
	urls               map[string]string
}

type verificationFixture struct {
	manager    *Manager
	configured *fakeDaemon
	staged     *fakeDaemon
}

func newFakeDaemon(t *testing.T, status int, state serializableState) *fakeDaemon {
	t.Helper()
	d := &fakeDaemon{}
	d.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.calls.Add(1)
		if r.URL.Path == "/oauth2/sign_out" {
			return
		}
		if r.URL.Path != "/obot-get-state" {
			http.NotFound(w, r)
			return
		}
		if status != http.StatusOK {
			http.Error(w, "provider failure", status)
			return
		}
		_ = json.NewEncoder(w).Encode(state)
	}))
	t.Cleanup(d.server.Close)
	return d
}

func (f *fakeDispatcher) GetConfiguredAuthProvider(context.Context) (string, error) {
	return f.configured, nil
}

func (f *fakeDispatcher) GetStagedAuthProvider(context.Context) (string, error) {
	return f.staged, nil
}

func (f *fakeDispatcher) LoginableAuthProvider(_ context.Context, _ *http.Request, name string) (bool, error) {
	if name == f.configured {
		return true, nil
	}
	return name == f.staged && f.verificationOpen, nil
}

func (f *fakeDispatcher) URLForAuthProvider(_ context.Context, _, name string) (url.URL, error) {
	raw, ok := f.urls[name]
	if !ok {
		return url.URL{}, errors.New("unknown provider " + name)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return url.URL{}, err
	}
	return *u, nil
}

func (f *fakeDispatcher) GroupIDPrefixForAuthProvider(context.Context, string, string) (string, error) {
	return "", nil
}

func newVerificationFixture(t *testing.T, configuredStatus, stagedStatus int, verificationOpen bool) verificationFixture {
	t.Helper()
	configured := newFakeDaemon(t, configuredStatus, serializableState{User: "configured-user", Email: "configured@example.com"})
	staged := newFakeDaemon(t, stagedStatus, serializableState{User: "staged-user", Email: "staged@example.com"})
	return verificationFixture{
		manager: &Manager{dispatcher: &fakeDispatcher{
			configured:       testConfiguredProvider,
			staged:           testStagedProvider,
			verificationOpen: verificationOpen,
			urls: map[string]string{
				testConfiguredProvider: configured.server.URL,
				testStagedProvider:     staged.server.URL,
			},
		}},
		configured: configured,
		staged:     staged,
	}
}

func verificationRequest(path string, cookies ...string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, name := range cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: "cookie-value"})
	}
	return req
}

func TestVerificationAuthenticator(t *testing.T) {
	tests := []struct {
		name             string
		path             string
		configuredStatus int
		stagedStatus     int
		wantUID          string
		wantDecline      bool
		wantErr          bool
	}{
		{
			name:             "staged accepts while configured fails",
			configuredStatus: http.StatusInternalServerError,
			stagedStatus:     http.StatusOK,
			wantUID:          "staged-user",
		},
		{
			name:             "staged reports an invalid session",
			configuredStatus: http.StatusOK,
			stagedStatus:     http.StatusUnauthorized,
			wantDecline:      true,
		},
		{
			name:             "staged fails on an API request",
			configuredStatus: http.StatusOK,
			stagedStatus:     http.StatusInternalServerError,
			wantDecline:      true,
		},
		{
			name:             "staged fails on sign-out",
			path:             "/oauth2/sign_out",
			configuredStatus: http.StatusOK,
			stagedStatus:     http.StatusInternalServerError,
			wantErr:          true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newVerificationFixture(t, tt.configuredStatus, tt.stagedStatus, true)
			path := tt.path
			if path == "" {
				path = "/api/me"
			}
			req := verificationRequest(path, auth.ObotAccessTokenCookie, auth.AuthProviderVerifyCookie)

			resp, ok, err := f.manager.VerificationAuthenticator().AuthenticateRequest(req)
			switch {
			case tt.wantErr:
				require.Error(t, err)
				require.False(t, ok)
			case tt.wantDecline:
				require.NoError(t, err)
				require.False(t, ok)
			default:
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, tt.wantUID, resp.User.GetUID())
				require.Equal(t, []string{testStagedProvider}, resp.User.GetExtra()["auth_provider_name"])
			}
			require.Zero(t, f.configured.calls.Load())
			require.EqualValues(t, 1, f.staged.calls.Load())
		})
	}
}

func TestVerificationAuthenticatorDeclinesWithoutAnOpenVerification(t *testing.T) {
	f := newVerificationFixture(t, http.StatusOK, http.StatusOK, false)
	req := verificationRequest("/api/me", auth.ObotAccessTokenCookie, auth.AuthProviderVerifyCookie)

	_, ok, err := f.manager.VerificationAuthenticator().AuthenticateRequest(req)
	require.NoError(t, err)
	require.False(t, ok)
	require.Zero(t, f.staged.calls.Load())
}

func TestVerificationLegs(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		wantAnon bool
	}{
		{
			name:     "callback",
			path:     "/oauth2/callback?code=abc",
			wantAnon: true,
		},
		{
			name:     "start",
			path:     "/oauth2/start",
			wantAnon: true,
		},
		{
			name:     "static page",
			path:     "/oauth2/static/css/app.css",
			wantAnon: true,
		},
		{
			name: "sign out",
			path: "/oauth2/sign_out",
		},
		{
			name: "api",
			path: "/api/me",
		},
		{
			name: "oauth2 prefix without slash",
			path: "/oauth2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newVerificationFixture(t, http.StatusInternalServerError, http.StatusInternalServerError, true)
			req := verificationRequest(tt.path, auth.ObotAccessTokenCookie, auth.AuthProviderVerifyCookie)

			resp, ok, err := f.manager.VerificationLegs().AuthenticateRequest(req)
			require.NoError(t, err)
			require.Equal(t, tt.wantAnon, ok)
			if tt.wantAnon {
				require.Equal(t, []string{authz.UnauthenticatedGroup}, resp.User.GetGroups())
			}
			require.Zero(t, f.configured.calls.Load())
			require.Zero(t, f.staged.calls.Load())
		})
	}
}

func TestVerificationAuthenticatorsDeclineWithoutTheDispatcher(t *testing.T) {
	tests := []struct {
		name    string
		cookies []string
		header  string
	}{
		{
			name:    "no verify cookie",
			cookies: []string{auth.ObotAccessTokenCookie},
		},
		{
			name:    "bearer token",
			cookies: []string{auth.ObotAccessTokenCookie, auth.AuthProviderVerifyCookie},
			header:  "Bearer some-token",
		},
	}

	pm := &Manager{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, path := range []string{"/oauth2/callback", "/api/me"} {
				req := verificationRequest(path, tt.cookies...)
				if tt.header != "" {
					req.Header.Set("Authorization", tt.header)
				}

				_, ok, err := pm.VerificationLegs().AuthenticateRequest(req)
				require.NoError(t, err)
				require.False(t, ok)

				_, ok, err = pm.VerificationAuthenticator().AuthenticateRequest(req)
				require.NoError(t, err)
				require.False(t, ok)
			}
		})
	}
}

func TestAuthenticateRequestNeverConsultsTheStagedProvider(t *testing.T) {
	tests := []struct {
		name             string
		configuredStatus int
		wantErr          error
	}{
		{
			name:             "configured reports an invalid session",
			configuredStatus: http.StatusUnauthorized,
			wantErr:          ErrInvalidSession,
		},
		{
			name:             "configured fails",
			configuredStatus: http.StatusInternalServerError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newVerificationFixture(t, tt.configuredStatus, http.StatusOK, true)
			req := verificationRequest("/api/me", auth.ObotAccessTokenCookie, auth.AuthProviderVerifyCookie)

			_, ok, err := f.manager.AuthenticateRequest(req)
			require.Error(t, err)
			require.False(t, ok)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			}
			require.EqualValues(t, 1, f.configured.calls.Load())
			require.Zero(t, f.staged.calls.Load())
		})
	}
}

func TestSessionChainSkipsTheConfiguredProviderOnVerificationLegs(t *testing.T) {
	services, err := storageservices.New(storageservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())
	storageClient := fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithObjects(&v1.UserDefaultRoleSetting{
			Name:      system.DefaultRoleSettingName,
			Namespace: system.DefaultNamespace,
			Spec: v1.UserDefaultRoleSettingSpec{
				Role: apitypes.RoleBasic,
			},
		}).
		Build()
	c := gateway.New(t.Context(), db, storageClient, nil, nil, time.Hour, 10, 0, 0, 0, false)
	t.Cleanup(func() { _ = c.Close() })

	f := newVerificationFixture(t, http.StatusInternalServerError, http.StatusUnauthorized, true)
	chain := authn.NewSessionChain(
		union.NewFailOnError(f.manager.VerificationLegs(), gateway.NewUserDecorator(f.manager.VerificationAuthenticator(), c, unlimitedEntitlements{})),
		nil,
		gateway.NewUserDecorator(union.NewFailOnError(f.manager), c, unlimitedEntitlements{}),
	)

	req := verificationRequest("/oauth2/callback?code=abc&state=xyz", auth.ObotAccessTokenCookie, auth.AuthProviderVerifyCookie)
	resp, ok, err := chain.AuthenticateRequest(req)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "anonymous", resp.User.GetUID())
	require.Zero(t, f.configured.calls.Load())
	require.Zero(t, f.staged.calls.Load())
}

func TestVerificationAuthenticatorFallsBackWhenTheStagedProviderFails(t *testing.T) {
	f := newVerificationFixture(t, http.StatusOK, http.StatusInternalServerError, true)
	chain := authn.NewSessionChain(
		union.NewFailOnError(f.manager.VerificationLegs(), f.manager.VerificationAuthenticator()),
		nil,
		union.NewFailOnError(f.manager),
	)

	resp, ok, err := chain.AuthenticateRequest(verificationRequest("/api/me", auth.ObotAccessTokenCookie, auth.AuthProviderVerifyCookie))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "configured-user", resp.User.GetUID())
	require.EqualValues(t, 1, f.staged.calls.Load())
	require.EqualValues(t, 1, f.configured.calls.Load())
}

func TestServeHTTPHandsRecoverySignOutToTheHook(t *testing.T) {
	recoveryUser := &user.DefaultInfo{Name: "recovery", UID: "42"}
	for _, tt := range []struct {
		name        string
		user        *user.DefaultInfo
		headers     map[string]string
		wantStatus  int
		wantCalled  bool
		wantProxied int64
	}{
		{
			name:       "recovery principal",
			user:       recoveryUser,
			headers:    map[string]string{"Sec-Fetch-Site": "same-origin"},
			wantStatus: http.StatusFound,
			wantCalled: true,
		},
		{
			name:       "forged sign-out is refused first",
			user:       recoveryUser,
			headers:    map[string]string{"Sec-Fetch-Site": "cross-site"},
			wantStatus: http.StatusForbidden,
		},
		{
			name:        "anyone else is proxied as before",
			user:        &user.DefaultInfo{Name: "owner", UID: "1"},
			headers:     map[string]string{"Sec-Fetch-Site": "same-origin"},
			wantStatus:  http.StatusOK,
			wantCalled:  true,
			wantProxied: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newVerificationFixture(t, http.StatusOK, http.StatusOK, false)
			var called bool
			f.manager.SetRecoverySignOut(func(w http.ResponseWriter, r *http.Request, u user.Info) bool {
				called = true
				if u.GetUID() != recoveryUser.UID {
					return false
				}
				http.Redirect(w, r, "/after", http.StatusFound)
				return true
			})

			req := httptest.NewRequest(http.MethodGet, "/oauth2/sign_out?rd=%2Fafter", nil)
			for name, value := range tt.headers {
				req.Header.Set(name, value)
			}
			rec := httptest.NewRecorder()
			f.manager.ServeHTTP(tt.user, rec, req)

			require.Equal(t, tt.wantStatus, rec.Code)
			require.Equal(t, tt.wantCalled, called)
			require.Equal(t, tt.wantProxied, f.configured.calls.Load())
		})
	}
}
