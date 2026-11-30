package mcpgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/mcp/auditlogs"
	"k8s.io/apiserver/pkg/authentication/user"
)

// authorizeMessage authorizes message, parsing its action as filterRequest does.
func (h *hookProcessor) authorizeMessage(message mcp.Message, origin hookOrigin) hookResult {
	return h.authorize(message, parseMCPHookAction(message, false), origin)
}

// evaluateMessage evaluates hook for message, parsing its action as filterRequest does.
func (h *hookProcessor) evaluateMessage(ctx context.Context, hook *mcp.AuthorizationHook, message mcp.Message) (hookStatus, error) {
	prepared, err := h.authorizer.prepare(message, parseMCPHookAction(message, false))
	return h.evaluate(ctx, hook, message, prepared, err)
}

func actionProperties(message mcp.Message) (map[string]any, error) {
	action := parseMCPHookAction(message, false)
	return action.properties, action.err
}

func testAuthorizer() *hookAuthorizer {
	return &hookAuthorizer{
		subject:   authorizationEntity{Type: "user", ID: "user-1", Properties: map[string]any{"username": "alice"}},
		resource:  authorizationEntity{Type: "mcp-server", ID: "crm-server"},
		authority: "https://obot.example",
	}
}

func authorizationHook(filterID string) *mcp.AuthorizationHook {
	return &mcp.AuthorizationHook{FilterID: filterID, Name: "Policy " + filterID, Target: filterID + "/authorize"}
}

// decide answers every authorization request with an AuthZEN decision.
func decide(decision bool) func(json.RawMessage, string) (*mcp.AuthorizationDecision, error) {
	return func(json.RawMessage, string) (*mcp.AuthorizationDecision, error) {
		return &mcp.AuthorizationDecision{Decision: &decision}, nil
	}
}

