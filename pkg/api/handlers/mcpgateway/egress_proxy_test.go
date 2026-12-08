package mcpgateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
)

// A remote server whose URL the address policy blocks is refused when the gateway dials it, not before. The client
// still gets the JSON-RPC error it got when the gateway checked the URL before proxying.
func TestProxyAnswersBlockedRemoteDestinationWithJSONRPCError(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	client := newMCPProxyTestStorage()
	handler := newSessionProxyTestHandlerWithOptions(t, client, upstream.URL, mcp.Options{DisallowLocalhostMCP: true})

	response := proxySessionTestRequest(t, handler, client, "42", "tools/call", "")

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var rpc struct {
		ID    int `json:"id"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &rpc), response.Body.String())
	require.Equal(t, 1, rpc.ID)
	require.NotNil(t, rpc.Error, response.Body.String())
	require.Equal(t, "failed to ensure server is deployed: MCP server URL must not be a localhost URL: "+upstream.URL, rpc.Error.Message)
	require.Zero(t, calls.Load(), "a blocked destination must not be reached")

	collector := handler.auditLogCollector.(*recordingProxyAuditCollector)
	collector.mu.Lock()
	defer collector.mu.Unlock()
	require.NotEmpty(t, collector.entries, "the refused request is audited")
	last := collector.entries[len(collector.entries)-1]
	require.Equal(t, http.StatusBadGateway, last.ResponseStatus)
	require.Contains(t, last.Error, "blocked loopback IP")
}

// The composite's hops to its components are neither audited nor hooked, so nothing buffers their request body. The
// transport closes it when the dial is refused, and the gateway must still be able to read the call it answers.
func TestProxyAnswersBlockedUnauditedRequestWithJSONRPCError(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	client := newMCPProxyTestStorage()
	handler := newSessionProxyTestHandlerWithOptions(t, client, upstream.URL, mcp.Options{DisallowLocalhostMCP: true})
	handler.auditLogCollector = nil

	response := proxySessionTestRequest(t, handler, client, "42", "initialize", "")

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var rpc struct {
		ID    int `json:"id"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &rpc), response.Body.String())
	require.Equal(t, 1, rpc.ID)
	require.NotNil(t, rpc.Error, response.Body.String())
	require.Equal(t, "failed to ensure server is deployed: MCP server URL must not be a localhost URL: "+upstream.URL, rpc.Error.Message)
	require.Zero(t, calls.Load(), "a blocked destination must not be reached")
}

// A request that isn't a JSON-RPC call is refused in plain text, which also never names the address the URL
// resolved to.
func TestProxyAnswersBlockedNonCallInPlainText(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	client := newMCPProxyTestStorage()
	handler := newSessionProxyTestHandlerWithOptions(t, client, upstream.URL, mcp.Options{DisallowLocalhostMCP: true})

	req := httptest.NewRequest(http.MethodGet, "https://obot.example/mcp-connect/sms1sessiontest", nil)
	req.SetPathValue("mcp_id", "sms1sessiontest")
	response := httptest.NewRecorder()
	require.NoError(t, handler.Proxy(api.Context{
		Request:        req,
		ResponseWriter: response,
		Storage:        client,
		APIBaseURL:     "https://obot.example/api",
		User:           &user.DefaultInfo{UID: "42", Groups: []string{types.GroupAuthenticated, types.GroupCompositeMCP}},
	}))

	require.Equal(t, http.StatusBadGateway, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), "MCP server URL must not be a localhost URL: "+upstream.URL)
	require.NotContains(t, response.Body.String(), "resolves to blocked")
	require.Zero(t, calls.Load(), "a blocked destination must not be reached")
}
