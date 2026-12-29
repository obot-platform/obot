package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/handlers"
	"github.com/obot-platform/obot/pkg/safehttp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

type failingReadCloser struct {
	err error
}

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func (f failingReadCloser) Read([]byte) (int, error) {
	return 0, f.err
}

func (f failingReadCloser) Close() error {
	return nil
}

func newTestCIMDHandler(rt roundTripFunc) *handler {
	return &handler{
		oauthConfig: handlers.OAuthAuthorizationServerConfig{
			ScopesSupported:                            []string{"profile"},
			ResponseTypesSupported:                     []string{"code"},
			GrantTypesSupported:                        []string{"authorization_code", "refresh_token"},
			TokenEndpointAuthMethodsSupported:          []string{"client_secret_basic", "client_secret_post", "private_key_jwt", "none"},
			TokenEndpointAuthSigningAlgValuesSupported: []string{"RS256"},
		},
		clientMetadataHTTPClient: &http.Client{Transport: rt},
		clientMetadataCache:      map[string]clientMetadataCacheEntry{},
		clientIDNativeExceptions: newClientIDNativeExceptions(nil),
	}
}

func TestValidateClientIDMetadataDocumentURL(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		url     string
		wantErr bool
	}{
		{
			name: "valid",
			url:  "https://client.example/oauth/client.json",
		},
		{
			name: "query is allowed",
			url:  "https://client.example/oauth/client.json?v=1",
		},
		{
			name:    "http rejected",
			url:     "http://client.example/oauth/client.json",
			wantErr: true,
		},
		{
			name:    "missing path rejected",
			url:     "https://client.example",
			wantErr: true,
		},
		{
			name:    "root path rejected",
			url:     "https://client.example/",
			wantErr: true,
		},
		{
			name:    "fragment rejected",
			url:     "https://client.example/oauth/client.json#frag",
			wantErr: true,
		},
		{
			name:    "userinfo rejected",
			url:     "https://user@client.example/oauth/client.json",
			wantErr: true,
		},
		{
			name:    "dot segment rejected",
			url:     "https://client.example/oauth/../client.json",
			wantErr: true,
		},
		{
			name:    "encoded dot segment rejected",
			url:     "https://client.example/oauth/%2e%2e/client.json",
			wantErr: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := validateClientIDMetadataDocumentURL(tt.url)
			if tt.wantErr && err == nil {
				t.Fatal("expected error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestResolveClientIDMetadataDocument(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	var requests int
	h := newTestCIMDHandler(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.String() != clientID {
			t.Fatalf("unexpected metadata URL: %s", req.URL.String())
		}
		if got := req.Header.Get("Accept"); got != "application/json" {
			t.Fatalf("unexpected accept header: %s", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":  []string{"application/json"},
				"Cache-Control": []string{"max-age=60"},
			},
			Body: io.NopCloser(strings.NewReader(`{
				"client_id":"https://client.example/oauth/client.json",
				"client_name":"Example Client",
				"redirect_uris":["http://127.0.0.1:3000/callback"],
				"scope":"profile"
			}`)),
		}, nil
	})

	client, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true)
	if err != nil {
		t.Fatalf("resolve metadata: %v", err)
	}
	if client.Name != clientID {
		t.Fatalf("expected client name %q, got %q", clientID, client.Name)
	}
	if client.Spec.Manifest.ClientName != "Example Client" {
		t.Fatalf("unexpected client name: %s", client.Spec.Manifest.ClientName)
	}
	if client.Spec.Manifest.TokenEndpointAuthMethod != "none" {
		t.Fatalf("expected default token endpoint auth method none, got %q", client.Spec.Manifest.TokenEndpointAuthMethod)
	}
	if client.Spec.Manifest.ApplicationType != "web" {
		t.Fatalf("expected default application type web, got %q", client.Spec.Manifest.ApplicationType)
	}

	if _, err = h.resolveClientIDMetadataDocument(t.Context(), clientID, true); err != nil {
		t.Fatalf("resolve cached metadata: %v", err)
	}
	if requests != 1 {
		t.Fatalf("expected cached metadata to avoid second fetch, got %d requests", requests)
	}
}

func TestResolveClientIDMetadataDocumentValidation(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		body string
	}{
		{
			name: "client id mismatch",
			body: `{"client_id":"https://other.example/client.json","client_name":"Example Client","redirect_uris":["http://127.0.0.1/callback"]}`,
		},
		{
			name: "missing client name",
			body: `{"client_id":"https://client.example/oauth/client.json","redirect_uris":["http://127.0.0.1/callback"]}`,
		},
		{
			name: "missing redirect uris",
			body: `{"client_id":"https://client.example/oauth/client.json","client_name":"Example Client"}`,
		},
		{
			name: "shared secret auth rejected",
			body: `{"client_id":"https://client.example/oauth/client.json","client_name":"Example Client","redirect_uris":["http://127.0.0.1/callback"],"token_endpoint_auth_method":"client_secret_post"}`,
		},
		{
			name: "invalid application type rejected",
			body: `{"client_id":"https://client.example/oauth/client.json","client_name":"Example Client","redirect_uris":["http://127.0.0.1/callback"],"application_type":"service"}`,
		},
		{
			name: "client secret rejected",
			body: `{"client_id":"https://client.example/oauth/client.json","client_name":"Example Client","redirect_uris":["http://127.0.0.1/callback"],"client_secret":"secret"}`,
		},
		{
			name: "private key jwt requires keys",
			body: `{"client_id":"https://client.example/oauth/client.json","client_name":"Example Client","redirect_uris":["http://127.0.0.1/callback"],"token_endpoint_auth_method":"private_key_jwt"}`,
		},
		{
			name: "jwks and jwks uri rejected",
			body: `{"client_id":"https://client.example/oauth/client.json","client_name":"Example Client","redirect_uris":["http://127.0.0.1/callback"],"token_endpoint_auth_method":"private_key_jwt","jwks_uri":"https://client.example/jwks.json","jwks":{"keys":[]}}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(tt.body)),
				}, nil
			})

			if _, err := h.resolveClientIDMetadataDocument(t.Context(), "https://client.example/oauth/client.json", true); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestResolveClientIDMetadataDocumentPrivateKeyJWT(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"client_id":"https://client.example/oauth/client.json",
				"client_name":"Example Client",
				"redirect_uris":["http://127.0.0.1/callback"],
				"token_endpoint_auth_method":"private_key_jwt",
				"jwks":{"keys":[]}
			}`)),
		}, nil
	})

	client, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true)
	if err != nil {
		t.Fatalf("resolve metadata: %v", err)
	}
	if client.Spec.Manifest.TokenEndpointAuthMethod != "private_key_jwt" {
		t.Fatalf("expected private_key_jwt, got %q", client.Spec.Manifest.TokenEndpointAuthMethod)
	}
	if client.Spec.Manifest.JWKS == "" {
		t.Fatal("expected raw jwks to be retained")
	}
}

