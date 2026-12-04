package mcpgateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/auditlog"
	"github.com/obot-platform/obot/pkg/mcp"
)

const (
	// authorizationRequestVersion is the version of the authorization request's shape, sent in
	// context.version.
	authorizationRequestVersion = 1
	authorizationTimeout        = 5 * time.Second
)

// authorizationEntity is an AuthZEN subject or resource.
type authorizationEntity struct {
	Type       string         `json:"type"`
	ID         string         `json:"id"`
	Properties map[string]any `json:"properties,omitempty"`
}

// authorizationRequest is what an authorization filter's tool receives as its message. Its top
// level is an AuthZEN access evaluation request: Obot's details go in each entity's properties
// and in context, where AuthZEN allows them, so a policy service that speaks AuthZEN can take it
// as it is.
type authorizationRequest struct {
	Subject authorizationEntity `json:"subject"`
	Action  struct {
		Name       string         `json:"name"`
		Properties map[string]any `json:"properties,omitempty"`
	} `json:"action"`
	Resource authorizationEntity `json:"resource"`
	Context  struct {
		Version      int    `json:"version"`
		EvaluationID string `json:"evaluationId"`
		Authority    string `json:"authority,omitempty"`
		// Request is the client's MCP request, arguments included.
		Request json.RawMessage `json:"request"`
	} `json:"context"`
}

// hookAuthorizer holds what an authorization request says about who is calling which server.
// It is built per request.
type hookAuthorizer struct {
	subject   authorizationEntity
	resource  authorizationEntity
	authority string
}

// preparedAuthorizationRequest is the authorization request for one MCP request, serialized once
// and shared by every authorization filter it goes to: only the evaluation ID differs. The MCP
// request can be megabytes, so it's encoded once, not once per filter.
type preparedAuthorizationRequest struct {
	// prefix runs up to the evaluation ID's value, and suffix from the end of it.
	prefix, suffix []byte
}

// authorizationError is a denial, a request a content filter retargeted, or a failure to get a
// decision. reason is the caller-facing explanation of a denial, already made plain and capped.
type authorizationError struct {
	denied bool
	// retargeted is set when a content filter changed the operation an authorization filter
	// evaluated, or rewrote a request into one an authorization filter would evaluate.
	retargeted bool
	reason     string
}

func (h *Handler) authorizer(req api.Context, server mcp.ServerConfig) *hookAuthorizer {
	extra := req.User.GetExtra()
	subject := map[string]any{}
	if username := req.User.GetName(); username != "" {
		subject["username"] = username
	}
	if email := cmp.Or(extra["email"]...); email != "" {
		subject["email"] = email
	}
	if groups := extra["auth_provider_groups"]; len(groups) > 0 {
		subject["groups"] = groups
	}
	if roles := extra["obot_groups"]; len(roles) > 0 {
		subject["roles"] = roles
	}
	if provider := cmp.Or(extra["auth_provider_name"]...); provider != "" {
		subject["authProvider"] = provider
	}

	serverID, connectionID := authorizationResourceIDs(server)
	resource := map[string]any{}
	for key, value := range map[string]string{
		"runtime":        string(server.Runtime),
		"connectionId":   connectionID,
		"catalogId":      server.MCPCatalogName,
		"catalogEntryId": server.MCPCatalogEntryName,
	} {
		if value != "" {
			resource[key] = value
		}
	}
	return &hookAuthorizer{
		subject:   authorizationEntity{Type: "user", ID: req.User.GetUID(), Properties: subject},
		resource:  authorizationEntity{Type: "mcp-server", ID: serverID, Properties: resource},
		authority: h.serverURL,
	}
}

// authorizationResourceIDs returns the ID a policy matches as resource.id, and the connection it
// was reached through when that differs. For a vMCP, the resource is the parent vMCP, the ID its
// filters attach to and its audit entries use, so one policy rule covers every user's connection;
// the user's own vmcpi… connection goes in resource.properties.connectionId.
func authorizationResourceIDs(server mcp.ServerConfig) (serverID, connectionID string) {
	if parent := server.AuditLogMetadata["mcpID"]; server.Runtime == types.RuntimeVMCP && parent != "" && parent != server.MCPServerName {
		return parent, server.MCPServerName
	}
	return server.MCPServerName, ""
}