func TestAuthorizationDecisions(t *testing.T) {
	for _, tt := range []struct {
		name         string
		authorize    func(json.RawMessage, string) (*mcp.AuthorizationDecision, error)
		wantHTTP     int
		wantDecision string
	}{
		{
			name:         "allow",
			authorize:    decide(true),
			wantHTTP:     http.StatusOK,
			wantDecision: "allow",
		},
		{
			name:         "deny",
			authorize:    decide(false),
			wantHTTP:     http.StatusForbidden,
			wantDecision: "deny",
		},
		{
			name: "tool error",
			authorize: func(json.RawMessage, string) (*mcp.AuthorizationDecision, error) {
				return nil, errors.New("authorization hook returned no decision")
			},
			wantHTTP:     http.StatusServiceUnavailable,
			wantDecision: "error",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &scriptedMCPHookRunner{authorize: tt.authorize}
			hooks := mcp.Hooks{
				{Name: "*", Targets: []mcp.HookTarget{{Target: "content/first"}}},
				{Name: "*", Authorization: authorizationHook("filter-1")},
				{Name: "*", Authorization: authorizationHook("filter-1")},
			}
			processor, err := newHookProcessor(mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"get_customer"}}`), runner, hooks, nil, nil, nil, nil, nil, testAuthorizer())
			if err != nil {
				t.Fatal(err)
			}
			body, blocked, blockErr := processor.blockedRequest()
			if hookHTTPStatus(blockErr) != tt.wantHTTP || blocked != (tt.wantHTTP != http.StatusOK) {
				t.Fatalf("blocked=%v status=%d error=%v", blocked, hookHTTPStatus(blockErr), blockErr)
			}
			if calls := runner.authorizationCalls(); len(calls) != 1 || calls[0].target != "filter-1/authorize" {
				t.Fatalf("calls=%+v; overlapping selectors must deduplicate", calls)
			}
			if blocked {
				if runner.callCount() != 0 {
					t.Fatal("content ran before authorization")
				}
				var response mcp.Message
				if json.Unmarshal(body, &response) != nil || response.ID != float64(7) {
					t.Fatalf("lost request id: %s", body)
				}
			} else if runner.callCount() != 1 {
				t.Fatal("content not invoked after allow")
			}

			status, _ := processor.evaluateMessage(t.Context(), hooks[1].Authorization, mcp.Message{Method: "tools/list"})
			var entry auditlogs.MCPAuditLog
			appendAuditHookStatuses(&entry, []hookStatus{status})
			audit := entry.WebhookStatuses[0]
			if audit.Status != tt.wantDecision || audit.Type != "authorization" || audit.FilterID != "filter-1" || audit.Name != "Policy filter-1" || audit.EvaluationID == "" || audit.DurationMS < 1 {
				t.Fatalf("incomplete audit status: %+v", audit)
			}
		})
	}
}

// TestAuthorizationRequest checks the request an authorization filter receives: an AuthZEN
// evaluation request with Obot's details in the entities' properties and in context, including
// the whole MCP request.
func TestAuthorizationRequest(t *testing.T) {
	runner := new(scriptedMCPHookRunner)
	handler := &Handler{serverURL: "https://obot.example"}
	caller := &user.DefaultInfo{UID: "user-1", Name: "alice", Extra: map[string][]string{
		"email":                {"alice@example.com"},
		"auth_provider_groups": {"engineering"},
		"obot_groups":          {"admin"},
		"auth_provider_name":   {"github-auth-provider"},
	}}
	server := mcp.ServerConfig{
		Runtime:             types.RuntimeVMCP,
		MCPServerName:       "vmcpi-user1",
		MCPCatalogName:      "default",
		MCPCatalogEntryName: "crm-entry",
		AuditLogMetadata:    map[string]string{"mcpID": "vmcp-crm"},
	}
	processor := &hookProcessor{
		ctx:        t.Context(),
		runner:     runner,
		authorizer: handler.authorizer(api.Context{User: caller}, server),
		hooks:      mcp.Hooks{{Name: "*", Authorization: authorizationHook("f1")}},
	}
	raw := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_customer","arguments":{"id":"42"}}}`
	var message mcp.Message
	if err := json.Unmarshal([]byte(raw), &message); err != nil {
		t.Fatal(err)
	}
	if result := processor.authorizeMessage(message, hookOriginClient); result.err != nil {
		t.Fatal(result.err)
	}
	calls := runner.authorizationCalls()
	if len(calls) != 1 {
		t.Fatalf("calls=%d", len(calls))
	}
	var sent map[string]any
	if err := json.Unmarshal(calls[0].request, &sent); err != nil {
		t.Fatal(err)
	}
	evaluationID := sent["context"].(map[string]any)["evaluationId"]
	want := map[string]any{
		"subject": map[string]any{"type": "user", "id": "user-1", "properties": map[string]any{
			"username": "alice", "email": "alice@example.com", "groups": []any{"engineering"}, "roles": []any{"admin"}, "authProvider": "github-auth-provider",
		}},
		"action": map[string]any{"name": "tools/call", "properties": map[string]any{"tool": "get_customer"}},
		// A vMCP is one resource, the ID its filters attach to, with each user's connection beside it.
		"resource": map[string]any{"type": "mcp-server", "id": "vmcp-crm", "properties": map[string]any{
			"runtime": "vmcp", "connectionId": "vmcpi-user1", "catalogId": "default", "catalogEntryId": "crm-entry",
		}},
		"context": map[string]any{
			"version":      float64(1),
			"evaluationId": evaluationID,
			"authority":    "https://obot.example",
			"request": map[string]any{"jsonrpc": "2.0", "id": float64(3), "method": "tools/call", "params": map[string]any{
				"name": "get_customer", "arguments": map[string]any{"id": "42"},
			}},
		},
	}
	if evaluationID == "" || !reflect.DeepEqual(sent, want) {
		got, _ := json.MarshalIndent(sent, "", "  ")
		t.Fatalf("authorization request:\n%s", got)
	}
}

func TestAuthorizationResourceIDs(t *testing.T) {
	for _, tt := range []struct {
		name           string
		server         mcp.ServerConfig
		wantResource   string
		wantConnection string
	}{
		{
			name: "vMCP",
			server: mcp.ServerConfig{
				Runtime:          types.RuntimeVMCP,
				MCPServerName:    "vmcpi-user1",
				AuditLogMetadata: map[string]string{"mcpID": "vmcp-crm"},
			},
			wantResource:   "vmcp-crm",
			wantConnection: "vmcpi-user1",
		},
		{
			name: "MCP server",
			server: mcp.ServerConfig{
				Runtime:          types.RuntimeRemote,
				MCPServerName:    "ms1-crm",
				AuditLogMetadata: map[string]string{"mcpID": "ms1-crm"},
			},
			wantResource: "ms1-crm",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resource, connection := authorizationResourceIDs(tt.server)
			if resource != tt.wantResource || connection != tt.wantConnection {
				t.Fatalf("resource=%q connection=%q", resource, connection)
			}
		})
	}
}

func TestAuthorizationScopeAndFailures(t *testing.T) {
	runner := new(scriptedMCPHookRunner)
	p := &hookProcessor{ctx: t.Context(), runner: runner, authorizer: testAuthorizer(), hooks: mcp.Hooks{{Name: "tools/call", Params: map[string]string{"name": "get_customer"}, Authorization: authorizationHook("f1")}}}
	message := mcp.Message{ID: 1, Method: "tools/call", Params: json.RawMessage(`{"name":"get_customer"}`)}
	if result := p.authorizeMessage(message, hookOriginServer); len(result.statuses) != 0 {
		t.Fatal("server message authorized")
	}
	message.ID = nil
	if result := p.authorizeMessage(message, hookOriginClient); len(result.statuses) != 0 {
		t.Fatal("notification authorized")
	}
	message.ID = 1
	message.Params = json.RawMessage(`{"name":"other"}`)
	if result := p.authorizeMessage(message, hookOriginClient); len(result.statuses) != 0 {
		t.Fatal("selector ignored")
	}
	if len(runner.authorizationCalls()) != 0 {
		t.Fatal("authorization filter called out of scope")
	}

	// Without a subject, a resource or a runner there is no decision, and the request is refused.
	message.Params = json.RawMessage(`{"name":"get_customer"}`)
	for name, processor := range map[string]*hookProcessor{
		"no subject": {ctx: t.Context(), runner: runner, authorizer: &hookAuthorizer{resource: authorizationEntity{ID: "crm"}}, hooks: p.hooks},
		"no runner":  {ctx: t.Context(), authorizer: testAuthorizer(), hooks: p.hooks},
	} {
		if result := processor.authorizeMessage(message, hookOriginClient); hookHTTPStatus(result.err) != http.StatusServiceUnavailable {
			t.Fatalf("%s: %v", name, result.err)
		}
	}
	if len(runner.authorizationCalls()) != 0 {
		t.Fatal("called an authorization filter without a subject")
	}
}

