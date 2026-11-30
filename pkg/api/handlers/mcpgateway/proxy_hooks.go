package mcpgateway

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/obot-platform/obot/pkg/mcp"
	casejson "github.com/segmentio/encoding/json"
)

const (
	maxMCPProxyHookBodySize = 10 << 20
)

var (
	errMCPCaseVariantFieldNames    = errors.New("MCP message field names must match protocol field names exactly")
	errInvalidMCPOperationSelector = errors.New("invalid MCP operation selector")
)

// mcpHookAction is what filters select a request by. Parse it once per message with
// parseMCPHookAction: each parse reads all of params, tool arguments included.
type mcpHookAction struct {
	// name is the tool or prompt name, or the resource URI, that filters match.
	name string
	// properties are the authorization action properties: only operation selectors, never
	// arguments or arbitrary request metadata. nil for a method without selectors.
	properties map[string]any
	// err is set when the method's operation selectors are missing or can't be read.
	err error
	// ambiguous is set when params name a selector field in another case, which an upstream
	// server that matches field names case-insensitively could read instead.
	ambiguous bool
}

// pendingRequest is the request context needed when its JSON-RPC response
// arrives, potentially through another HTTP request or Obot replica.
type pendingRequest struct {
	message     mcp.Message
	name        string
	genericCall bool
	mutations   map[string]mcp.HookMutation
}

// hookProcessor filters MCP messages for one proxied HTTP exchange.
type hookProcessor struct {
	authorizer *hookAuthorizer
	ctx        context.Context
	runner     mcp.HookRunner
	hooks      mcp.Hooks
	servers    mcp.HookServerConfigs
	audit      *proxyAudit
	store      *hookCorrelationStore
	guardrails *mcpGuardrails
	sessionID  string
	request    *pendingRequest
	requestID  string
	disabled   bool
	resolved   *resolvedToolCall

	requestError    error
	requestResponse []byte
}

type gzipHookBody struct {
	*gzip.Reader
	source io.Closer
}

// filteredRequest contains the wire request plus the context needed to filter
// its eventual response.
type filteredRequest struct {
	body      []byte
	request   pendingRequest
	requestID string
	hooks     hookResult
}

// hookResult is the complete outcome of running the matching hook chain. The
// audit recorder consumes the same result, so hook execution has one result
// type instead of a second, nearly identical audit type.
type hookResult struct {
	message         mcp.Message
	mutations       map[string]mcp.HookMutation
	statuses        []hookStatus
	mutated         bool
	err             error
	originalBody    json.RawMessage
	mutatedBody     json.RawMessage
	responseChanged bool
}

type hookStatus struct {
	typeName, method, name, tool, status, message string
	filterID, evaluationID                        string
	durationMS                                    int64
	// adminReason, authorizationContext and authorizationRequest are an authorization
	// evaluation's admin reason, the decision context the filter returned, and the request Obot
	// sent it. They're stored encrypted in the audit log, never in the plain webhook status, and
	// never sent to the client.
	adminReason          string
	authorizationContext json.RawMessage
	authorizationRequest json.RawMessage
}

type hookBlockedError struct {
	direction string
	reasons   []string
}

type hookSSEBody struct {
	source      io.ReadCloser
	reader      *bufio.Reader
	hooks       *hookProcessor
	output      []byte
	terminalErr error
}

type hookSSELine struct {
	value, ending string
}