func (e *authorizationError) Error() string {
	if e.retargeted {
		return "Request blocked: a content filter changed the operation authorization applies to"
	}
	if e.denied {
		if e.reason != "" {
			return "Request denied by authorization policy: " + e.reason
		}
		return "Request denied by authorization policy"
	}
	return "Authorization evaluation unavailable"
}

// hookHTTPStatus is 403 for every policy denial and retargeted request, and 503 when no
// decision could be made.
func hookHTTPStatus(err error) int {
	if authorizationErr, ok := errors.AsType[*authorizationError](err); ok {
		if authorizationErr.denied || authorizationErr.retargeted {
			return http.StatusForbidden
		}
		return http.StatusServiceUnavailable
	}
	return http.StatusOK // Preserve the existing content-filter response contract.
}

// prepare returns the authorization request for message, which action describes, or an error when
// there is no subject or resource, or message's selectors can't be read.
func (a *hookAuthorizer) prepare(message mcp.Message, action mcpHookAction) (*preparedAuthorizationRequest, error) {
	if a == nil || a.subject.ID == "" || a.resource.ID == "" {
		return nil, errors.New("no subject or resource to authorize")
	}
	if action.err != nil {
		return nil, action.err
	}
	request, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	// The layout of authorizationRequest, with context written by hand so the MCP request is
	// copied in as encoded rather than encoded again. evaluationId is a UUID, which needs no
	// escaping.
	entities := authorizationRequest{Subject: a.subject, Resource: a.resource}
	entities.Action.Name = message.Method
	entities.Action.Properties = action.properties
	head, err := json.Marshal(struct {
		Subject  authorizationEntity `json:"subject"`
		Action   any                 `json:"action"`
		Resource authorizationEntity `json:"resource"`
	}{entities.Subject, entities.Action, entities.Resource})
	if err != nil {
		return nil, err
	}
	prefix := fmt.Appendf(head[:len(head)-1:len(head)-1], `,"context":{"version":%d,"evaluationId":"`, authorizationRequestVersion)
	suffix := []byte(`"`)
	if a.authority != "" {
		authority, err := json.Marshal(a.authority)
		if err != nil {
			return nil, err
		}
		suffix = append(append(suffix, `,"authority":`...), authority...)
	}
	suffix = append(append(append(suffix, `,"request":`...), request...), "}}"...)
	return &preparedAuthorizationRequest{prefix: prefix, suffix: suffix}, nil
}

// request returns the authorization request with evaluationID.
func (p *preparedAuthorizationRequest) request(evaluationID string) []byte {
	request := make([]byte, 0, len(p.prefix)+len(evaluationID)+len(p.suffix))
	return append(append(append(request, p.prefix...), evaluationID...), p.suffix...)
}

// evaluate calls one authorization filter's tool for message and returns its audit status, and
// an authorizationError unless it allowed the request.
// prepared is the authorization request, or nil with prepareErr when it couldn't be built.
func (h *hookProcessor) evaluate(ctx context.Context, hook *mcp.AuthorizationHook, message mcp.Message, prepared *preparedAuthorizationRequest, prepareErr error) (status hookStatus, err error) {
	started := time.Now()
	evaluationID := uuid.NewString()
	name := cmp.Or(hook.Name, hook.FilterID)
	status = hookStatus{typeName: "authorization", method: message.Method, name: name, status: "error"}
	defer func() {
		status.filterID = hook.FilterID
		status.evaluationID = evaluationID
		status.durationMS = max(time.Since(started).Milliseconds(), 1)
	}()
	unavailable := &authorizationError{}
	if prepareErr != nil {
		return status, unavailable
	}
	request := prepared.request(evaluationID)
	status.authorizationRequest = request
	if h.runner == nil {
		return status, unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, authorizationTimeout)
	defer cancel()
	decision, err := h.runner.RunAuthorizationHook(ctx, h.servers, request, hook.Target)
	if err != nil {
		status.adminReason = auditlog.PlainReason(err.Error(), auditlog.MaxAuthorizationAdminReasonBytes)
		return status, unavailable
	}
	allowed, reason := false, ""
	if hook.Webhook {
		// The webhook converter answers whether the webhook returned a 2xx. On a deny its reason
		// is the webhook's status and response body, which isn't meant for the caller: record it
		// for admins, and give the caller none.
		if decision.Accept == nil {
			status.adminReason = "the webhook converter returned no accept decision"
			return status, unavailable
		}
		allowed = *decision.Accept
		if !allowed {
			status.adminReason = auditlog.PlainReason(decision.Reason, auditlog.MaxAuthorizationAdminReasonBytes)
		}
	} else {
		// An AuthZEN access evaluation response. Its context is kept whole, if it's an object as
		// AuthZEN defines it, and its reason_user and reason_admin are read from it.
		if decision.Decision == nil {
			status.adminReason = "the authorization tool returned no AuthZEN decision"
			return status, unavailable
		}
		allowed = *decision.Decision
		if decisionContext := decision.Context; len(decisionContext) > 0 && decisionContext[0] == '{' {
			status.authorizationContext = decisionContext
			status.adminReason = auditlog.AuthorizationContextReason(decisionContext, "reason_admin", auditlog.MaxAuthorizationAdminReasonBytes)
			if !allowed {
				reason = auditlog.AuthorizationContextReason(decisionContext, "reason_user", auditlog.MaxAuthorizationUserReasonBytes)
			}
		}
	}
	if !allowed {
		status.status = "deny"
		status.message = reason
		return status, &authorizationError{denied: true, reason: reason}
	}
	status.status = "allow"
	return status, nil
}