// TestAuthorizationWithoutRunnerFailsClosed checks that a gateway with no hook runner refuses
// requests an authorization filter selects rather than skipping the filter.
func TestAuthorizationWithoutRunnerFailsClosed(t *testing.T) {
	hooks := mcp.Hooks{{Name: "*", Authorization: authorizationHook("f1")}}
	processor, err := newHookProcessor(mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), nil, hooks, nil, nil, nil, nil, nil, testAuthorizer())
	if err != nil {
		t.Fatal(err)
	}
	if _, blocked, blockErr := processor.blockedRequest(); !blocked || hookHTTPStatus(blockErr) != http.StatusServiceUnavailable {
		t.Fatalf("missing runner silently disabled authorization: %v", blockErr)
	}
}

func TestAuthorizationCancellation(t *testing.T) {
	runner := &scriptedMCPHookRunner{authorize: func(json.RawMessage, string) (*mcp.AuthorizationDecision, error) {
		return nil, context.Canceled
	}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	processor := &hookProcessor{ctx: ctx, runner: runner, authorizer: testAuthorizer()}
	status, err := processor.evaluateMessage(ctx, authorizationHook("f1"), mcp.Message{Method: "tools/list"})
	if hookHTTPStatus(err) != http.StatusServiceUnavailable || status.status != "error" {
		t.Fatalf("cancellation permitted request: %v", err)
	}
}

func TestAuthorizationDenyResponse(t *testing.T) {
	const adminDetail = "rule crm/eu-data-residency matched user 4711"
	long := strings.Repeat("é", 400) // 800 bytes, cut on a rune boundary
	for _, tt := range []struct {
		name          string
		decision      mcp.AuthorizationDecision
		webhook       bool
		wantHTTP      int
		wantMessage   string
		wantStatusMsg string
		wantAdmin     string
		wantContext   bool
	}{
		{
			name:        "bare deny",
			decision:    mcp.AuthorizationDecision{Decision: new(false)},
			wantHTTP:    http.StatusForbidden,
			wantMessage: "Request denied by authorization policy",
		},
		{
			name: "deny with reasons and context",
			decision: mcp.AuthorizationDecision{
				Decision: new(false),
				Context:  json.RawMessage(`{"reason_user":"Accounts in the EU region can only be read by the EU sales team.","reason_admin":"` + adminDetail + `","policy":"crm/eu"}`),
			},
			wantHTTP:      http.StatusForbidden,
			wantMessage:   "Request denied by authorization policy: Accounts in the EU region can only be read by the EU sales team.",
			wantStatusMsg: "Accounts in the EU region can only be read by the EU sales team.",
			wantAdmin:     adminDetail,
			wantContext:   true,
		},
		{
			name: "language-tagged reasons",
			decision: mcp.AuthorizationDecision{
				Decision: new(false),
				Context:  json.RawMessage(`{"reason_user":{"es-403":"No","en-403":"Quota used up. Try again in 30 seconds."},"reason_admin":{"en":"` + adminDetail + `"}}`),
			},
			wantHTTP:      http.StatusForbidden,
			wantMessage:   "Request denied by authorization policy: Quota used up. Try again in 30 seconds.",
			wantStatusMsg: "Quota used up. Try again in 30 seconds.",
			wantAdmin:     adminDetail,
			wantContext:   true,
		},
		{
			name:          "reason is made plain",
			decision:      mcp.AuthorizationDecision{Decision: new(false), Context: json.RawMessage(`{"reason_user":"line one\nline\u202e two\u0007"}`)},
			wantHTTP:      http.StatusForbidden,
			wantMessage:   "Request denied by authorization policy: line one line two",
			wantStatusMsg: "line one line two",
			wantContext:   true,
		},
		{
			name:          "long reason is cut",
			decision:      mcp.AuthorizationDecision{Decision: new(false), Context: json.RawMessage(`{"reason_user":"` + long + `"}`)},
			wantHTTP:      http.StatusForbidden,
			wantMessage:   "Request denied by authorization policy: " + strings.Repeat("é", 254) + "…",
			wantStatusMsg: strings.Repeat("é", 254) + "…",
			wantContext:   true,
		},
		{
			name:        "non-object context is not stored",
			decision:    mcp.AuthorizationDecision{Decision: new(false), Context: json.RawMessage(`"private detail"`)},
			wantHTTP:    http.StatusForbidden,
			wantMessage: "Request denied by authorization policy",
		},
		{
			// A tool must answer in AuthZEN; the webhook converter's accept is only read from it.
			name:      "a tool without an AuthZEN decision is a failure",
			decision:  mcp.AuthorizationDecision{Accept: new(true)},
			wantHTTP:  http.StatusServiceUnavailable,
			wantAdmin: "the authorization tool returned no AuthZEN decision",
		},
		{
			// The webhook converter's reason is the webhook's response body: it goes to admins,
			// and the caller is told only that the policy denied the request.
			name:        "webhook reason is for admins",
			decision:    mcp.AuthorizationDecision{Accept: new(false), Reason: "Webhook returned error: 403 " + adminDetail},
			webhook:     true,
			wantHTTP:    http.StatusForbidden,
			wantMessage: "Request denied by authorization policy",
			wantAdmin:   "Webhook returned error: 403 " + adminDetail,
		},
		{
			name:     "webhook allow records no reason",
			decision: mcp.AuthorizationDecision{Accept: new(true), Reason: "Message accepted by webhook"},
			webhook:  true,
			wantHTTP: http.StatusOK,
		},
		{
			name:        "allow keeps its context and admin reason, but no caller reason",
			decision:    mcp.AuthorizationDecision{Decision: new(true), Context: json.RawMessage(`{"reason_user":"not shown","reason_admin":"rule r1","policy":"crm/eu"}`)},
			wantHTTP:    http.StatusOK,
			wantAdmin:   "rule r1",
			wantContext: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &scriptedMCPHookRunner{authorize: func(json.RawMessage, string) (*mcp.AuthorizationDecision, error) {
				decision := tt.decision
				return &decision, nil
			}}
			hook := authorizationHook("f1")
			hook.Webhook = tt.webhook
			processor, err := newHookProcessor(mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo"}}`), runner,
				mcp.Hooks{{Name: "*", Authorization: hook}}, nil, nil, nil, nil, nil, testAuthorizer())
			if err != nil {
				t.Fatal(err)
			}
			body, blocked, blockErr := processor.blockedRequest()
			if hookHTTPStatus(blockErr) != tt.wantHTTP || blocked != (tt.wantHTTP != http.StatusOK) {
				t.Fatalf("status=%d blocked=%v", hookHTTPStatus(blockErr), blocked)
			}
			status, _ := processor.evaluateMessage(t.Context(), hook, mcp.Message{JSONRPC: "2.0", ID: float64(7), Method: "tools/call", Params: json.RawMessage(`{"name":"echo"}`)})
			if (len(status.authorizationContext) > 0) != tt.wantContext || status.adminReason != tt.wantAdmin || status.message != tt.wantStatusMsg {
				t.Fatalf("status=%+v", status)
			}
			if !blocked || hookHTTPStatus(blockErr) != http.StatusForbidden {
				return
			}
			var message mcp.Message
			if err := json.Unmarshal(body, &message); err != nil {
				t.Fatal(err)
			}
			if message.ID != float64(7) || message.Error.Message != tt.wantMessage || len(message.Error.Data) != 0 {
				t.Fatalf("body=%s", body)
			}
			if strings.Contains(string(body), adminDetail) || strings.Contains(string(body), "crm/eu") {
				t.Fatalf("leaked admin reason or context: %s", body)
			}
		})
	}
}

