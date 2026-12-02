package mcpgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/mmmcp"
	"github.com/obot-platform/mmmcp/toolsearch"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	obotmcp "github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/stretchr/testify/require"
)

// Use real owner forwarding before the inspection/hook/audit pipeline, with
// independent catalog caches on either side of an upstream schema change.
func TestReplicaCatalogDriftUsesOwnerForInspection(t *testing.T) {
	var called atomic.Int32
	upstream := gomcp.NewServer(&gomcp.Implementation{Name: "records", Version: "test"}, nil)
	addTool := func(name string, changed bool) {
		schema := map[string]any{"type": "object"}
		if changed {
			schema["properties"] = map[string]any{"text": map[string]any{"type": "string"}}
		}
		upstream.AddTool(&gomcp.Tool{Name: name, InputSchema: schema}, func(context.Context, *gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
			called.Add(1)
			return &gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: "executed"}}}, nil
		})
	}
	addTool("write_record", false)
	addTool("read_record", false)
	upstreamHTTP := httptest.NewServer(gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return upstream }, &gomcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	t.Cleanup(upstreamHTTP.Close)
	serverConfig := obotmcp.ServerConfig{
		Runtime:       types.RuntimeVMCP,
		MCPServerName: "vmcpi1resolved",
		ToolSearch:    true,
		Components: []obotmcp.ComponentServer{{
			DisplayName: "records",
			URL:         upstreamHTTP.URL,
		}},
	}
	cfg := obotmcp.MMMCPConfig(serverConfig, nil)
	var inspected [2]atomic.Int32
	collectors := [2]*recordingProxyAuditCollector{new(recordingProxyAuditCollector), new(recordingProxyAuditCollector)}
	newReplica := func(index int) (*Handler, *httptest.Server) {
		t.Helper()
		replica, err := NewHandler(t.Context(), nil, nil, nil, nil, "", ":memory:", "", nil, nil, nil)
		require.NoError(t, err)
		mux := http.NewServeMux()
		frontend := httptest.NewServer(mux)
		t.Cleanup(frontend.Close)
		manager, err := tunnel.NewManager(t.Context(), frontend.URL, newMCPProxyTestStorage(), tunnel.PeerConfig{
			ID:               "replica-" + strconv.Itoa(index),
			Token:            "test-peer-token",
			ServiceName:      "obot",
			ServiceNamespace: "obot",
		})
		require.NoError(t, err)
		replica.tunnelManager = manager
		t.Cleanup(manager.Close)
		t.Cleanup(func() { require.NoError(t, replica.Close()) })
		mux.HandleFunc("GET /tunnel/composite/register/{key}", manager.ServeCompositeRegistration)
		mux.HandleFunc("GET "+tunnel.PeerConnectPath, manager.ServePeer)
		mux.HandleFunc("/mcp-connect/{mcp_id}", func(w http.ResponseWriter, r *http.Request) {
			// The owner marker must not substitute for the original caller's credentials.
			if r.Header.Get("Authorization") != "Bearer original-user" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			req := api.Context{Request: r, ResponseWriter: w}
			present, ownerLocal := replica.tunnelManager.ConsumeCompositeOwnerRequest(r)
			require.False(t, present && !ownerLocal)
			if replica.forwardToCompositeOwner(req, serverConfig, false, ownerLocal) {
				return
			}
			inspected[index].Add(1)
			audit, err := newProxyAudit(r, map[string]string{"mcpID": "vmcp1records", "userID": "42"}, collectors[index])
			require.NoError(t, err)
			resolved, err := replica.resolveGenericToolCall(r, cfg, "", nil, true)
			if err != nil && handleGenericToolCallError(req, audit, err) {
				return
			}
			require.NoError(t, err)
			require.NotNil(t, resolved)
			audit.entry.CallIdentifier = resolved.name
			selectors := types.MCPSelectors{{Method: "tools/call", Identifiers: []string{"write_record"}}}
			chain := newGuardrailChain(t, types.MCPGuardrailActionBlock, selectors, func(input obotmcp.SessionMessageHook, _ string) (obotmcp.SessionMessageHook, bool, error) {
				return obotmcp.SessionMessageHook{Accept: r.URL.Query().Get("policy") != "block", Message: input.Message, Reason: "tool policy"}, true, nil
			})
			processor, err := newHookProcessor(r, chain.runner, chain.hooks, chain.servers, audit, nil, resolved, chain.guardrails)
			require.NoError(t, err)
			audit.recordRequest()
			if body, blocked, hookErr := processor.blockedRequest(); blocked {
				audit.recordBlockedRequest(body, hookErr)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(body)
				return
			}
			// Execution independently validates the original reference on the owner.
			result := httptest.NewRecorder()
			replica.composite.HTTPHandler().ServeHTTP(result, r.WithContext(mmmcp.ContextWithConfig(r.Context(), cfg)))
			resp := result.Result()
			defer resp.Body.Close()
			require.NoError(t, processor.filterResponse(resp))
			require.NoError(t, audit.wrapResponse(resp))
			response, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			maps.Copy(w.Header(), resp.Header)
			w.WriteHeader(resp.StatusCode)
			_, err = w.Write(response)
			require.NoError(t, err)
		})
		return replica, frontend
	}
	search := func(replica *Handler, name string) toolsearch.Hit {
		t.Helper()
		query, err := json.Marshal(map[string]any{"query": name, "limit": 1})
		require.NoError(t, err)
		result, ok, err := replica.composite.ResolveToolCall(t.Context(), cfg, toolsearch.SearchToolName, query)
		require.NoError(t, err)
		require.True(t, ok)
		require.NotNil(t, result.Result)
		require.False(t, result.Result.IsError)
		found, ok := result.Result.StructuredContent.(toolsearch.Results)
		require.True(t, ok)
		require.Len(t, found.Tools, 1)
		require.Equal(t, name, found.Tools[0].Reference.Name)
		return found.Tools[0]
	}
	// Warm ingress first; owner discovers the changed write schema later.
	ingress, ingressHTTP := newReplica(0)
	original := search(ingress, "write_record")
	addTool("write_record", true)
	owner, ownerHTTP := newReplica(1)
	fresh := search(owner, "write_record")
	require.NotEqual(t, original.Revision, fresh.Revision)
	read := search(owner, "read_record")
	key := compositeSessionKey(serverConfig)
	require.NoError(t, owner.tunnelManager.ClaimCompositeSession(t.Context(), t.Context(), key))
	owner.tunnelManager.ReconcilePeers(map[string]string{ingress.tunnelManager.ID: strings.Replace(ingressHTTP.URL, "http://", "ws://", 1) + tunnel.PeerConnectPath})
	ingress.tunnelManager.ReconcilePeers(map[string]string{owner.tunnelManager.ID: strings.Replace(ownerHTTP.URL, "http://", "ws://", 1) + tunnel.PeerConnectPath})
	require.Eventually(t, func() bool { return ingress.tunnelManager.HasCompositeSession(key) }, 10*time.Second, 10*time.Millisecond)

	for _, test := range []struct {
		name       string
		hit        toolsearch.Hit
		policy     string
		text       string
		wantResult string
		wantCalls  int32
	}{
		{
			name:       "fresh owner reference",
			hit:        fresh,
			wantResult: "executed",
			wantCalls:  1,
		},
		{
			name:       "stale owner reference",
			hit:        original,
			wantResult: "STALE_TOOL_REFERENCE",
		},
		{
			name:       "tool-specific policy",
			hit:        fresh,
			policy:     "block",
			wantResult: "tool policy",
		},
		{
			name:       "tool-specific guardrail",
			hit:        fresh,
			text:       testSecret,
			wantResult: "AWS_ACCESS_KEY_ID detected",
		},
		{
			name:       "unchanged tool",
			hit:        read,
			policy:     "block",
			wantResult: "executed",
			wantCalls:  1,
		},
		{
			name:       "repeated owner search still works",
			hit:        fresh,
			wantResult: "executed",
			wantCalls:  1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"jsonrpc": "2.0", "id": 7, "method": "tools/call",
				"params": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientCapabilities": map[string]any{}}, "name": toolsearch.CallToolName, "arguments": toolsearch.CallArguments{
					Name:      test.hit.Reference.Name,
					Revision:  test.hit.Revision,
					Arguments: json.RawMessage(`{"text":"` + test.text + `"}`),
				}},
			})
			require.NoError(t, err)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ingressHTTP.URL+"/mcp-connect/vmcp1alias?policy="+test.policy, bytes.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer original-user")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("MCP-Protocol-Version", "2026-07-28")
			req.Header.Set("Mcp-Method", "tools/call")
			req.Header.Set("Mcp-Name", toolsearch.CallToolName)
			before := called.Load()
			inspectionsBefore := inspected[1].Load()
			collectors[1].mu.Lock()
			entriesBefore := len(collectors[1].entries)
			collectors[1].mu.Unlock()
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			response, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode, string(response))
			require.Contains(t, string(response), test.wantResult)
			require.Equal(t, before+test.wantCalls, called.Load(), "stale or blocked calls must never execute")
			require.Zero(t, inspected[0].Load(), "ingress must forward before inspecting its old catalog")
			require.Equal(t, inspectionsBefore+1, inspected[1].Load())
			collectors[0].mu.Lock()
			ingressEntries := len(collectors[0].entries)
			collectors[0].mu.Unlock()
			require.Zero(t, ingressEntries, "audit must only run once, on the owner")
			collectors[1].mu.Lock()
			entries := slices.Clone(collectors[1].entries)
			collectors[1].mu.Unlock()
			require.Len(t, entries, entriesBefore+2)
			entry := entries[len(entries)-2]
			require.Equal(t, "42", entry.Subject)
			require.Equal(t, "7", entry.RequestID)
			if test.hit.Revision == fresh.Revision || test.hit.Reference.Name == "read_record" {
				require.Equal(t, test.hit.Reference.Name, entry.CallIdentifier)
			}
			// Re-searching the owner keeps issuing this revision; ingress stays old.
			require.Equal(t, fresh.Revision, search(owner, "write_record").Revision)
			require.Equal(t, original.Revision, search(ingress, "write_record").Revision)
		})
	}
}

