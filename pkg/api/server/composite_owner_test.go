package server

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authn"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/server/ratelimiter"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestCompositeOwnerForwardingOnlySpendsOneRateLimitToken(t *testing.T) {
	vmcp := &v1.VMCP{
		Name:      "vmcp1test",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			UserID: "42",
			Manifest: types.VMCPManifest{
				Components: []types.VMCPComponent{{ID: "component"}},
			},
		},
	}
	storage := fake.NewClientBuilder().WithScheme(storagescheme.Scheme).WithObjects(vmcp).Build()
	mux := http.NewServeMux()
	frontend := httptest.NewServer(mux)
	t.Cleanup(frontend.Close)
	manager, err := tunnel.NewManager(t.Context(), frontend.URL, storage, tunnel.PeerConfig{})
	require.NoError(t, err)
	t.Cleanup(manager.Close)
	mux.HandleFunc("GET /tunnel/composite/register/{key}", manager.ServeCompositeRegistration)
	key := tunnel.CompositeSessionKey(vmcp.Name)
	require.NoError(t, manager.ClaimCompositeSession(t.Context(), t.Context(), key))

	limiter, err := ratelimiter.New(ratelimiter.Options{AuthenticatedRateLimit: 1, UnauthenticatedRateLimit: 1})
	require.NoError(t, err)
	var authenticated, handled atomic.Int32
	s := &Server{
		authenticator: authn.NewAuthenticator(authenticator.RequestFunc(func(r *http.Request) (*authenticator.Response, bool, error) {
			authenticated.Add(1)
			if r.Header.Get("Authorization") != "Bearer original-user" {
				return nil, false, errors.New("invalid credentials")
			}
			uid := "42"
			if r.Header.Get("X-Test-Other-User") != "" {
				uid = "43"
			}
			return &authenticator.Response{User: &user.DefaultInfo{UID: uid, Groups: []string{types.GroupMCP, types.GroupAuthenticated}}}, true, nil
		})),
		authorizer:    authz.NewAuthorizer(nil, storage, storage, false, nil, nil, nil),
		rateLimiter:   limiter,
		tunnelManager: manager,
	}
	mux.HandleFunc("/mcp-connect/{mcp_id}", s.Wrap(func(req api.Context) error {
		handled.Add(1)
		present, valid := manager.ConsumeCompositeOwnerRequest(req.Request)
		if present {
			require.True(t, valid)
			req.WriteHeader(http.StatusNoContent)
			return nil
		}
		return manager.ForwardComposite(req.ResponseWriter, req.Request, key, vmcp.Name)
	}))
	do := func(path, marker, bearer string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, frontend.URL+path, strings.NewReader(`{}`))
		require.NoError(t, err)
		req.Header.Set("Authorization", bearer)
		if marker != "" {
			req.Header.Set("X-Obot-MCP-Composite-Owner", marker)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		t.Logf("%s: status=%d body=%s", path, resp.StatusCode, body)
		return resp.StatusCode
	}
	path := "/mcp-connect/" + vmcp.Name
	// A single-replica install uses the same bucket on both HTTP hops.
	require.Equal(t, http.StatusNoContent, do(path, "", "Bearer original-user"))
	require.Equal(t, int32(2), authenticated.Load(), "both hops must still authenticate the caller")
	require.Equal(t, int32(2), handled.Load())
	require.Equal(t, http.StatusTooManyRequests, do(path, "", "Bearer original-user"), "the next public request must spend another token")
	require.Equal(t, http.StatusTooManyRequests, do(path, "forged", "Bearer original-user"), "a header alone must not bypass the limit")

	_, capability := manager.BridgeAuthorization()
	// Even the valid capability may exempt only the MCP owner forwarding path.
	mux.HandleFunc("/other", s.Wrap(func(api.Context) error { t.Fatal("non-MCP request bypassed its rate limit"); return nil }))
	require.Equal(t, http.StatusTooManyRequests, do("/other", capability, "Bearer original-user"))
	require.Equal(t, http.StatusUnauthorized, do(path, capability, "Bearer invalid"), "the owner capability must not replace caller authentication")

	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.Header.Set("Authorization", "Bearer original-user")
	req.Header.Set("X-Test-Other-User", "true")
	w := httptest.NewRecorder()
	require.NoError(t, manager.ForwardComposite(w, req, key, vmcp.Name))
	require.Equal(t, http.StatusForbidden, w.Code, "owner-forwarded requests must still enforce vMCP access")
	require.Equal(t, int32(2), handled.Load(), "denied requests must not reach the MCP handler")
}