func TestAuthorizationActionProperties(t *testing.T) {
	for _, tt := range []struct {
		method string
		params string
		want   map[string]any
	}{
		{
			method: "tools/call",
			params: `{"name":"echo","arguments":{"secret":"private"},"_meta":{"tool":"spoofed"}}`,
			want:   map[string]any{"tool": "echo"},
		},
		{
			method: "prompts/get",
			params: `{"name":"summarize","arguments":{"secret":"private"}}`,
			want:   map[string]any{"prompt": "summarize"},
		},
		{
			method: "resources/read",
			params: `{"uri":"crm://customer/1"}`,
			want:   map[string]any{"uri": "crm://customer/1"},
		},
		{
			method: "resources/subscribe",
			params: `{"uri":"crm://customer/1"}`,
			want:   map[string]any{"uri": "crm://customer/1"},
		},
		{
			method: "resources/unsubscribe",
			params: `{"uri":"crm://customer/1"}`,
			want:   map[string]any{"uri": "crm://customer/1"},
		},
		{
			method: "completion/complete",
			params: `{"ref":{"type":"ref/prompt","name":"summarize","uri":"private"},"argument":{"name":"style","value":"private"},"context":{"arguments":{"private":"value"}}}`,
			want:   map[string]any{"ref": map[string]string{"type": "ref/prompt", "name": "summarize"}, "argument": "style"},
		},
		{
			method: "completion/complete",
			params: `{"ref":{"type":"ref/resource","uri":"crm://customers/{id}","name":"private"},"argument":{"name":"id","value":"private"}}`,
			want:   map[string]any{"ref": map[string]string{"type": "ref/resource", "uri": "crm://customers/{id}"}, "argument": "id"},
		},
	} {
		t.Run(tt.method, func(t *testing.T) {
			got, err := actionProperties(mcp.Message{Method: tt.method, Params: json.RawMessage(tt.params)})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %#v, want %#v", got, tt.want)
			}
		})
	}
	for _, method := range []string{"tools/list", "prompts/list", "resources/list", "resources/templates/list", "initialize", "ping", "unknown/method"} {
		t.Run(method, func(t *testing.T) {
			properties, err := actionProperties(mcp.Message{Method: method, Params: json.RawMessage(`{"name":"private","uri":"private"}`)})
			if err != nil || len(properties) != 0 {
				t.Fatalf("unexpected action properties: %v err=%v", properties, err)
			}
		})
	}
}