// newHookProcessor filters the messages of one proxied exchange with hooks. Server-backed
// hooks run on runner; guardrail filters run in-process with guardrails, which may be nil
// when no hook is a guardrail filter. resolved is the tool a vMCP's generic tool call
// resolved to, if any.
func newHookProcessor(req *http.Request, runner mcp.HookRunner, hooks mcp.Hooks, servers mcp.HookServerConfigs, audit *proxyAudit, store *hookCorrelationStore, resolved *resolvedToolCall, guardrails *mcpGuardrails, authorizers ...*hookAuthorizer) (*hookProcessor, error) {
	if runner == nil {
		hooks = hooks.WithoutServerTargets()
	}
	processor := &hookProcessor{
		ctx:        req.Context(),
		runner:     runner,
		hooks:      hooks,
		servers:    servers,
		audit:      audit,
		store:      store,
		guardrails: guardrails,
		sessionID:  mcpSessionID(req.Header, req.URL),
		disabled:   len(hooks) == 0,
		resolved:   resolved,
	}

	if len(authorizers) > 0 {
		processor.authorizer = authorizers[0]
	}
	if req.Method != http.MethodPost || req.Body == nil || (processor.disabled && processor.audit == nil) {
		return processor, nil
	}

	requestBody, decoded, err := decodeMCPHookBody(req.Body, req.Header.Get("Content-Encoding"))
	if err != nil {
		return nil, fmt.Errorf("failed to decode MCP request for hooks: %w", err)
	}
	body, err := readMCPHookBody(requestBody)
	if err != nil {
		_ = requestBody.Close()
		return nil, fmt.Errorf("failed to read MCP request for hooks: %w", err)
	}
	if err := requestBody.Close(); err != nil {
		return nil, fmt.Errorf("failed to close MCP request before hooks: %w", err)
	}
	if decoded {
		clearMCPHookRequestHeaders(req)
	}
	setMCPRequestBody(req, body)

	if !processor.disabled && bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		// A batch would skip every filter below, which inspects one message at a time.
		processor.requestError = errors.New("JSON-RPC batches are not supported while filters apply")
		processor.requestResponse = mcpHookErrorResponse(mcp.Message{}, "request", processor.requestError)
		return processor, nil
	}

	var message mcp.Message
	if err := decodeMCPHookMessage(body, &message); err != nil {
		if !processor.disabled {
			// A message the filters can't read, such as two JSON values in one body, would
			// reach the server without being checked.
			processor.requestError = fmt.Errorf("MCP messages that can't be parsed are not supported while filters apply: %w", err)
			processor.requestResponse = mcpHookErrorResponse(mcp.Message{}, "request", processor.requestError)
		}
		return processor, nil
	}

	if err := checkMCPMessageFieldNames(body); err != nil {
		return nil, err
	}

	if message.Method == "" {
		// If there is no method on this message, it's a protocol response
		if !processor.disabled {
			body = processor.filterResponseMessage(body, hookOriginServer)
			clearMCPHookRequestHeaders(req)
			setMCPRequestBody(req, body)
		}
		processor.audit.recordClientResponse(body)
		return processor, nil
	}
	if processor.disabled {
		return processor, nil
	}

	filtered, err := processor.filterRequest(body, message, hookOriginClient)
	filtered.hooks.captureBody(body)
	processor.audit.recordRequestHooks(filtered.hooks)
	if filtered.hooks.err != nil {
		processor.requestError = fmt.Errorf("failed to call request hooks: %w", filtered.hooks.err)
		processor.requestResponse = filtered.body
		return processor, nil
	}
	if err != nil {
		return nil, err
	}
	if filtered.hooks.mutated {
		clearMCPHookRequestHeaders(req)
		setMCPRequestBody(req, filtered.body)
	}

	processor.requestID = filtered.requestID
	processor.request = &filtered.request
	if err := processor.store.save(processor.ctx, processor.sessionID, processor.requestID, hookOriginClient, *processor.request); err != nil {
		return nil, err
	}
	return processor, nil
}

func readMCPHookBody(reader io.Reader) ([]byte, error) {
	limited := &io.LimitedReader{R: reader, N: maxMCPProxyHookBodySize + 1}
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(body) > maxMCPProxyHookBodySize {
		return nil, fmt.Errorf("MCP message exceeds %d byte hook limit", maxMCPProxyHookBodySize)
	}
	return body, nil
}

func decodeMCPHookMessage(body []byte, message *mcp.Message) error {
	return decodeMCPHookJSON(body, message)
}

// Match the MCP SDK's exact field names while retaining lossless request IDs
// and the existing rejection of trailing JSON values. Parse reads body in place; a
// casejson.Decoder would first copy it into a buffer of its own.
func decodeMCPHookJSON(body []byte, value any) error {
	return parseMCPHookJSON(body, value, 0)
}