func TestResolveClientIDMetadataDocumentNativeApplicationType(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"client_id":"https://client.example/oauth/client.json",
				"client_name":"Example Client",
				"redirect_uris":["http://127.0.0.1/callback"],
				"application_type":"native"
			}`)),
		}, nil
	})

	client, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true)
	if err != nil {
		t.Fatalf("resolve metadata: %v", err)
	}
	if client.Spec.Manifest.ApplicationType != "native" {
		t.Fatalf("expected native application type, got %q", client.Spec.Manifest.ApplicationType)
	}
}

func TestClientIDNativeExceptionsDefaultToNative(t *testing.T) {
	t.Parallel()

	h := newTestCIMDHandler(nil)
	for _, clientID := range []string{
		"https://claude.ai/oauth/claude-code-client-metadata",
		"https://goose-docs.ai/oauth/client-metadata.json",
	} {
		t.Run(clientID, func(t *testing.T) {
			t.Parallel()

			client, err := h.oauthClientFromMetadataDocument(clientID, clientIDMetadataDocument{
				ClientName:   "Example Client",
				RedirectURIs: []string{"http://127.0.0.1/callback"},
				ClientID:     clientID,
			})
			if err != nil {
				t.Fatalf("resolve metadata: %v", err)
			}
			if client.Spec.Manifest.ApplicationType != "native" {
				t.Fatalf("expected native application type, got %q", client.Spec.Manifest.ApplicationType)
			}
		})
	}
}

func TestAdditionalClientIDNativeExceptionsDefaultToNative(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	h := newTestCIMDHandler(nil)
	h.clientIDNativeExceptions = newClientIDNativeExceptions([]string{clientID})

	client, err := h.oauthClientFromMetadataDocument(clientID, clientIDMetadataDocument{
		ClientName:   "Example Client",
		RedirectURIs: []string{"http://127.0.0.1/callback"},
		ClientID:     clientID,
	})
	if err != nil {
		t.Fatalf("resolve metadata: %v", err)
	}
	if client.Spec.Manifest.ApplicationType != "native" {
		t.Fatalf("expected native application type, got %q", client.Spec.Manifest.ApplicationType)
	}
}

func TestFetchClientIDMetadataDocumentRejectsOversizedResponse(t *testing.T) {
	t.Parallel()

	h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(strings.Repeat(" ", maxClientIDMetadataDocumentBytes+1))),
		}, nil
	})

	if _, _, err := h.fetchClientIDMetadataDocument(t.Context(), "https://client.example/oauth/client.json"); err == nil {
		t.Fatal("expected oversized metadata error")
	}
}

func TestClientMetadataCacheExpiration(t *testing.T) {
	t.Parallel()

	expiration := clientMetadataCacheExpiration(http.Header{"Cache-Control": []string{"max-age=30"}})
	if time.Until(expiration) <= 0 {
		t.Fatalf("expected future expiration, got %v", expiration)
	}

	expiration = clientMetadataCacheExpiration(http.Header{"Cache-Control": []string{"no-store, max-age=30"}})
	if !expiration.IsZero() {
		t.Fatalf("expected no-store to disable caching, got %v", expiration)
	}

	expiration = clientMetadataCacheExpiration(http.Header{"Cache-Control": []string{"max-age=30, no-store"}})
	if !expiration.IsZero() {
		t.Fatalf("expected later no-store to disable caching, got %v", expiration)
	}

	expiration = clientMetadataCacheExpiration(http.Header{"Cache-Control": []string{"max-age=30, no-cache"}})
	if !expiration.IsZero() {
		t.Fatalf("expected later no-cache to disable caching, got %v", expiration)
	}

	expiration = clientMetadataCacheExpiration(http.Header{"Cache-Control": []string{"max-age=30", "no-store"}})
	if !expiration.IsZero() {
		t.Fatalf("expected no-store in second cache-control header to disable caching, got %v", expiration)
	}
}

func TestCacheClientMetadataEvictsOldestEntryAtLimit(t *testing.T) {
	t.Parallel()

	h := newTestCIMDHandler(nil)
	now := time.Now()
	for i := range clientMetadataCacheMaxEntries {
		clientID := "https://client.example/client-" + strconv.Itoa(i) + ".json"
		h.clientMetadataCache[clientID] = clientMetadataCacheEntry{
			client:     v1.OAuthClient{ObjectMeta: metav1.ObjectMeta{Name: clientID}},
			expiresAt:  now.Add(time.Hour),
			staleUntil: now.Add(time.Hour),
			cachedAt:   now.Add(time.Duration(i) * time.Second),
		}
	}

	const oldestClientID = "https://client.example/client-0.json"
	const newClientID = "https://client.example/new-client.json"
	h.cacheClientMetadata(newClientID, v1.OAuthClient{Name: newClientID}, clientMetadataCachePolicy{expiresAt: now.Add(time.Hour)})

	if len(h.clientMetadataCache) != clientMetadataCacheMaxEntries {
		t.Fatalf("expected cache size %d, got %d", clientMetadataCacheMaxEntries, len(h.clientMetadataCache))
	}
	if _, ok := h.clientMetadataCache[oldestClientID]; ok {
		t.Fatalf("expected oldest entry %q to be evicted", oldestClientID)
	}
	if _, ok := h.clientMetadataCache[newClientID]; !ok {
		t.Fatalf("expected new entry %q to be cached", newClientID)
	}
}

func TestResolveClientIDMetadataDocumentStaleIfError(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	const validBody = `{
		"client_id":"https://client.example/oauth/client.json",
		"client_name":"Example Client",
		"redirect_uris":["http://127.0.0.1:3000/callback"],
		"scope":"profile"
	}`

	for _, tt := range []struct {
		name        string
		headers     http.Header
		failResp    func() (*http.Response, error)
		expectFetch int
	}{
		{
			name:    "expired max-age falls back on timeout",
			headers: http.Header{"Content-Type": []string{"application/json"}, "Cache-Control": []string{"max-age=60"}},
			failResp: func() (*http.Response, error) {
				return nil, context.DeadlineExceeded
			},
			expectFetch: 2,
		},
		{
			name:    "no cache headers revalidates and falls back on 503",
			headers: http.Header{"Content-Type": []string{"application/json"}},
			failResp: func() (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader("upstream unavailable")),
				}, nil
			},
			expectFetch: 2,
		},
		{
			name:    "no-cache revalidates and falls back on body read timeout",
			headers: http.Header{"Content-Type": []string{"application/json"}, "Cache-Control": []string{"no-cache"}},
			failResp: func() (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       failingReadCloser{err: context.DeadlineExceeded},
				}, nil
			},
			expectFetch: 2,
		},
		{
			name:    "expired max-age falls back on 429",
			headers: http.Header{"Content-Type": []string{"application/json"}, "Cache-Control": []string{"max-age=60"}},
			failResp: func() (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader("rate limited")),
				}, nil
			},
			expectFetch: 2,
		},
		{
			name:    "expired max-age falls back on 408",
			headers: http.Header{"Content-Type": []string{"application/json"}, "Cache-Control": []string{"max-age=60"}},
			failResp: func() (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusRequestTimeout,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader("request timeout")),
				}, nil
			},
			expectFetch: 2,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var requests int
			h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     tt.headers,
						Body:       io.NopCloser(strings.NewReader(validBody)),
					}, nil
				}
				return tt.failResp()
			})

			client, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true)
			if err != nil {
				t.Fatalf("initial resolve: %v", err)
			}
			if client.Spec.Manifest.ClientName != "Example Client" {
				t.Fatalf("unexpected client name: %s", client.Spec.Manifest.ClientName)
			}

			// Force the entry past its fresh window while keeping it inside staleUntil.
			h.clientMetadataCacheLock.Lock()
			entry := h.clientMetadataCache[clientID]
			entry.expiresAt = time.Now().Add(-time.Minute)
			h.clientMetadataCache[clientID] = entry
			h.clientMetadataCacheLock.Unlock()

			staleClient, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true)
			if err != nil {
				t.Fatalf("expected stale fallback on transient error, got: %v", err)
			}
			if staleClient.Spec.Manifest.ClientName != "Example Client" {
				t.Fatalf("unexpected stale client name: %s", staleClient.Spec.Manifest.ClientName)
			}
			if requests != tt.expectFetch {
				t.Fatalf("expected %d fetches, got %d", tt.expectFetch, requests)
			}
		})
	}
}

func TestResolveClientIDMetadataDocumentPermanentErrorDoesNotUseStale(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	const validBody = `{
		"client_id":"https://client.example/oauth/client.json",
		"client_name":"Example Client",
		"redirect_uris":["http://127.0.0.1:3000/callback"],
		"scope":"profile"
	}`

	var requests int
	h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}, "Cache-Control": []string{"max-age=60"}},
				Body:       io.NopCloser(strings.NewReader(validBody)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("not found")),
		}, nil
	})

	if _, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true); err != nil {
		t.Fatalf("initial resolve: %v", err)
	}

	h.clientMetadataCacheLock.Lock()
	entry := h.clientMetadataCache[clientID]
	entry.expiresAt = time.Now().Add(-time.Minute)
	h.clientMetadataCache[clientID] = entry
	h.clientMetadataCacheLock.Unlock()

	_, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true)
	oauthErr, ok := errors.AsType[oauthError](err)
	if !ok || oauthErr.Code != ErrInvalidClient {
		t.Fatalf("expected invalid_client on 404, got %v", err)
	}

	// Stale entry should be evicted after permanent failure.
	if _, ok := h.getStaleClientMetadata(clientID); ok {
		t.Fatal("expected stale metadata to be evicted after 404")
	}
}

func TestResolveClientIDMetadataDocumentNoStoreAndColdCacheTransientError(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	const validBody = `{
		"client_id":"https://client.example/oauth/client.json",
		"client_name":"Example Client",
		"redirect_uris":["http://127.0.0.1:3000/callback"],
		"scope":"profile"
	}`

	var requests int
	h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}, "Cache-Control": []string{"no-store"}},
				Body:       io.NopCloser(strings.NewReader(validBody)),
			}, nil
		}
		return nil, context.DeadlineExceeded
	})

	if _, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true); err != nil {
		t.Fatalf("initial resolve: %v", err)
	}

	_, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true)
	oauthErr, ok := errors.AsType[oauthError](err)
	if !ok || oauthErr.Code != ErrTemporarilyUnavailable {
		t.Fatalf("expected temporarily_unavailable when no-store fetch times out, got %v", err)
	}
}

func TestTokenReturns503OnTransientCIMDFetchTimeout(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {"valid-refresh-token"},
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	err := h.token(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        req,
	})
	httpErr, ok := errors.AsType[*types.ErrHTTP](err)
	if !ok {
		t.Fatalf("expected *types.ErrHTTP, got %T (%v)", err, err)
	}
	if httpErr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected HTTP 503, got %d (%s)", httpErr.Code, httpErr.Message)
	}

	var payload oauthError
	if err := json.Unmarshal([]byte(httpErr.Message), &payload); err != nil {
		t.Fatalf("unmarshal oauth error payload: %v", err)
	}
	if payload.Code != ErrTemporarilyUnavailable {
		t.Fatalf("expected error code %q, got %q", ErrTemporarilyUnavailable, payload.Code)
	}
}

func TestResolveClientIDMetadataDocumentSSRFBlockedIsPermanent(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	const validBody = `{
		"client_id":"https://client.example/oauth/client.json",
		"client_name":"Example Client",
		"redirect_uris":["http://127.0.0.1:3000/callback"],
		"scope":"profile"
	}`

	var requests int
	h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}, "Cache-Control": []string{"max-age=60"}},
				Body:       io.NopCloser(strings.NewReader(validBody)),
			}, nil
		}
		// http.Client.Do wraps this in *url.Error, as the safehttp dialer's error would be.
		return nil, &safehttp.BlockedAddressError{}
	})

	if _, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true); err != nil {
		t.Fatalf("initial resolve: %v", err)
	}

	h.clientMetadataCacheLock.Lock()
	entry := h.clientMetadataCache[clientID]
	entry.expiresAt = time.Now().Add(-time.Minute)
	h.clientMetadataCache[clientID] = entry
	h.clientMetadataCacheLock.Unlock()

	_, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true)
	oauthErr, ok := errors.AsType[oauthError](err)
	if !ok || oauthErr.Code != ErrInvalidClient {
		t.Fatalf("expected invalid_client on SSRF-blocked fetch, got %v", err)
	}
	if _, ok := h.getStaleClientMetadata(clientID); ok {
		t.Fatal("expected stale metadata to be evicted after SSRF-blocked fetch")
	}
}

func TestTokenRefreshUsesStaleCIMDOnTransientFetchTimeout(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	const validBody = `{
		"client_id":"https://client.example/oauth/client.json",
		"client_name":"Example Client",
		"redirect_uris":["http://127.0.0.1:3000/callback"],
		"grant_types":["authorization_code","refresh_token"],
		"scope":"profile"
	}`

	var requests int
	h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			// No caching headers: every later request revalidates, as in #8726.
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(validBody)),
			}, nil
		}
		return nil, context.DeadlineExceeded
	})

	if _, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true); err != nil {
		t.Fatalf("initial resolve: %v", err)
	}

	// An empty refresh_token is rejected only after the client has been resolved,
	// so invalid_request proves the stale copy got the request into grant handling.
	form := url.Values{
		"grant_type": {"refresh_token"},
		"client_id":  {clientID},
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	err := h.token(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        req,
	})
	httpErr, ok := errors.AsType[*types.ErrHTTP](err)
	if !ok {
		t.Fatalf("expected *types.ErrHTTP, got %T (%v)", err, err)
	}
	var payload oauthError
	if err := json.Unmarshal([]byte(httpErr.Message), &payload); err != nil {
		t.Fatalf("unmarshal oauth error payload: %v", err)
	}
	if httpErr.Code != http.StatusBadRequest || payload.Code != ErrInvalidRequest {
		t.Fatalf("expected 400 invalid_request from refresh handling, got %d %s", httpErr.Code, httpErr.Message)
	}
	if requests != 2 {
		t.Fatalf("expected a revalidation attempt before falling back, got %d requests", requests)
	}
}

func TestResolveClientIDMetadataDocumentStaleFallbackScope(t *testing.T) {
	t.Parallel()

	const clientID = "https://client.example/oauth/client.json"
	for _, tt := range []struct {
		name       string
		body       string
		allowStale bool
	}{
		{
			name: "authorize path never uses stale metadata",
			body: `{
				"client_id":"https://client.example/oauth/client.json",
				"client_name":"Example Client",
				"redirect_uris":["http://127.0.0.1:3000/callback"]
			}`,
			allowStale: false,
		},
		{
			name: "private_key_jwt client never uses stale metadata",
			body: `{
				"client_id":"https://client.example/oauth/client.json",
				"client_name":"Example Client",
				"redirect_uris":["http://127.0.0.1:3000/callback"],
				"token_endpoint_auth_method":"private_key_jwt",
				"jwks":{"keys":[{"kty":"RSA","kid":"k","use":"sig","alg":"RS256","n":"sXchDaQebHnPiGvyDOAT4saGEUetSyo9MKLOoWFsueri23bOdgWp4Dy1WlUzewbgBHod5pcM9H95GQRV3JDXboIRROSBigeC5yjU1hGzHHyXss8UDprecbAYxknTcQkhslANGRUZmdTOQ5qTRsLAt6BTYuyvVRdhS8exSZEy_c4gs_7svlJJQ4H9_NxsiIoLwAEk7-Q3UXERGYw_75IDrGA84-lA_-Ct4eTlXHBIY2EaV7t7LjJaynVJCpkv4LKjTTAumiGUIuQhrNhZLuF_RJLqHpM2kgWFLU7-VTdL1VbC2tejvcI2BlMkEpk1BzBZI0KQB0GaDWFLN-aEAw3vRw","e":"AQAB"}]}
			}`,
			allowStale: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var requests int
			h := newTestCIMDHandler(func(*http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(tt.body)),
					}, nil
				}
				return nil, context.DeadlineExceeded
			})

			if _, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, true); err != nil {
				t.Fatalf("initial resolve: %v", err)
			}

			_, err := h.resolveClientIDMetadataDocument(t.Context(), clientID, tt.allowStale)
			oauthErr, ok := errors.AsType[oauthError](err)
			if !ok || oauthErr.Code != ErrTemporarilyUnavailable {
				t.Fatalf("expected temporarily_unavailable instead of stale metadata, got %v", err)
			}
		})
	}
}