func TestAuthorizationInvalidSelectorNeverCalls(t *testing.T) {
	runner := new(scriptedMCPHookRunner)
	processor := &hookProcessor{ctx: t.Context(), runner: runner, authorizer: testAuthorizer()}
	for _, params := range []string{`{}`, `{"name":123}`, `{"name":null}`} {
		status, err := processor.evaluateMessage(t.Context(), authorizationHook("f1"), mcp.Message{Method: "tools/call", Params: json.RawMessage(params)})
		if hookHTTPStatus(err) != http.StatusServiceUnavailable || status.status != "error" {
			t.Fatalf("params=%s status=%+v err=%v", params, status, err)
		}
	}
	if len(runner.authorizationCalls()) != 0 {
		t.Fatal("sent an incomplete action to an authorization filter")
	}
}

func TestAuthorizationIgnoresUnrelatedParams(t *testing.T) {
	for _, tt := range []struct {
		method     string
		params     string
		identifier string
		key        string
	}{
		{
			method:     "tools/call",
			params:     `{"name":"blocked-tool","arguments":{},"uri":123,"ref":false,"argument":[]}`,
			identifier: "blocked-tool",
			key:        "tool",
		},
		{
			method:     "resources/read",
			params:     `{"uri":"crm://blocked","name":123,"ref":false}`,
			identifier: "crm://blocked",
			key:        "uri",
		},
	} {
		t.Run(tt.method, func(t *testing.T) {
			runner := &scriptedMCPHookRunner{authorize: func(request json.RawMessage, _ string) (*mcp.AuthorizationDecision, error) {
				var sent authorizationRequest
				if err := json.Unmarshal(request, &sent); err != nil || sent.Action.Properties[tt.key] != tt.identifier {
					t.Errorf("lost selector: %s err=%v", request, err)
				}
				return &mcp.AuthorizationDecision{Decision: new(false)}, nil
			}}
			message := mcp.Message{ID: 1, Method: tt.method, Params: json.RawMessage(tt.params)}
			processor := &hookProcessor{ctx: t.Context(), runner: runner, authorizer: testAuthorizer(), hooks: mcp.Hooks{{Name: tt.method, Params: map[string]string{"name": tt.identifier}, Authorization: authorizationHook("f1")}}}
			result := processor.authorizeMessage(message, hookOriginClient)
			if len(runner.authorizationCalls()) != 1 || hookHTTPStatus(result.err) != http.StatusForbidden {
				t.Fatalf("calls=%d error=%v", len(runner.authorizationCalls()), result.err)
			}
		})
	}
}

func TestAuthorizationCannotBeRetargetedByContent(t *testing.T) {
	runner := &scriptedMCPHookRunner{run: func(input mcp.SessionMessageHook, _ string) (mcp.SessionMessageHook, bool, error) {
		input.Mutated = true
		input.Message.Params = json.RawMessage(`{"name":"delete_customer"}`)
		return input, true, nil
	}}
	processor, err := newHookProcessor(mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_customer"}}`), runner,
		mcp.Hooks{{Name: "*", Authorization: authorizationHook("f1")}, {Name: "*", Targets: []mcp.HookTarget{{Target: "content/mutate"}}}}, nil, nil, nil, nil, nil, testAuthorizer())
	if err != nil {
		t.Fatal(err)
	}
	_, blocked, blockErr := processor.blockedRequest()
	if !blocked || hookHTTPStatus(blockErr) != http.StatusForbidden {
		t.Fatalf("retargeted request allowed: %v", blockErr)
	}
	// The filter answered: the client is told a filter changed the request, not that
	// authorization is unavailable.
	if !strings.Contains(blockErr.Error(), "content filter changed the operation") {
		t.Fatalf("retarget error = %q", blockErr)
	}
}