func parseMCPHookJSON(body []byte, value any, flags casejson.ParseFlags) error {
	rest, err := casejson.Parse(body, value, casejson.DontMatchCaseInsensitiveStructFields|casejson.UseNumber|flags)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return errors.New("MCP body contains multiple JSON values")
	}
	return nil
}

// checkMCPMessageFieldNames rejects keys that differ from a protocol field only
// by case. Reject ambiguous protocol keys before hooks and audit, even though
// the hook decoder also matches exact field names. This preserves the gateway
// contract across consumers that may decode with encoding/json.
func checkMCPMessageFieldNames(body []byte) error {
	var message map[string]json.RawMessage
	if json.Unmarshal(body, &message) != nil {
		return nil
	}
	if hasCaseVariantFieldName(message, "jsonrpc", "id", "method", "params", "result", "error") {
		return errMCPCaseVariantFieldNames
	}
	// The selector fields filters match on, including a completion's ref and argument, the same
	// ones a content filter's rewrite is checked for.
	if hasAmbiguousSelectorFields(message["params"]) {
		return errMCPCaseVariantFieldNames
	}
	return nil
}

func hasCaseVariantFieldName(object map[string]json.RawMessage, fields ...string) bool {
	for key := range object {
		for _, field := range fields {
			if key != field && strings.EqualFold(key, field) {
				return true
			}
		}
	}
	return false
}

func (b *gzipHookBody) Close() error {
	return errors.Join(b.Reader.Close(), b.source.Close())
}

func decodeMCPHookBody(body io.ReadCloser, contentEncoding string) (io.ReadCloser, bool, error) {
	switch strings.ToLower(strings.TrimSpace(contentEncoding)) {
	case "", "identity":
		return body, false, nil
	case "gzip":
		reader, err := gzip.NewReader(body)
		if err != nil {
			_ = body.Close()
			return nil, false, err
		}
		return &gzipHookBody{Reader: reader, source: body}, true, nil
	default:
		_ = body.Close()
		return nil, false, fmt.Errorf("unsupported Content-Encoding %q", contentEncoding)
	}
}

func setMCPRequestBody(req *http.Request, body []byte) {
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	req.Header.Set("Content-Length", strconv.Itoa(len(body)))
}

func clearMCPHookRequestHeaders(req *http.Request) {
	req.Header.Del("Content-Encoding")
	req.Header.Del("Digest")
	req.Header.Del("Content-MD5")
	req.Trailer = nil
}

func (h *hookProcessor) blockedRequest() ([]byte, bool, error) {
	if h == nil || h.requestError == nil {
		return nil, false, nil
	}
	return h.requestResponse, true, h.requestError
}

