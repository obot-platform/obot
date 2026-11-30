package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/obot-platform/obot/apiclient/types"
)

const (
	// HookMutationsMetaKey identifies hook mutation metadata in MCP results.
	HookMutationsMetaKey = "ai.obot.hooks/mutations"
)

var (
	ErrRPCUnknown = NewRPCError(-32001, "JSON RPC unknown error")
)

// HookRunner executes one configured hook target.
type HookRunner interface {
	RunHook(ctx context.Context, servers HookServerConfigs, input SessionMessageHook, target string) (*SessionMessageHook, error)
	// RunAuthorizationHook calls an authorization filter's tool with request, the authorization
	// request, as its message, and returns its answer.
	RunAuthorizationHook(ctx context.Context, servers HookServerConfigs, request json.RawMessage, target string) (*AuthorizationDecision, error)
}

// AuthorizationDecision is what an authorization filter's tool returns: an AuthZEN access
// evaluation response, or, from the webhook converter of a filter configured with a URL, its
// accept and reason.
type AuthorizationDecision struct {
	// Decision allows the request when true and denies it when false (AuthZEN).
	Decision *bool `json:"decision,omitempty"`
	// Context is the AuthZEN decision context. Obot shows its reason_user to the caller of a
	// denied request and its reason_admin to admins and Auditors, and stores all of it with the
	// audit log entry so the decision can be understood without the policy service.
	Context json.RawMessage `json:"context,omitempty"`
	// Accept and Reason are the webhook converter's answer: whether the webhook returned a 2xx,
	// and its status and body when it didn't.
	Accept *bool  `json:"accept,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type Hooks []HookMapping

type HookMapping struct {
	Authorization *AuthorizationHook
	Name          string
	Params        map[string]string
	Targets       []HookTarget
}

// AuthorizationHook is a filter at the authorization stage: Target (server/tool) is called once
// per matching client request, before any content filter, to allow or deny it.
type AuthorizationHook struct {
	FilterID string
	// Name is the filter's display name, shown in audit logs.
	Name   string
	Target string
	// Webhook is set when Target is the webhook converter of a filter configured with a URL.
	// Its reason is then the webhook's response body.
	Webhook bool
}

type HookTarget struct {
	Target           string
	MutateDisallowed bool
	// Name is the filter's display name, recorded in audit logs.
	Name string
	// Guardrail is set for a guardrail filter, which Obot runs in-process instead of
	// calling Target on a filter MCP server.
	Guardrail *GuardrailTarget
}

// GuardrailTarget is a guardrail filter in a hook chain.
type GuardrailTarget struct {
	// FilterName is the filter's resource name (its ID).
	FilterName string
	Config     types.MCPGuardrailFilterConfig
}

// Message is the JSON-RPC envelope sent to and returned by MCP hooks.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`

	HookMutations map[string]HookMutation `json:"-"`
}

type HookMutation struct {
	Mutated bool     `json:"mutated"`
	Reasons []string `json:"reasons,omitempty"`
}

type SessionMessageHook struct {
	Accept  bool     `json:"accept"`
	Mutated bool     `json:"mutated"`
	Message *Message `json:"message"`
	Reason  string   `json:"reason"`
}

type RPCError struct {
	Code    int             `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// HasGuardrails reports whether any hook target is a guardrail filter.
func (h Hooks) HasGuardrails() bool {
	for _, hook := range h {
		for _, target := range hook.Targets {
			if target.Guardrail != nil {
				return true
			}
		}
	}
	return false
}

// WithoutServerTargets keeps what still applies without a hook runner: in-process guardrails, and
// authorization hooks, which then refuse their requests rather than being skipped.
func (h Hooks) WithoutServerTargets() Hooks {
	var result Hooks
	for _, hook := range h {
		var targets []HookTarget
		for _, target := range hook.Targets {
			if target.Guardrail != nil {
				targets = append(targets, target)
			}
		}
		if len(targets) > 0 || hook.Authorization != nil {
			hook.Targets = targets
			result = append(result, hook)
		}
	}
	return result
}

func (h HookMapping) Matches(name string, params map[string]string) bool {
	if h.Name != name && h.Name != "*" {
		return false
	}
	for key, value := range h.Params {
		if params[key] != value {
			return false
		}
	}
	return true
}

func NewRPCError(code int, message string) *RPCError {
	return &RPCError{Code: code, Message: message}
}

func (e *RPCError) WithMessage(format string, args ...any) *RPCError {
	result := *e
	result.Message += ": " + fmt.Sprintf(format, args...)
	return &result
}

func MessageIDString(id any) string {
	switch value := id.(type) {
	case nil:
		return ""
	case json.Number:
		return value.String()
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(value), 'f', -1, 32)
	default:
		return fmt.Sprint(id)
	}
}

// HasAuthorization reports whether a hook has an authorization callback.
func (h Hooks) HasAuthorization() bool {
	for _, hook := range h {
		if hook.Authorization != nil {
			return true
		}
	}
	return false
}