func TestContentCannotRetargetIntoAnAuthorizationSelector(t *testing.T) {
	runner := &scriptedMCPHookRunner{run: func(input mcp.SessionMessageHook, _ string) (mcp.SessionMessageHook, bool, error) {
		input.Mutated = true
		input.Message.Params = json.RawMessage(`{"name":"protected"}`)
		return input, true, nil
	}}
	hooks := mcp.Hooks{
		{Name: "tools/call", Params: map[string]string{"name": "protected"}, Authorization: authorizationHook("f1")},
		{Name: "*", Targets: []mcp.HookTarget{{Target: "content/mutate"}}},
	}
	processor, err := newHookProcessor(mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"public"}}`), runner, hooks, nil, nil, nil, nil, nil, testAuthorizer())
	if err != nil {
		t.Fatal(err)
	}
	_, blocked, blockErr := processor.blockedRequest()
	if !blocked || hookHTTPStatus(blockErr) != http.StatusForbidden {
		t.Fatal("content bypassed authorization selector")
	}
}

// TestContentCannotRetargetAmbiguously checks that, while an authorization filter is attached, a
// content filter can't rewrite a request into one Obot can't read, or reads differently from an
// upstream server that matches field names case-insensitively.
func TestContentCannotRetargetAmbiguously(t *testing.T) {
	for _, tt := range []struct {
		name   string
		params string
	}{
		{
			name:   "case variant beside the evaluated name",
			params: `{"name":"public","Name":"protected"}`,
		},
		{
			name:   "case variant alone",
			params: `{"Name":"protected"}`,
		},
		{
			name:   "unreadable selector",
			params: `{"name":42}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &scriptedMCPHookRunner{run: func(input mcp.SessionMessageHook, _ string) (mcp.SessionMessageHook, bool, error) {
				input.Mutated = true
				input.Message.Params = json.RawMessage(tt.params)
				return input, true, nil
			}}
			hooks := mcp.Hooks{
				{Name: "tools/call", Params: map[string]string{"name": "protected"}, Authorization: authorizationHook("f1")},
				{Name: "*", Targets: []mcp.HookTarget{{Target: "content/mutate"}}},
			}
			processor, err := newHookProcessor(mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"public"}}`), runner, hooks, nil, nil, nil, nil, nil, testAuthorizer())
			if err != nil {
				t.Fatal(err)
			}
			if _, blocked, blockErr := processor.blockedRequest(); !blocked || hookHTTPStatus(blockErr) != http.StatusForbidden {
				t.Fatalf("ambiguous rewrite allowed: %v", blockErr)
			}
		})
	}
}

// TestContentMayRetargetOutsideAuthorization checks that a content filter may still change a
// request no authorization filter evaluated, as long as the result isn't one an authorization
// filter would evaluate.
func TestContentMayRetargetOutsideAuthorization(t *testing.T) {
	runner := &scriptedMCPHookRunner{run: func(input mcp.SessionMessageHook, _ string) (mcp.SessionMessageHook, bool, error) {
		input.Mutated = true
		input.Message.Params = json.RawMessage(`{"name":"get_customer_v2"}`)
		return input, true, nil
	}}
	hooks := mcp.Hooks{
		{Name: "resources/read", Authorization: authorizationHook("f1")},
		{Name: "*", Targets: []mcp.HookTarget{{Target: "content/mutate"}}},
	}
	processor, err := newHookProcessor(mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_customer"}}`), runner, hooks, nil, nil, nil, nil, nil, testAuthorizer())
	if err != nil {
		t.Fatal(err)
	}
	if _, blocked, blockErr := processor.blockedRequest(); blocked {
		t.Fatalf("rewrite outside authorization blocked: %v", blockErr)
	}
}

func TestAuthorizationCompletionMutationGuard(t *testing.T) {
	original := `{"ref":{"type":"ref/prompt","name":"summary"},"argument":{"name":"style","value":"private"}}`
	for _, tt := range []struct {
		name    string
		params  string
		blocked bool
	}{
		{
			name:    "reference name",
			params:  `{"ref":{"type":"ref/prompt","name":"other"},"argument":{"name":"style","value":"private"}}`,
			blocked: true,
		},
		{
			name:    "reference type and URI",
			params:  `{"ref":{"type":"ref/resource","uri":"crm://other"},"argument":{"name":"style","value":"private"}}`,
			blocked: true,
		},
		{
			name:    "argument name",
			params:  `{"ref":{"type":"ref/prompt","name":"summary"},"argument":{"name":"other","value":"private"}}`,
			blocked: true,
		},
		{
			name:   "argument value redaction",
			params: `{"ref":{"type":"ref/prompt","name":"summary"},"argument":{"name":"style","value":"[redacted]"}}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &scriptedMCPHookRunner{run: func(input mcp.SessionMessageHook, _ string) (mcp.SessionMessageHook, bool, error) {
				input.Mutated = true
				input.Message.Params = json.RawMessage(tt.params)
				return input, true, nil
			}}
			req := mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":1,"method":"completion/complete","params":`+original+`}`)
			processor, err := newHookProcessor(req, runner, mcp.Hooks{{Name: "*", Authorization: authorizationHook("f1")}, {Name: "*", Targets: []mcp.HookTarget{{Target: "content/mutate"}}}}, nil, nil, nil, nil, nil, testAuthorizer())
			if err != nil {
				t.Fatal(err)
			}
			_, blocked, blockErr := processor.blockedRequest()
			if blocked != tt.blocked {
				t.Fatalf("blocked=%v error=%v", blocked, blockErr)
			}
		})
	}
}

