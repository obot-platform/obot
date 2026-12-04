package handlers

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	apitypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/server"
	"github.com/obot-platform/obot/pkg/api/server/audit"
	"github.com/obot-platform/obot/pkg/api/server/ratelimiter"
	"github.com/obot-platform/obot/pkg/auth"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	"github.com/obot-platform/obot/pkg/recovery"
	"github.com/obot-platform/obot/pkg/recovery/recoverytest"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storageservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/request/union"
	kuser "k8s.io/apiserver/pkg/authentication/user"
)

const (
	recoveryTestServerURL = "https://obot.example.com"
)

type recoveryFixture struct {
	gateway *gateway.Client
	key     ed25519.PrivateKey
	svc     *recovery.Service
	handler *RecoveryHandler
	grants  int
}

type recoveryServerTest struct {
	server *server.Server
	audit  *recordingLogger
}

type recordingLogger struct {
	lock    sync.Mutex
	entries []audit.LogEntry
}

func (l *recordingLogger) LogEntry(entry audit.LogEntry) error {
	l.lock.Lock()
	defer l.lock.Unlock()
	l.entries = append(l.entries, entry)
	return nil
}

func (*recordingLogger) Close() error {
	return nil
}

func newRecoveryFixture(t *testing.T, serverURL string) *recoveryFixture {
	t.Helper()
	services, err := storageservices.New(storageservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	database, err := gatewaydb.New(services.DB.DB, services.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate())
	storage := newFakeStorage(t, &v1.UserDefaultRoleSetting{
		Name:      system.DefaultRoleSettingName,
		Namespace: system.DefaultNamespace,
		Spec: v1.UserDefaultRoleSettingSpec{
			Role: apitypes.RoleBasic,
		},
	})
	c := gateway.New(t.Context(), database, storage, nil, nil, time.Hour, 10, 0, 0, 0, false)
	t.Cleanup(func() { _ = c.Close() })

	key := recoverytest.KeyFromSeed("handler tests")
	keys, err := recovery.ParsePublicKeys([]string{recoverytest.EncodePublicKey(key.Public().(ed25519.PublicKey))})
	require.NoError(t, err)
	svc := recovery.New(keys, c, serverURL)
	return &recoveryFixture{
		gateway: c,
		key:     key,
		svc:     svc,
		handler: NewRecoveryHandler(svc),
	}
}

func (f *recoveryFixture) claims(issuedAt time.Time) recovery.Claims {
	f.grants++
	id := make([]byte, 16)
	copy(id, fmt.Sprintf("grant-%d", f.grants))
	return recovery.Claims{
		Subject:  "contact@example.com",
		ID:       base64.RawURLEncoding.EncodeToString(id),
		Actor:    "support@example.com",
		Reason:   "Restore access",
		IssuedAt: issuedAt,
		Expiry:   issuedAt.Add(time.Hour),
	}
}

func (f *recoveryFixture) mint(claims recovery.Claims, opts ...recoverytest.Option) string {
	return recoverytest.Mint(f.key, claims, append([]recoverytest.Option{recoverytest.Audience(recoveryTestServerURL)}, opts...)...)
}

func exchangeBody(grant string) string {
	data, _ := json.Marshal(map[string]string{"grant": grant})
	return string(data)
}

func (f *recoveryFixture) exchange(ctx context.Context, body string) (*httptest.ResponseRecorder, error) {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, recovery.ExchangePath, strings.NewReader(body))
	req.AddCookie(&http.Cookie{Name: auth.ObotAccessTokenCookie, Value: "stale"})
	rec := httptest.NewRecorder()
	err := f.handler.Exchange(api.Context{
		ResponseWriter: rec,
		Request:        req,
		GatewayClient:  f.gateway,
		User:           &kuser.DefaultInfo{Name: "anonymous", UID: "anonymous", Groups: []string{authz.UnauthenticatedGroup}},
	})
	return rec, err
}

func responseCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func TestRecoveryExchange(t *testing.T) {
	for _, tt := range []struct {
		name       string
		serverURL  string
		wantSecure bool
	}{
		{
			name:       "https",
			serverURL:  recoveryTestServerURL,
			wantSecure: true,
		},
		{
			name:      "http",
			serverURL: "http://obot.example.com",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRecoveryFixture(t, tt.serverURL)
			before := time.Now()
			grant := recoverytest.Mint(f.key, f.claims(before), recoverytest.Audience(tt.serverURL))

			var pending audit.LogEntry
			rec, err := f.exchange(audit.WithEntry(t.Context(), &pending), exchangeBody(grant))
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, rec.Code)

			session := responseCookie(rec, auth.RecoverySessionCookie)
			require.NotNil(t, session)
			require.NotEmpty(t, session.Value)
			require.True(t, session.HttpOnly)
			require.Equal(t, http.SameSiteStrictMode, session.SameSite)
			require.Equal(t, "/", session.Path)
			require.Equal(t, 3600, session.MaxAge)
			require.Equal(t, tt.wantSecure, session.Secure)

			accessToken := responseCookie(rec, auth.ObotAccessTokenCookie)
			require.NotNil(t, accessToken)
			require.Negative(t, accessToken.MaxAge)

			var resp struct {
				ExpiresAt time.Time `json:"expiresAt"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			live, err := f.gateway.LiveRecoveryGrant(t.Context(), recovery.SessionHash(session.Value), time.Now())
			require.NoError(t, err)
			require.NotNil(t, live)
			require.True(t, live.SessionExpiresAt.Equal(live.ExchangedAt.Add(time.Hour)))
			require.False(t, live.ExchangedAt.Before(before.UTC().Truncate(time.Second)))
			require.WithinDuration(t, live.SessionExpiresAt, resp.ExpiresAt, time.Second)

			require.NotEmpty(t, pending.RecoveryGrantID)
			require.Equal(t, live.JTI, pending.RecoveryGrantID)
			require.Equal(t, "support@example.com", pending.RecoveryActor)
			require.Equal(t, "Restore access", pending.RecoveryReason)
		})
	}
}

func TestRecoveryExchangeRefusals(t *testing.T) {
	now := time.Now()
	other := recoverytest.KeyFromSeed("another key")

	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, f *recoveryFixture) string
	}{
		{
			name: "reuse",
			setup: func(t *testing.T, f *recoveryFixture) string {
				t.Helper()
				grant := f.mint(f.claims(now))
				_, err := f.exchange(t.Context(), exchangeBody(grant))
				require.NoError(t, err)
				return exchangeBody(grant)
			},
		},
		{
			name: "expired",
			setup: func(_ *testing.T, f *recoveryFixture) string {
				claims := f.claims(now.Add(-2 * time.Hour))
				return exchangeBody(f.mint(claims))
			},
		},
		{
			name: "wrong aud",
			setup: func(_ *testing.T, f *recoveryFixture) string {
				return exchangeBody(recoverytest.Mint(f.key, f.claims(now), recoverytest.Audience("https://other.example.com")))
			},
		},
		{
			name: "wrong typ",
			setup: func(_ *testing.T, f *recoveryFixture) string {
				return exchangeBody(f.mint(f.claims(now), recoverytest.Type("JWT")))
			},
		},
		{
			name: "unknown kid",
			setup: func(_ *testing.T, f *recoveryFixture) string {
				return exchangeBody(recoverytest.Mint(other, f.claims(now), recoverytest.Audience(recoveryTestServerURL)))
			},
		},
		{
			name: "lifetime over 24 h",
			setup: func(_ *testing.T, f *recoveryFixture) string {
				claims := f.claims(now)
				claims.Expiry = now.Add(24*time.Hour + time.Second)
				return exchangeBody(f.mint(claims))
			},
		},
		{
			name: "iat ahead of the clock",
			setup: func(_ *testing.T, f *recoveryFixture) string {
				// Past the 60 s skew allowance.
				return exchangeBody(f.mint(f.claims(time.Now().Add(2 * time.Minute))))
			},
		},
		{
			name: "iat older than the latest",
			setup: func(t *testing.T, f *recoveryFixture) string {
				t.Helper()
				_, err := f.exchange(t.Context(), exchangeBody(f.mint(f.claims(now))))
				require.NoError(t, err)
				return exchangeBody(f.mint(f.claims(now.Add(-time.Minute))))
			},
		},
		{
			name: "opted out",
			setup: func(t *testing.T, f *recoveryFixture) string {
				t.Helper()
				require.NoError(t, f.gateway.SetSupportRecoveryDisabled(t.Context(), true, time.Now()))
				return exchangeBody(f.mint(f.claims(now)))
			},
		},
		{
			name: "malformed body",
			setup: func(*testing.T, *recoveryFixture) string {
				return `{"grant":`
			},
		},
		{
			name: "empty grant",
			setup: func(*testing.T, *recoveryFixture) string {
				return `{}`
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRecoveryFixture(t, recoveryTestServerURL)
			body := tt.setup(t, f)

			rec, err := f.exchange(t.Context(), body)
			var httpErr *apitypes.ErrHTTP
			require.ErrorAs(t, err, &httpErr)
			require.Equal(t, http.StatusForbidden, httpErr.Code)
			require.Equal(t, "this recovery link is invalid, expired, or already used; ask Obot support for a new one", httpErr.Message)
			require.Nil(t, responseCookie(rec, auth.RecoverySessionCookie))
		})
	}
}

func TestConcurrentRecoveryExchanges(t *testing.T) {
	f := newRecoveryFixture(t, recoveryTestServerURL)
	body := exchangeBody(f.mint(f.claims(time.Now())))

	var (
		wg        sync.WaitGroup
		lock      sync.Mutex
		succeeded int
	)
	for range 10 {
		wg.Go(func() {
			_, err := f.exchange(t.Context(), body)
			var httpErr *apitypes.ErrHTTP
			if err != nil && (!errors.As(err, &httpErr) || httpErr.Code != http.StatusForbidden) {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if err == nil {
				lock.Lock()
				succeeded++
				lock.Unlock()
			}
		})
	}
	wg.Wait()
	require.Equal(t, 1, succeeded)
}

func newRecoveryServerTest(t *testing.T, svc *recovery.Service, gatewayClient *gateway.Client, rest authenticator.Request) *recoveryServerTest {
	t.Helper()
	return newRecoveryServerTestWithVerification(t, svc, gatewayClient, nil, rest)
}

func newRecoveryServerTestWithVerification(t *testing.T, svc *recovery.Service, gatewayClient *gateway.Client, verification, rest authenticator.Request) *recoveryServerTest {
	t.Helper()
	var recoverySessions authenticator.Request
	if svc != nil {
		recoverySessions = svc.Authenticator()
	}
	chain := union.NewFailOnError(authn.NewSessionChain(verification, recoverySessions, rest), authn.Anonymous{})
	authorizer := authz.NewAuthorizer(nil, nil, nil, false, nil, nil, nil)
	authorizer.SetRecoveryConfigured(svc != nil)
	limiter, err := ratelimiter.New(ratelimiter.Options{
		UnauthenticatedRateLimit: 1000,
		AuthenticatedRateLimit:   1000,
	})
	require.NoError(t, err)
	logger := &recordingLogger{}
	s := server.NewServer(nil, gatewayClient, nil, system.DefaultNamespace, authn.NewAuthenticator(chain), authorizer, nil, logger, limiter, recoveryTestServerURL, recoveryTestServerURL, nil, nil)
	if svc != nil {
		s.HandleFunc("POST "+recovery.ExchangePath, NewRecoveryHandler(svc).Exchange)
		s.HandleFunc("POST /api/recovery/finish", NewRecoveryHandler(svc).Finish)
		s.HandleFunc("GET /api/recovery/settings", NewRecoveryHandler(svc).GetSettings)
		s.HandleFunc("PUT /api/recovery/settings", NewRecoveryHandler(svc).UpdateSettings)
		s.HandleFunc("GET /api/recovery/grants", NewRecoveryHandler(svc).ListGrants)
	}
	s.HTTPHandle("/api/", http.NotFoundHandler())
	s.HTTPHandle("/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("page"))
	}))
	return &recoveryServerTest{server: s, audit: logger}
}

func (s *recoveryServerTest) do(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return s.as("", method, path, body, cookies...)
}

func (s *recoveryServerTest) entries() []audit.LogEntry {
	s.audit.lock.Lock()
	defer s.audit.lock.Unlock()
	return append([]audit.LogEntry(nil), s.audit.entries...)
}

// A broken provider's cookie doesn't block recovery.
func TestRecoveryIsReachableWithABrokenProviderCookie(t *testing.T) {
	f := newRecoveryFixture(t, recoveryTestServerURL)
	brokenProvider := authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
		if _, err := req.Cookie(auth.ObotAccessTokenCookie); err != nil {
			return nil, false, nil
		}
		return nil, false, errors.New("auth provider failed to get session state (status 500)")
	})
	s := newRecoveryServerTest(t, f.svc, f.gateway, brokenProvider)
	stale := &http.Cookie{Name: auth.ObotAccessTokenCookie, Value: "stale"}

	// An ended recovery session behaves like none.
	_, err := f.gateway.ExchangeRecoveryGrant(t.Context(), gateway.ExchangeRequest{
		ID:          "ended-grant",
		Subject:     "contact@example.com",
		Actor:       "support@example.com",
		Reason:      "Earlier attempt",
		IssuedAt:    time.Now().Add(-time.Hour),
		Expiry:      time.Now(),
		SessionHash: recovery.SessionHash("ended-token"),
		Now:         time.Now().Add(-time.Hour),
	})
	require.NoError(t, err)
	ended := &http.Cookie{Name: auth.RecoverySessionCookie, Value: "ended-token"}

	for _, cookies := range [][]*http.Cookie{{stale}, {stale, ended}} {
		require.Equal(t, http.StatusOK, s.do(http.MethodGet, "/recover", "", cookies...).Code)
		require.Equal(t, http.StatusOK, s.do(http.MethodGet, "/_app/immutable/entry/app.js", "", cookies...).Code)
		// Any other request still fails on the provider's cookie.
		require.Equal(t, http.StatusUnauthorized, s.do(http.MethodGet, "/api/me", "", cookies...).Code)
	}

	rec := s.do(http.MethodPost, recovery.ExchangePath, exchangeBody(f.mint(f.claims(time.Now()))), stale, ended)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	session := responseCookie(rec, auth.RecoverySessionCookie)
	require.NotNil(t, session)

	var exchanged *audit.LogEntry
	for _, entry := range s.entries() {
		if entry.Path == recovery.ExchangePath {
			exchanged = &entry
		}
	}
	require.NotNil(t, exchanged)
	require.Equal(t, http.StatusOK, exchanged.ResponseCode)
	require.NotEmpty(t, exchanged.RecoveryGrantID)
	require.Equal(t, "support@example.com", exchanged.RecoveryActor)
	require.Equal(t, "Restore access", exchanged.RecoveryReason)

	// The session works despite the broken provider.
	require.Equal(t, http.StatusNotFound, s.do(http.MethodGet, "/api/me", "", stale, session).Code)
	require.Equal(t, http.StatusForbidden, s.do(http.MethodGet, "/api/users", "", stale, session).Code)
}

func TestRecoveryExchangeRejectsCrossOriginRequests(t *testing.T) {
	f := newRecoveryFixture(t, recoveryTestServerURL)
	s := newRecoveryServerTest(t, f.svc, f.gateway, nil)

	req := httptest.NewRequest(http.MethodPost, recoveryTestServerURL+recovery.ExchangePath, strings.NewReader(exchangeBody(f.mint(f.claims(time.Now())))))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	s.server.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), "cross-origin request rejected")
	require.Nil(t, responseCookie(rec, auth.RecoverySessionCookie))
}

func TestRecoveryRoutesAreAbsentWithoutKeys(t *testing.T) {
	f := newRecoveryFixture(t, recoveryTestServerURL)
	basic := authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
		if req.Header.Get("X-Test-Basic") == "" {
			return nil, false, nil
		}
		return &authenticator.Response{User: &kuser.DefaultInfo{
			Name:   "member",
			UID:    "7",
			Groups: apitypes.RoleBasic.Groups(),
		}}, true, nil
	})
	s := newRecoveryServerTest(t, nil, f.gateway, basic)

	for _, asBasic := range []bool{false, true} {
		for _, route := range []struct{ method, path string }{
			{
				method: http.MethodPost,
				path:   recovery.ExchangePath,
			},
			{
				method: http.MethodGet,
				path:   "/api/recovery/settings",
			},
		} {
			req := httptest.NewRequest(route.method, recoveryTestServerURL+route.path, strings.NewReader(`{}`))
			if asBasic {
				req.Header.Set("X-Test-Basic", "true")
			}
			rec := httptest.NewRecorder()
			s.server.ServeHTTP(rec, req)
			require.Equal(t, http.StatusNotFound, rec.Code, "%s %s as basic=%v", route.method, route.path, asBasic)
		}
	}
}

func TestRecoveryFinish(t *testing.T) {
	f := newRecoveryFixture(t, recoveryTestServerURL)
	s := newRecoveryServerTest(t, f.svc, f.gateway, nil)

	rec := s.do(http.MethodPost, recovery.ExchangePath, exchangeBody(f.mint(f.claims(time.Now()))))
	require.Equal(t, http.StatusOK, rec.Code)
	session := responseCookie(rec, auth.RecoverySessionCookie)
	require.NotNil(t, session)

	// A staged sign-in may have left an access token in this browser.
	rec = s.do(http.MethodPost, "/api/recovery/finish", "", session, &http.Cookie{Name: auth.ObotAccessTokenCookie, Value: "staged"})
	require.Equal(t, http.StatusNoContent, rec.Code)
	for _, name := range []string{auth.RecoverySessionCookie, auth.ObotAccessTokenCookie} {
		cleared := responseCookie(rec, name)
		require.NotNil(t, cleared, name)
		require.Negative(t, cleared.MaxAge, name)
	}

	require.True(t, slices.ContainsFunc(s.entries(), func(entry audit.LogEntry) bool {
		return entry.Path == "/api/recovery/finish" && entry.ResponseCode == http.StatusNoContent && entry.RecoveryGrantID != ""
	}))

	// The cookie no longer authenticates.
	require.Equal(t, http.StatusUnauthorized, s.do(http.MethodGet, "/api/me", "", session).Code)
	require.Equal(t, http.StatusForbidden, s.do(http.MethodPost, "/api/recovery/finish", "").Code)
}

// Finish works after a staged sign-in takes over the browser.
func TestRecoveryFinishFromAnotherIdentity(t *testing.T) {
	f := newRecoveryFixture(t, recoveryTestServerURL)
	staged := authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
		if req.Header.Get("X-Test-Staged") == "" {
			return nil, false, nil
		}
		return &authenticator.Response{User: &kuser.DefaultInfo{
			Name:   "verifier",
			UID:    "11",
			Groups: apitypes.RoleOwner.Groups(),
		}}, true, nil
	})
	s := newRecoveryServerTestWithVerification(t, f.svc, f.gateway, staged, nil)

	rec := s.do(http.MethodPost, recovery.ExchangePath, exchangeBody(f.mint(f.claims(time.Now()))))
	require.Equal(t, http.StatusOK, rec.Code)
	session := responseCookie(rec, auth.RecoverySessionCookie)

	req := httptest.NewRequest(http.MethodPost, recoveryTestServerURL+"/api/recovery/finish", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("X-Test-Staged", "true")
	req.AddCookie(session)
	rec = httptest.NewRecorder()
	s.server.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)

	live, err := f.gateway.HasLiveRecoverySession(t.Context(), time.Now())
	require.NoError(t, err)
	require.False(t, live)
}

func roleAuthenticator() authenticator.Request {
	return authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
		var role apitypes.Role
		switch req.Header.Get("X-Test-Role") {
		case "owner":
			role = apitypes.RoleOwner
		case "admin":
			role = apitypes.RoleAdmin
		case "readonly-admin":
			role = apitypes.RoleAdminReadonly
		case "basic":
			role = apitypes.RoleBasic
		default:
			return nil, false, nil
		}
		return &authenticator.Response{User: &kuser.DefaultInfo{
			Name:   "caller",
			UID:    "7",
			Groups: role.Groups(),
		}}, true, nil
	})
}

func (s *recoveryServerTest) as(role, method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, recoveryTestServerURL+path, strings.NewReader(body))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", recoveryTestServerURL)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	s.server.ServeHTTP(rec, req)
	return rec
}

func TestRecoverySettings(t *testing.T) {
	f := newRecoveryFixture(t, recoveryTestServerURL)
	s := newRecoveryServerTest(t, f.svc, f.gateway, roleAuthenticator())

	// 15 days ago is outside the window.
	longAgo := time.Now().Add(-15 * 24 * time.Hour)
	_, err := f.gateway.ExchangeRecoveryGrant(t.Context(), gateway.ExchangeRequest{
		ID:          "old-grant",
		Subject:     "old-contact@example.com",
		Actor:       "support@example.com",
		Reason:      "An earlier ticket",
		IssuedAt:    longAgo,
		Expiry:      longAgo.Add(time.Hour),
		SessionHash: recovery.SessionHash("old-token"),
		Now:         longAgo,
	})
	require.NoError(t, err)

	rec := s.do(http.MethodPost, recovery.ExchangePath, exchangeBody(f.mint(f.claims(time.Now()))))
	require.Equal(t, http.StatusOK, rec.Code)

	rec = s.as("admin", http.MethodGet, "/api/recovery/settings", "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"enabled":true}`, rec.Body.String())
	require.Equal(t, http.StatusForbidden, s.as("admin", http.MethodPut, "/api/recovery/settings", `{"enabled":false}`).Code)

	// An Owner disables recovery, which ends the live session and refuses grants.
	rec = s.as("owner", http.MethodPut, "/api/recovery/settings", `{"enabled":false}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"enabled":false}`, s.as("owner", http.MethodGet, "/api/recovery/settings", "").Body.String())
	live, err := f.gateway.HasLiveRecoverySession(t.Context(), time.Now())
	require.NoError(t, err)
	require.False(t, live)
	rec = s.do(http.MethodPost, recovery.ExchangePath, exchangeBody(f.mint(f.claims(time.Now()))))
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), "this recovery link is invalid, expired, or already used")

	require.True(t, slices.ContainsFunc(s.entries(), func(entry audit.LogEntry) bool {
		return entry.Path == "/api/recovery/settings" && entry.Method == http.MethodPut && entry.ResponseCode == http.StatusOK
	}))

	require.Equal(t, http.StatusBadRequest, s.as("owner", http.MethodPut, "/api/recovery/settings", `{}`).Code)

	// Re-enabled, the exchange works again.
	require.Equal(t, http.StatusOK, s.as("owner", http.MethodPut, "/api/recovery/settings", `{"enabled":true}`).Code)
	rec = s.do(http.MethodPost, recovery.ExchangePath, exchangeBody(f.mint(f.claims(time.Now().Add(time.Second)))))
	require.Equal(t, http.StatusOK, rec.Code)
	liveSession := responseCookie(rec, auth.RecoverySessionCookie)

	rec = s.as("admin", http.MethodGet, "/api/recovery/grants", "")
	require.Equal(t, http.StatusOK, rec.Code)
	var grants apitypes.RecoveryGrantList
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &grants))
	require.Len(t, grants.Items, 2)
	require.False(t, slices.ContainsFunc(grants.Items, func(grant apitypes.RecoveryGrant) bool {
		return grant.ID == "old-grant"
	}))
	require.False(t, grants.Items[0].ExchangedAt.Time.Before(grants.Items[1].ExchangedAt.Time))
	require.Equal(t, "contact@example.com", grants.Items[0].Email)
	require.Equal(t, "support@example.com", grants.Items[0].Actor)
	require.Equal(t, "Restore access", grants.Items[0].Reason)

	for _, route := range []struct{ method, path, body string }{
		{
			method: http.MethodGet,
			path:   "/api/recovery/settings",
		},
		{
			method: http.MethodPut,
			path:   "/api/recovery/settings",
			body:   `{"enabled":false}`,
		},
		{
			method: http.MethodGet,
			path:   "/api/recovery/grants",
		},
	} {
		require.Equal(t, http.StatusForbidden, s.as("basic", route.method, route.path, route.body).Code, "basic %s %s", route.method, route.path)
		require.Equal(t, http.StatusForbidden, s.as("", route.method, route.path, route.body, liveSession).Code, "recovery %s %s", route.method, route.path)
	}
	require.Equal(t, http.StatusForbidden, s.as("readonly-admin", http.MethodGet, "/api/recovery/grants", "").Code)
}