func (h *hookProcessor) filterResponse(resp *http.Response) error {
	if h == nil || h.disabled {
		return nil
	}
	if resp.Body != nil {
		body, decoded, err := decodeMCPHookBody(resp.Body, resp.Header.Get("Content-Encoding"))
		if err != nil {
			return fmt.Errorf("failed to decode MCP response for hooks: %w", err)
		}
		resp.Body = body
		if decoded {
			resp.ContentLength = -1
			clearMCPHookResponseHeaders(resp.Header)
		}
	}
	if sessionID := resp.Header.Get(mcpSessionHeader); sessionID != "" {
		previousSessionID := h.sessionID
		h.sessionID = sessionID
		if h.request != nil && sessionID != previousSessionID {
			if err := h.store.save(h.ctx, h.sessionID, h.requestID, hookOriginClient, *h.request); err != nil {
				return err
			}
			h.store.delete(h.ctx, previousSessionID, h.requestID, hookOriginClient)
		}
	}

	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == "text/event-stream" {
		resp.Body = newHookSSEBody(resp.Body, h)
		resp.ContentLength = -1
		clearMCPHookResponseHeaders(resp.Header)
		return nil
	}
	if resp.Body == nil {
		return nil
	}

	body, err := readMCPHookBody(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read MCP response for hooks: %w", err)
	}
	if err := resp.Body.Close(); err != nil {
		return fmt.Errorf("failed to close MCP response before hooks: %w", err)
	}
	originalBody := body
	if len(body) > 0 {
		body = h.filterResponseMessage(body, hookOriginClient)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if !bytes.Equal(body, originalBody) {
		resp.ContentLength = int64(len(body))
		clearMCPHookResponseHeaders(resp.Header)
		resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	}
	return nil
}

func clearMCPHookResponseHeaders(header http.Header) {
	header.Del("Content-Encoding")
	header.Del("Content-Length")
	header.Del("Digest")
	header.Del("Content-MD5")
	header.Del("ETag")
}

func (h *hookProcessor) filterResponseMessage(body []byte, origin hookOrigin) []byte {
	var wireMessage mcp.Message
	if decodeMCPHookMessage(body, &wireMessage) != nil || wireMessage.Method != "" {
		return body
	}

	request, ok, err := h.takePendingRequest(wireMessage.ID, origin)
	if err != nil {
		return mcpHookErrorResponse(wireMessage, "response", err)
	}
	if !ok {
		return body
	}

	hookMessage := wireMessage
	hookMessage.Method = request.message.Method
	hookMessage.HookMutations = cloneMCPHookMutations(request.mutations)
	result := h.run(hookMessage, request.message.Method, request.name, "response", request.mutations, request.genericCall, request.message.Params)
	result.captureBody(body)

	if result.err != nil {
		hookErr := result.err
		result.responseChanged = true
		result.err = fmt.Errorf("failed to call response hooks: %w", hookErr)
		body = mcpHookErrorResponse(wireMessage, "response", hookErr)
		h.audit.recordResponseHooks(mcp.MessageIDString(wireMessage.ID), result)
		return body
	}
	if !result.mutated && len(result.mutations) == 0 {
		h.audit.recordResponseHooks(mcp.MessageIDString(wireMessage.ID), result)
		return body
	}

	message := result.message
	message.JSONRPC = wireMessage.JSONRPC
	message.ID = wireMessage.ID
	message.Method = wireMessage.Method
	message.HookMutations = cloneMCPHookMutations(result.mutations)
	if err := addMCPHookMutationsMeta(&message); err != nil {
		result.responseChanged = true
		result.err = err
		body = mcpHookErrorResponse(wireMessage, "response", err)
		h.audit.recordResponseHooks(mcp.MessageIDString(wireMessage.ID), result)
		return body
	}

	filtered, err := json.Marshal(message)
	if err != nil {
		result.responseChanged = true
		result.err = fmt.Errorf("failed to marshal response mutated by MCP hook: %w", err)
		body = mcpHookErrorResponse(wireMessage, "response", result.err)
		h.audit.recordResponseHooks(mcp.MessageIDString(wireMessage.ID), result)
		return body
	}
	// Mutation metadata can change the wire response when only the request was
	// mutated. That does not mean a response hook mutated the response body.
	result.responseChanged = result.mutated
	h.audit.recordResponseHooks(mcp.MessageIDString(wireMessage.ID), result)
	return filtered
}

func (h *hookProcessor) filterRequestMessage(body []byte, wireMessage mcp.Message) []byte {
	filtered, err := h.filterRequest(body, wireMessage, hookOriginServer)
	filtered.hooks.captureBody(body)
	auditID := mcp.MessageIDString(wireMessage.ID)

	if filtered.hooks.err != nil {
		filtered.hooks.err = fmt.Errorf("failed to call request hooks: %w", filtered.hooks.err)
		h.audit.recordStreamRequestHooks(auditID, filtered.hooks)
		return filtered.body
	}
	if err != nil {
		filtered.hooks.err = err
		h.audit.recordStreamRequestHooks(auditID, filtered.hooks)
		return mcpHookErrorResponse(wireMessage, "request", err)
	}

	if err := h.store.save(h.ctx, h.sessionID, filtered.requestID, hookOriginServer, filtered.request); err != nil {
		filtered.hooks.err = err
		h.audit.recordStreamRequestHooks(auditID, filtered.hooks)
		return mcpHookErrorResponse(wireMessage, "request", err)
	}
	h.audit.recordStreamRequestHooks(auditID, filtered.hooks)
	return filtered.body
}

func (h *hookProcessor) filterRequest(body []byte, wireMessage mcp.Message, origin hookOrigin) (filteredRequest, error) {
	hookMessage := wireMessage
	genericCall := origin == hookOriginClient && h.resolved != nil && wireMessage.Method == "tools/call"
	if genericCall {
		var err error
		hookMessage, err = h.resolved.hookMessage(wireMessage)
		if err != nil {
			return filteredRequest{}, err
		}
	}
	// Parse what the request selects once, here, and once more only if a filter rewrites it.
	action := parseMCPHookAction(hookMessage, false)
	name := action.name
	if genericCall {
		name = h.resolved.name
	}
	authorization := h.authorize(hookMessage, action, origin)
	if authorization.err != nil {
		return filteredRequest{body: mcpHookErrorResponse(wireMessage, "request", authorization.err), hooks: authorization}, nil
	}
	result := h.run(hookMessage, wireMessage.Method, name, "request", nil, genericCall, nil)
	result.statuses = append(authorization.statuses, result.statuses...)
	filteredAction, filteredParsed := action, false
	if result.err == nil && !sameMCPHookMessage(hookMessage, result.message) && (h.hooks.HasAuthorization() || !genericCall) {
		filteredAction, filteredParsed = parseMCPHookAction(result.message, h.hooks.HasAuthorization()), true
	}
	if result.err == nil && h.retargetsAuthorization(hookMessage, result.message, action, filteredAction, origin, len(authorization.statuses) > 0) {
		result.err = &authorizationError{retargeted: true}
	}
	if result.err != nil {
		return filteredRequest{body: mcpHookErrorResponse(wireMessage, "request", result.err), hooks: result}, nil
	}

	message := result.message
	if genericCall {
		if result.mutated {
			var err error
			message, err = h.resolved.restoreHookMutation(wireMessage, message)
			if err != nil {
				result.err = err
				result.message = wireMessage
				result.mutated = false
				return filteredRequest{body: mcpHookErrorResponse(wireMessage, "request", err), hooks: result}, nil
			}
		} else {
			message = wireMessage
		}
		result.message = message
	}
	if result.mutated {
		if origin == hookOriginServer {
			message.JSONRPC = wireMessage.JSONRPC
			message.ID = wireMessage.ID
			message.Method = wireMessage.Method
		}
		var err error
		body, err = json.Marshal(message)
		if err != nil {
			return filteredRequest{hooks: result}, fmt.Errorf("failed to marshal request mutated by MCP hook: %w", err)
		}
	}

	requestID, _ := mcpHookMessageID(message.ID)
	requestName := name
	if !genericCall {
		switch {
		case sameMCPHookMessage(message, hookMessage):
			requestName = action.name
		case filteredParsed && sameMCPHookMessage(message, result.message):
			requestName = filteredAction.name
		default:
			requestName = parseMCPHookAction(message, false).name
		}
	}
	return filteredRequest{
		body: body,
		request: pendingRequest{
			message: message, name: requestName, genericCall: genericCall, mutations: cloneMCPHookMutations(result.mutations),
		},
		requestID: requestID,
		hooks:     result,
	}, nil
}

func (h *hookProcessor) takePendingRequest(wireID any, origin hookOrigin) (pendingRequest, bool, error) {
	requestID, ok := mcpHookMessageID(wireID)
	if !ok {
		return pendingRequest{}, false, nil
	}
	if origin == hookOriginClient && h.request != nil && requestID == h.requestID {
		request := *h.request
		h.request = nil
		h.store.delete(h.ctx, h.sessionID, requestID, origin)
		return request, true, nil
	}
	request, found, err := h.store.loadAndDelete(h.ctx, h.sessionID, requestID, origin)
	if err != nil || !found {
		return pendingRequest{}, found, err
	}
	return request, true, nil
}

func (e *hookBlockedError) Error() string {
	return fmt.Sprintf("MCP %s blocked by hook: %s", e.direction, strings.Join(e.reasons, "; "))
}

// run runs the matching hook chain. Server-backed filters run on the hook runner and
// guardrail filters run in-process, in the chain's order. genericCall is true for a vMCP's
// generic tool call, and requestParams are the params of the request a response answers.
func (h *hookProcessor) run(message mcp.Message, method, name, direction string, priorMutations map[string]mcp.HookMutation, genericCall bool, requestParams json.RawMessage) hookResult {
	if len(h.hooks) == 0 {
		return hookResult{message: message, mutations: cloneMCPHookMutations(priorMutations)}
	}

	var (
		errs       []error
		statuses   []hookStatus
		mutations  = cloneMCPHookMutations(priorMutations)
		mutated    bool
		current    = message
		rejections []string
	)
	message.HookMutations = cloneMCPHookMutations(mutations)
	hookResponse := mcp.SessionMessageHook{Accept: true, Message: &message}
	params := map[string]string{
		"name": name, "direction": direction, "callOnError": strconv.FormatBool(message.Error != nil), "method": method,
	}
	for _, hook := range h.hooks {
		if !hook.Matches(method, params) && !matchesGenericCallHook(hook, method, params, genericCall) {
			continue
		}
		for _, target := range hook.Targets {
			var (
				output  *mcp.SessionMessageHook
				hookErr error
				tool    = target.Target
			)
			if target.Guardrail != nil {
				tool = guardrailHookTool
				output, hookErr = h.guardrails.run(h.ctx, target, *hookResponse.Message, method, name, direction, requestParams)
			} else {
				output, hookErr = h.runner.RunHook(h.ctx, h.servers, hookResponse, target.Target)
			}
			if hookErr != nil {
				errs = append(errs, fmt.Errorf("failed to run hook %s: %w", cmp.Or(target.Name, target.Target), hookErr))
				continue
			}
			if output == nil {
				continue
			}
			response := *output

			if response.Mutated && target.MutateDisallowed {
				if response.Reason != "" {
					response.Reason += "; "
				}
				response.Reason += "mutation not allowed by hook configuration, implicit rejection"
				response.Accept = false
				response.Mutated = false
			}

			status := "ok"
			if !response.Accept {
				status = "rejected"
			} else if response.Mutated {
				status = "mutated"
			}
			statuses = append(statuses, hookStatus{
				typeName: direction, method: method, name: cmp.Or(target.Name, hook.Name), tool: tool, status: status, message: response.Reason,
			})

			if !response.Accept {
				reason := strings.TrimSpace(response.Reason)
				if reason == "" {
					reason = fmt.Sprintf("hook %q did not provide a reason", target.Target)
				}
				rejections = append(rejections, reason)
			}
			if response.Mutated && response.Message != nil {
				if string(response.Message.Result) == "null" {
					response.Message.Result = nil
				}
				if string(response.Message.Params) == "null" {
					response.Message.Params = nil
				}
				if mutations == nil {
					mutations = make(map[string]mcp.HookMutation)
				}
				mutation := mutations[direction]
				mutation.Mutated = true
				if response.Reason != "" {
					mutation.Reasons = append(mutation.Reasons, response.Reason)
				}
				mutations[direction] = mutation
				response.Message.HookMutations = cloneMCPHookMutations(mutations)
				current = *response.Message
				mutated = true
			} else {
				response.Message = &current
			}
			hookResponse = response
		}
	}

	if hookResponse.Message == nil {
		hookResponse.Message = &message
	}
	if len(rejections) > 0 {
		errs = append(errs, &hookBlockedError{direction: direction, reasons: rejections})
	}
	return hookResult{
		message: *hookResponse.Message, mutations: mutations, statuses: statuses, mutated: mutated, err: errors.Join(errs...),
	}
}

func (r *hookResult) captureBody(originalBody []byte) {
	r.originalBody = jsonBody(originalBody)
	if r.mutated {
		if body, err := json.Marshal(r.message); err == nil {
			r.mutatedBody = jsonBody(body)
		}
	}
}

func cloneMCPHookMutations(mutations map[string]mcp.HookMutation) map[string]mcp.HookMutation {
	if len(mutations) == 0 {
		return nil
	}
	result := make(map[string]mcp.HookMutation, len(mutations))
	for direction, mutation := range mutations {
		mutation.Reasons = slices.Clone(mutation.Reasons)
		result[direction] = mutation
	}
	return result
}

func mcpHookMessageID(id any) (string, bool) {
	if id == nil {
		return "", false
	}
	data, err := json.Marshal(id)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// parseMCPHookAction reads what message selects. checkAmbiguity also reads params for case
// variants of selector fields, which only a rewritten request needs while an authorization
// filter is attached.
func parseMCPHookAction(message mcp.Message, checkAmbiguity bool) mcpHookAction {
	var action mcpHookAction
	if checkAmbiguity {
		action.ambiguous = hasAmbiguousSelectorFields(message.Params)
	}
	switch message.Method {
	case "tools/call", "prompts/get":
		var params struct {
			Name string `json:"name"`
		}
		if decodeMCPHookJSON(message.Params, &params) != nil || params.Name == "" {
			action.err = errInvalidMCPOperationSelector
			return action
		}
		key := "tool"
		if message.Method == "prompts/get" {
			key = "prompt"
		}
		action.name = params.Name
		action.properties = map[string]any{key: params.Name}
	case "resources/read", "resources/subscribe", "resources/unsubscribe":
		var params struct {
			URI string `json:"uri"`
		}
		if decodeMCPHookJSON(message.Params, &params) != nil || params.URI == "" {
			action.err = errInvalidMCPOperationSelector
			return action
		}
		action.name = params.URI
		action.properties = map[string]any{"uri": params.URI}
	case "completion/complete":
		var params struct {
			Ref struct {
				Type string          `json:"type"`
				Name json.RawMessage `json:"name"`
				URI  json.RawMessage `json:"uri"`
			} `json:"ref"`
			Argument struct {
				Name string `json:"name"`
			} `json:"argument"`
		}
		if decodeMCPHookJSON(message.Params, &params) != nil || params.Argument.Name == "" {
			action.err = errInvalidMCPOperationSelector
			return action
		}
		var key string
		var raw json.RawMessage
		switch params.Ref.Type {
		case "ref/prompt":
			key, raw = "name", params.Ref.Name
		case "ref/resource":
			key, raw = "uri", params.Ref.URI
		default:
			action.err = errInvalidMCPOperationSelector
			return action
		}
		var identifier string
		if decodeMCPHookJSON(raw, &identifier) != nil || identifier == "" {
			action.err = errInvalidMCPOperationSelector
			return action
		}
		action.properties = map[string]any{"ref": map[string]string{"type": params.Ref.Type, key: identifier}, "argument": params.Argument.Name}
	}
	return action
}

// hasAmbiguousSelectorFields reports whether params name an operation selector field, or a
// completion reference field, in another case.
func hasAmbiguousSelectorFields(params json.RawMessage) bool {
	// Values alias params rather than copying the arguments.
	var fields map[string]json.RawMessage
	if len(params) == 0 || parseMCPHookJSON(params, &fields, casejson.DontCopyRawMessage) != nil {
		return false
	}
	if hasCaseVariantFieldName(fields, "name", "uri", "arguments", "ref", "argument") {
		return true
	}
	var ref map[string]json.RawMessage
	return decodeMCPHookJSON(fields["ref"], &ref) == nil && hasCaseVariantFieldName(ref, "type", "name", "uri")
}

// sameMCPHookAction reports whether a and b select the same operation.
func sameMCPHookAction(a, b mcpHookAction) bool {
	return a.err == nil && b.err == nil && reflect.DeepEqual(a.properties, b.properties)
}

// sameMCPHookMessage reports whether a and b have the same method and params, so the
// action parsed for one holds for the other.
func sameMCPHookMessage(a, b mcp.Message) bool {
	return a.Method == b.Method && bytes.Equal(a.Params, b.Params)
}

func addMCPHookMutationsMeta(message *mcp.Message) error {
	if len(message.HookMutations) == 0 || len(message.Result) == 0 {
		return nil
	}

	var result map[string]any
	if err := json.Unmarshal(message.Result, &result); err != nil {
		return fmt.Errorf("failed to unmarshal response result to add hook mutation metadata: %w", err)
	}
	meta, ok := result["_meta"].(map[string]any)
	if !ok {
		meta = make(map[string]any)
	}
	meta[mcp.HookMutationsMetaKey] = message.HookMutations
	result["_meta"] = meta

	data, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("failed to marshal response result with hook mutation metadata: %w", err)
	}
	message.Result = data
	return nil
}

func mcpHookErrorResponse(request mcp.Message, direction string, hookErr error) []byte {
	jsonRPC := request.JSONRPC
	if jsonRPC == "" {
		jsonRPC = "2.0"
	}
	rpcError := mcp.ErrRPCUnknown.WithMessage("failed to call %q hooks: %v", direction, hookErr)
	if blockedErr, ok := errors.AsType[*hookBlockedError](hookErr); ok {
		rpcError = mcp.NewRPCError(mcp.ErrRPCUnknown.Code, blockedErr.Error())
	}
	if authErr, ok := errors.AsType[*authorizationError](hookErr); ok {
		rpcError = mcp.NewRPCError(mcp.ErrRPCUnknown.Code, authErr.Error())
	}
	data, err := json.Marshal(mcp.Message{
		JSONRPC: jsonRPC,
		ID:      request.ID,
		Error:   rpcError,
	})
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","error":{"code":-32001,"message":"JSON RPC unknown error: hook rejected message"}}`)
	}
	return data
}