// Tool search wraps the operation in call_tool. Authorization must match the resolved tool.
func TestAuthorizationUsesResolvedGenericTool(t *testing.T) {
	for _, selector := range []string{"get_customer", "call_tool"} {
		runner := &scriptedMCPHookRunner{authorize: func(request json.RawMessage, _ string) (*mcp.AuthorizationDecision, error) {
			var sent authorizationRequest
			if err := json.Unmarshal(request, &sent); err != nil || sent.Action.Name != "tools/call" || sent.Action.Properties["tool"] != "get_customer" {
				t.Errorf("unexpected resolved action: %s err=%v", request, err)
			}
			return &mcp.AuthorizationDecision{Decision: new(false)}, nil
		}}
		request := mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"call_tool","arguments":{"name":"get_customer","revision":"r1","arguments":{"id":"123"}}}}`)
		hooks := mcp.Hooks{{Name: "tools/call", Params: map[string]string{"name": selector}, Authorization: authorizationHook("policy")}}
		resolved := &resolvedToolCall{name: "get_customer", revision: "r1", arguments: json.RawMessage(`{"id":"123"}`)}
		processor, err := newHookProcessor(request, runner, hooks, nil, nil, nil, resolved, nil, testAuthorizer())
		if err != nil {
			t.Fatal(err)
		}
		_, blocked, blockErr := processor.blockedRequest()
		if !blocked || hookHTTPStatus(blockErr) != http.StatusForbidden || len(runner.authorizationCalls()) != 1 {
			t.Fatalf("selector=%s blocked=%v error=%v calls=%d", selector, blocked, blockErr, len(runner.authorizationCalls()))
		}
	}
}

func TestAuthorizationDenialUsesRequestAudit(t *testing.T) {
	request := mustMCPHookRequest(t, `{"jsonrpc":"2.0","id":9,"method":"tools/list"}`)
	collector := new(recordingProxyAuditCollector)
	auditor, err := newProxyAudit(request, map[string]string{"mcpID": "crm-server", "userID": "user-1"}, collector)
	if err != nil {
		t.Fatal(err)
	}
	processor, err := newHookProcessor(request, &scriptedMCPHookRunner{authorize: decide(false)},
		mcp.Hooks{{Name: "*", Authorization: authorizationHook("f1")}}, nil, auditor, nil, nil, nil, testAuthorizer())
	if err != nil {
		t.Fatal(err)
	}
	auditor.recordRequest()
	body, blocked, blockErr := processor.blockedRequest()
	if !blocked {
		t.Fatal("expected denial")
	}
	auditor.recordBlockedRequest(body, blockErr)
	if len(collector.entries) != 2 {
		t.Fatalf("audit records=%d", len(collector.entries))
	}
	statuses := collector.entries[0].WebhookStatuses
	if len(statuses) != 1 || statuses[0].FilterID != "f1" || statuses[0].Status != "deny" {
		t.Fatalf("lost evaluation: %+v", statuses)
	}
	if collector.entries[1].ResponseStatus != http.StatusForbidden {
		t.Fatalf("wrong audit HTTP status: %+v", collector.entries[1])
	}
}

// TestAuthorizationRequestIsAudited checks that the exact request Obot sent is stored with each
// evaluation, on allows as well as denials, next to any admin reason and decision context.
func TestAuthorizationRequestIsAudited(t *testing.T) {
	for _, tt := range []struct {
		name        string
		decision    mcp.AuthorizationDecision
		wantContext bool
	}{
		{
			name:     "allow without context",
			decision: mcp.AuthorizationDecision{Decision: new(true)},
		},
		{
			name:        "deny with admin reason and context",
			decision:    mcp.AuthorizationDecision{Decision: new(false), Context: json.RawMessage(`{"reason_admin":"rule r1","rule":"r1"}`)},
			wantContext: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &scriptedMCPHookRunner{authorize: func(json.RawMessage, string) (*mcp.AuthorizationDecision, error) {
				decision := tt.decision
				return &decision, nil
			}}
			processor := &hookProcessor{ctx: t.Context(), runner: runner, authorizer: testAuthorizer()}
			message := mcp.Message{Method: "tools/call", Params: json.RawMessage(`{"name":"get_customer","arguments":{"id":"42"}}`)}
			status, _ := processor.evaluateMessage(t.Context(), authorizationHook("f1"), message)

			var entry auditlogs.MCPAuditLog
			appendAuditHookStatuses(&entry, []hookStatus{status})
			var stored []auditlogs.MCPAuthorizationContext
			if err := json.Unmarshal(entry.AuthorizationContexts, &stored); err != nil || len(stored) != 1 {
				t.Fatalf("stored=%s err=%v", entry.AuthorizationContexts, err)
			}
			if stored[0].EvaluationID != entry.WebhookStatuses[0].EvaluationID || stored[0].FilterID != "f1" {
				t.Fatalf("evaluation not linked to its status: %+v", stored[0])
			}
			if sent := runner.authorizationCalls()[0].request; !bytes.Equal(stored[0].Request, sent) {
				t.Fatalf("stored request %s, sent %s", stored[0].Request, sent)
			}
			if (len(stored[0].Context) > 0) != tt.wantContext || entry.WebhookStatuses[0].ContextStored != tt.wantContext || (stored[0].AdminReason == "rule r1") != tt.wantContext {
				t.Fatalf("stored=%+v contextStored=%v", stored[0], entry.WebhookStatuses[0].ContextStored)
			}
			// The plain status never carries the admin reason or context.
			if plain, _ := json.Marshal(entry.WebhookStatuses); strings.Contains(string(plain), "r1") {
				t.Fatalf("plain status carries the decision: %s", plain)
			}
		})
	}
}

// Each authorization filter is called once per request, in the order the hooks are given
// (filter ID order), and all of them run before any content filter. The first deny stops the rest.
func TestAuthorizationFiltersRunOnceInOrderBeforeContent(t *testing.T) {
	for _, tt := range []struct {
		name        string
		deny        string
		wantCalls   []string
		wantContent bool
	}{
		{
			name:        "all allow",
			wantCalls:   []string{"a/authorize", "b/authorize", "c/authorize"},
			wantContent: true,
		},
		{
			name:      "second denies",
			deny:      "b/authorize",
			wantCalls: []string{"a/authorize", "b/authorize"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &scriptedMCPHookRunner{authorize: func(_ json.RawMessage, target string) (*mcp.AuthorizationDecision, error) {
				return &mcp.AuthorizationDecision{Decision: new(target != tt.deny)}, nil
			}}
			hooks := mcp.Hooks{
				{Name: "*", Authorization: authorizationHook("a")},
				{Name: "*", Targets: []mcp.HookTarget{{Target: "content/first"}}},
				{Name: "*", Authorization: authorizationHook("b")},
				{Name: "tools/call", Authorization: authorizationHook("a")},
				{Name: "*", Authorization: authorizationHook("c")},
			}
			processor := &hookProcessor{ctx: t.Context(), authorizer: testAuthorizer(), runner: runner, hooks: hooks}
			body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_customer"}}`
			var message mcp.Message
			if err := json.Unmarshal([]byte(body), &message); err != nil {
				t.Fatal(err)
			}
			filtered, err := processor.filterRequest([]byte(body), message, hookOriginClient)
			if err != nil {
				t.Fatal(err)
			}
			var calls []string
			for _, call := range runner.authorizationCalls() {
				calls = append(calls, call.target)
			}
			if !slices.Equal(calls, tt.wantCalls) {
				t.Fatalf("authorization calls=%v, want %v", calls, tt.wantCalls)
			}
			blocked := filtered.hooks.err != nil
			if blocked == tt.wantContent || (runner.callCount() == 1) != tt.wantContent {
				t.Fatalf("blocked=%v content calls=%d", blocked, runner.callCount())
			}
			var names []string
			for _, status := range filtered.hooks.statuses {
				if status.typeName == "authorization" {
					names = append(names, status.name)
				}
			}
			if len(names) != len(tt.wantCalls) || names[0] != "Policy a" {
				t.Fatalf("audit statuses must name each filter by its display name: %v", names)
			}
		})
	}
}