// Authorize the original client request once per attached filter, using the
// same compiled selectors as content hooks. No server messages or notifications.
// action is what message selects, parsed once by the caller.
func (h *hookProcessor) authorize(message mcp.Message, action mcpHookAction, origin hookOrigin) hookResult {
	result := hookResult{message: message}
	// Without an authorization filter, don't look for one.
	if origin != hookOriginClient || message.ID == nil || !h.hooks.HasAuthorization() {
		return result
	}
	ctx, cancel := context.WithTimeout(h.ctx, 15*time.Second)
	defer cancel()
	seen := map[string]bool{}
	var (
		prepared   *preparedAuthorizationRequest
		prepareErr error
	)
	for _, hook := range h.authorizationHooks(message, action) {
		if seen[hook.Authorization.FilterID] {
			continue
		}
		seen[hook.Authorization.FilterID] = true
		if len(seen) == 1 {
			prepared, prepareErr = h.authorizer.prepare(message, action)
		}
		status, err := h.evaluate(ctx, hook.Authorization, message, prepared, prepareErr)
		result.statuses = append(result.statuses, status)
		if err != nil {
			result.err = err
			break
		}
	}
	return result
}

// authorizationHooks returns the authorization hooks whose selectors match a client request.
func (h *hookProcessor) authorizationHooks(message mcp.Message, action mcpHookAction) []mcp.HookMapping {
	var hooks []mcp.HookMapping
	params := map[string]string{"name": action.name, "direction": "request", "callOnError": "false", "method": message.Method}
	for _, hook := range h.hooks {
		if hook.Authorization != nil && (hook.Matches(message.Method, params) || matchesGenericCallHook(hook, message.Method, params, h.resolved != nil)) {
			hooks = append(hooks, hook)
		}
	}
	return hooks
}

// retargetsAuthorization reports whether content filters changed the action of a request that an
// authorization filter evaluated, or turned it into one an authorization filter would evaluate.
// Content filters may redact arguments, but they can't change what was, or would be, authorized.
// While an authorization filter is attached, a rewrite whose selectors can't be read, or that
// names a selector field in another case (which a case-insensitive upstream decoder would read
// instead), fails closed: Obot can't tell what it would authorize. originalAction and
// filteredAction are what original and filtered select, parsed once by the caller.
func (h *hookProcessor) retargetsAuthorization(original, filtered mcp.Message, originalAction, filteredAction mcpHookAction, origin hookOrigin, authorized bool) bool {
	if origin != hookOriginClient || original.ID == nil || !h.hooks.HasAuthorization() || sameMCPHookMessage(original, filtered) {
		return false
	}
	if filteredAction.ambiguous {
		return true
	}
	if original.Method == filtered.Method && sameMCPHookAction(originalAction, filteredAction) {
		return false
	}
	if filteredAction.err != nil {
		return true
	}
	return authorized || len(h.authorizationHooks(filtered, filteredAction)) > 0
}