func newHookSSEBody(source io.ReadCloser, hooks *hookProcessor) *hookSSEBody {
	return &hookSSEBody{source: source, reader: bufio.NewReader(source), hooks: hooks}
}

func (b *hookSSEBody) Read(p []byte) (int, error) {
	for len(b.output) == 0 {
		if b.terminalErr != nil {
			return 0, b.terminalErr
		}
		rawEvent, lines, err := readMCPHookSSEEvent(b.reader)
		if len(rawEvent) > 0 {
			b.output = b.transformEvent(rawEvent, lines)
		}
		if err != nil {
			b.terminalErr = err
		}
	}

	n := copy(p, b.output)
	b.output = b.output[n:]
	return n, nil
}

func (b *hookSSEBody) Close() error {
	return b.source.Close()
}

func (b *hookSSEBody) transformEvent(rawEvent []byte, lines []hookSSELine) []byte {
	var event string
	var data []string
	for _, line := range lines {
		if value, ok := strings.CutPrefix(line.value, "event:"); ok {
			event = strings.TrimSpace(value)
		} else if value, ok := strings.CutPrefix(line.value, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
	}
	if len(data) == 0 {
		return rawEvent
	}

	joined := []byte(strings.Join(data, "\n"))
	if event == "endpoint" {
		if endpoint, err := url.Parse(string(joined)); err == nil {
			if sessionID := mcpSessionID(nil, endpoint); sessionID != "" {
				b.hooks.sessionID = sessionID
			}
		}
		return rawEvent
	}

	var message mcp.Message
	if decodeMCPHookMessage(joined, &message) != nil {
		return rawEvent
	}
	var filtered []byte
	if message.Method != "" {
		filtered = b.hooks.filterRequestMessage(joined, message)
	} else {
		filtered = b.hooks.filterResponseMessage(joined, hookOriginClient)
	}
	if bytes.Equal(filtered, joined) {
		return rawEvent
	}

	var output bytes.Buffer
	wroteData := false
	for _, line := range lines {
		if _, ok := strings.CutPrefix(line.value, "data:"); ok {
			if !wroteData {
				output.WriteString("data: ")
				output.Write(filtered)
				output.WriteString(line.ending)
				wroteData = true
			}
			continue
		}
		output.WriteString(line.value)
		output.WriteString(line.ending)
	}
	return output.Bytes()
}

func readMCPHookSSEEvent(reader *bufio.Reader) ([]byte, []hookSSELine, error) {
	var (
		raw   bytes.Buffer
		lines []hookSSELine
	)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			raw.WriteString(line)
			value := strings.TrimSuffix(line, "\n")
			ending := line[len(value):]
			if trimmed, ok := strings.CutSuffix(value, "\r"); ok {
				value = trimmed
				ending = "\r" + ending
			}
			lines = append(lines, hookSSELine{value: value, ending: ending})
			if value == "" {
				return raw.Bytes(), lines, err
			}
		}
		if err != nil {
			return raw.Bytes(), lines, err
		}
	}
}