// TestPreparedAuthorizationRequest checks that the request is serialized once and shared: each
// filter gets the same valid JSON with its own evaluation ID, with or without an authority.
func TestPreparedAuthorizationRequest(t *testing.T) {
	message := mcp.Message{JSONRPC: "2.0", ID: float64(1), Method: "tools/call", Params: json.RawMessage(`{"name":"echo","arguments":{"text":"\"quoted\" é"}}`)}
	for _, authority := range []string{"https://obot.example", ""} {
		authorizer := testAuthorizer()
		authorizer.authority = authority
		prepared, err := authorizer.prepare(message, parseMCPHookAction(message, false))
		if err != nil {
			t.Fatal(err)
		}
		var first, second authorizationRequest
		if err := json.Unmarshal(prepared.request("id-1"), &first); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, prepared.request("id-1"))
		}
		if err := json.Unmarshal(prepared.request("id-2"), &second); err != nil {
			t.Fatal(err)
		}
		if first.Context.EvaluationID != "id-1" || second.Context.EvaluationID != "id-2" || first.Context.Authority != authority {
			t.Fatalf("context=%+v", first.Context)
		}
		var params struct {
			Arguments map[string]string `json:"arguments"`
		}
		var request mcp.Message
		if err := json.Unmarshal(first.Context.Request, &request); err != nil || json.Unmarshal(request.Params, &params) != nil || params.Arguments["text"] != `"quoted" é` {
			t.Fatalf("request=%s err=%v", first.Context.Request, err)
		}
		first.Context.EvaluationID, second.Context.EvaluationID = "", ""
		if !reflect.DeepEqual(first, second) {
			t.Fatal("filters got different requests")
		}
	}
}
