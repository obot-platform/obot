package mcpgateway

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/jwt/persistent"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestForwardPublicVMCPAnswersDeliveredFailureAsJSONRPCError(t *testing.T) {
	ctx := t.Context()
	gateway, _ := newHeadlessTestGatewayClient(t)
	tokens, err := persistent.NewTokenService("https://obot.example", gateway)
	require.NoError(t, err)
	require.NoError(t, tokens.EnsureJWK(ctx))

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	manager, err := tunnel.NewManager(ctx, "http://"+listener.Addr().String(), fake.NewClientBuilder().WithScheme(scheme.Scheme).Build(), tunnel.PeerConfig{})
	require.NoError(t, err)
	t.Cleanup(manager.Close)

	var executions atomic.Int32
	entered := make(chan struct{}, 1)
	owner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		executions.Add(1)
		entered <- struct{}{}
		<-r.Context().Done()
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tunnel/composite/register/{key}", manager.ServeCompositeRegistration)
	mux.HandleFunc("/mcp-connect-composite/{mcp_id}", func(w http.ResponseWriter, r *http.Request) {
		present, valid := manager.ConsumeCompositeOwnerRequest(r)
		if !present || !valid {
			http.Error(w, "invalid owner marker", http.StatusForbidden)
			return
		}
		owner.ServeHTTP(w, r)
	})
	server := httptest.NewUnstartedServer(mux)
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)

	instance := &v1.VMCPInstance{Name: "vmcpi1test"}
	key := tunnel.CompositeSessionKey(instance.Name)
	lifetime, stopOwner := context.WithCancel(context.Background())
	t.Cleanup(stopOwner)
	require.NoError(t, manager.ClaimCompositeSession(ctx, lifetime, key))

	h := &Handler{ctx: ctx, tokenService: tokens, tunnelManager: manager}
	vmcp := &v1.VMCP{Name: "vmcp1test", Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{DisplayName: "Test"}}}
	caller := &user.DefaultInfo{Name: "fixture", UID: "42", Groups: []string{types.GroupMCP, types.GroupAuthenticated}}
	request := httptest.NewRequest(http.MethodPost, "https://public.example/mcp-connect/vmcp1test", strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"write"}}`))
	request.SetPathValue("mcp_id", vmcp.Name)
	recorder := httptest.NewRecorder()

	go func() {
		<-entered
		stopOwner()
	}()
	require.NoError(t, h.forwardPublicVMCP(api.Context{Request: request, ResponseWriter: recorder, User: caller}, vmcp, instance))

	require.Equal(t, int32(1), executions.Load())
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "2.0", response.JSONRPC)
	require.JSONEq(t, "7", string(response.ID))
	require.NotNil(t, response.Error)
	require.Equal(t, jsonrpc.CodeInternalError, response.Error.Code)
	require.Contains(t, response.Error.Message, "may have run")
}