func TestPublicVMCPRejectsForgedOwnerMarker(t *testing.T) {
	req := mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`)
	req.Header.Set("X-Obot-MCP-Composite-Owner", "forged")
	w := httptest.NewRecorder()
	handler := &Handler{}
	// No user or session manager is supplied: reject before configuration lookup.
	require.NoError(t, handler.Proxy(api.Context{Request: req, ResponseWriter: w}))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Empty(t, req.Header.Get("X-Obot-MCP-Composite-Owner"))
	// Component gateways retain their existing routing and inspection behavior.
	require.False(t, handler.forwardToCompositeOwner(api.Context{Request: req, ResponseWriter: w}, obotmcp.ServerConfig{Runtime: types.RuntimeRemote}, false, false))
}

func TestVMCPWithoutTunnelManagerReturnsUnavailable(t *testing.T) {
	for _, toolSearch := range []bool{false, true} {
		for _, internal := range []bool{false, true} {
			req := mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`)
			w := httptest.NewRecorder()
			handler := &Handler{ctx: t.Context()}
			handled := handler.forwardToCompositeOwner(api.Context{Request: req, ResponseWriter: w}, obotmcp.ServerConfig{
				Runtime:       types.RuntimeVMCP,
				MCPServerName: "vmcpi1test",
				ToolSearch:    toolSearch,
			}, internal, false)
			require.Equal(t, internal || toolSearch, handled, "internal=%t toolSearch=%t", internal, toolSearch)
			if handled {
				require.Equal(t, http.StatusServiceUnavailable, w.Code)
				require.Contains(t, w.Body.String(), "composite owner is unavailable")
			}
		}
	}
}
