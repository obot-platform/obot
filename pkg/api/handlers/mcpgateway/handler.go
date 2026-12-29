package mcpgateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/mmmcp"
	"github.com/obot-platform/mmmcp/component"
	componenthttp "github.com/obot-platform/mmmcp/component/http"
	mmmcpconfig "github.com/obot-platform/mmmcp/config"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/adminmcp"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/authz"
	"github.com/obot-platform/obot/pkg/api/operations"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/guardrails"
	"github.com/obot-platform/obot/pkg/jwt/persistent"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/mcp/attribution"
	"github.com/obot-platform/obot/pkg/principal"
	"github.com/obot-platform/obot/pkg/safehttp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/tunnel"
	"github.com/obot-platform/obot/pkg/version"
	vmcpaccess "github.com/obot-platform/obot/pkg/vmcp"
	"golang.org/x/oauth2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apiserver/pkg/authentication/user"
)

const (
	maxJSONRPCErrorRequestBody = 1 << 20

	// compositeWatchHeader marks the requests of the streams the composite keeps open to watch its components for
	// list changes. Only a composite caller's mark is trusted.
	compositeWatchHeader = "X-Obot-Composite-Watch"
)

var (
	errMCPServerRequiresConfiguration = errors.New("mcp server requires configuration")
	// errMCPServerIdle refuses a watch of a hosted server that idle shutdown stopped: watching must not wake it. A
	// real request starts it, and the watch's next retry then succeeds.
	errMCPServerIdle = errors.New("mcp server is idle")
	// errOwnerInterrupted answers a forwarded call whose owner went away after it may have received it.
	errOwnerInterrupted = errors.New("the vMCP owner became unavailable; the call may have run")
)

// ownerRequestCapture keeps the first bytes of a forwarded request body, enough for mcpJSONRPCErrorResponse to decode
// it or to see that it is too large. The transport may still be writing to it when the forward returns early.
type ownerRequestCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// handoffInstanceKey records, on a handoff restored by restoreHandoff, the connection it was forwarded to.
type handoffInstanceKey struct{}

type Handler struct {
	ctx                       context.Context
	cancel                    func()
	mcpSessionManager         *mcp.SessionManager
	globalTokenStore          mcp.GlobalTokenStore
	tokenService              *persistent.TokenService
	auditLogCollector         proxyAuditCollector
	composite                 *mmmcp.Composite
	adminMCP                  http.Handler
	hookRunner                mcp.HookRunner
	guardrails                *guardrails.Engine
	tunnelManager             *tunnel.Manager
	secretBindingAllowedLabel string
	serverURL                 string
	// watches is cancelled by StopCompositeWatches, which ends every watch stream this handler serves.
	watches     context.Context
	stopWatches context.CancelFunc
}

// mcpResponse keeps the client response and its audit representation together.
type mcpResponse struct {
	status  int
	headers http.Header
	body    []byte
}

// unavailableError reads as its message alone in a JSON-RPC error, and keeps its status for other requests.
type unavailableError struct{ *types.ErrHTTP }

func (r *mcpResponse) write(w http.ResponseWriter, audit *proxyAudit) {
	audit.recordRequest()
	for key, values := range r.headers {
		w.Header().Del(key)
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(r.status)
	_, _ = w.Write(r.body)
	if audit != nil {
		audit.entry.ResponseHeaders, _ = json.Marshal(sanitizedMCPHeaders(w.Header()))
	}
	audit.recordHTTPResponse(r.body, r.status, nil)
}

func mcpTextResponse(status int, message string) *mcpResponse {
	return &mcpResponse{
		status: status,
		headers: http.Header{
			"Content-Length":         nil,
			"Content-Type":           {"text/plain; charset=utf-8"},
			"X-Content-Type-Options": {"nosniff"},
		},
		body: []byte(message + "\n"),
	}
}

func mcpJSONResponse(body []byte) *mcpResponse {
	return &mcpResponse{
		status:  http.StatusOK,
		headers: http.Header{"Content-Type": {"application/json"}},
		body:    body,
	}
}

func mcpJSONRPCErrorResponse(req *http.Request, rpcErr error) *mcpResponse {
	call, _ := decodeMCPCall(req)
	return jsonRPCCallErrorResponse(call, rpcErr)
}

// decodeMCPCall returns the JSON-RPC call in req's body, or nil when it holds none. tooLarge reports a body that
// was not decoded because it exceeds maxJSONRPCErrorRequestBody.
func decodeMCPCall(req *http.Request) (call *jsonrpc.Request, tooLarge bool) {
	if req.Method != http.MethodPost || req.Body == nil {
		return nil, false
	}

	decoded, _, err := decodeMCPHookBody(req.Body, req.Header.Get("Content-Encoding"))
	if err != nil {
		return nil, false
	}

	defer decoded.Close()

	body, err := io.ReadAll(io.LimitReader(decoded, maxJSONRPCErrorRequestBody+1))
	if len(body) > maxJSONRPCErrorRequestBody {
		return nil, true
	}
	if err != nil {
		return nil, false
	}

	msg, err := jsonrpc.DecodeMessage(body)
	if err != nil {
		return nil, false
	}

	call, ok := msg.(*jsonrpc.Request)
	if !ok || call == nil || !call.IsCall() {
		return nil, false
	}
	return call, false
}

// jsonRPCCallErrorResponse answers call with rpcErr on its id, or returns nil for a nil call.
func jsonRPCCallErrorResponse(call *jsonrpc.Request, rpcErr error) *mcpResponse {
	if call == nil {
		return nil
	}

	response, err := jsonrpc.EncodeMessage(&jsonrpc.Response{
		ID: call.ID,
		Error: &jsonrpc.Error{
			Code:    jsonrpc.CodeInternalError,
			Message: rpcErr.Error(),
		},
	})
	if err != nil {
		return nil
	}

	return mcpJSONResponse(response)
}

// A nil response leaves error handling to the caller, for example for notifications
// or requests that cannot be decoded as a JSON-RPC call.
func genericToolCallErrorResponse(req api.Context, callErr error) *mcpResponse {
	if errors.Is(callErr, errMCPBatchUnsupported) || errors.Is(callErr, errMCPCaseVariantFieldNames) {
		return mcpTextResponse(http.StatusBadRequest, callErr.Error())
	}
	if failed, ok := errors.AsType[*failedGenericToolCall](callErr); ok {
		result, err := json.Marshal(failed.result)
		if err != nil {
			return nil
		}
		body, err := json.Marshal(mcp.Message{JSONRPC: "2.0", ID: failed.id, Result: result})
		if err != nil {
			return nil
		}
		return mcpJSONResponse(body)
	}
	if authErr, ok := errors.AsType[*mmmcp.AuthorizationError](callErr); ok && authErr.StatusCode == http.StatusUnauthorized {
		return mcpAuthRequiredResponse(req, false)
	}
	return mcpJSONRPCErrorResponse(req.Request, callErr)
}

func handleGenericToolCallError(req api.Context, audit *proxyAudit, callErr error) bool {
	response := genericToolCallErrorResponse(req, callErr)
	if response == nil {
		audit.recordRequest()
		audit.recordTransportError(callErr, http.StatusInternalServerError)
		return false
	}
	response.write(req.ResponseWriter, audit)
	return true
}

func compositeLoopbackURLs(serverURL, mcpServerName string, transform func(string) string) (audienceURL, targetURL string) {
	audienceURL = fmt.Sprintf("%s/mcp-connect-composite/%s", strings.TrimSuffix(serverURL, "/"), mcpServerName)
	return audienceURL, transform(audienceURL)
}

func NewHandler(ctx context.Context, mcpSessionManager *mcp.SessionManager, globalTokenStore mcp.GlobalTokenStore, tokenService *persistent.TokenService, auditLogCollector proxyAuditCollector, serverURL, dsn, secretBindingAllowedLabel string, tunnelManager *tunnel.Manager, authorizationURLs func(api.Context) ([]mmmcp.AuthorizationURL, error), guardrailEngine *guardrails.Engine, authProviders adminmcp.AuthProviderLocator) (*Handler, error) {
	ctx, cancel := context.WithCancel(ctx)

	var componentAuth componenthttp.OAuthHandlerProvider
	if tokenService != nil {
		componentAuth = compositeComponentAuth{
			ctx:    ctx,
			tokens: tokenService,
		}
	}

	composite, err := mmmcp.New(ctx, &mmmcpconfig.Config{}, mmmcp.Options{
		Logger:                slog.Default(),
		DSN:                   dsn,
		ForwardClientInfo:     true,
		OAuth:                 componentAuth,
		AuthorizationURLs:     compositeAuthorizationURLs(authorizationURLs),
		AuthorizationResponse: compositeAuthorizationResponse(mcpSessionManager),
		ClientInfo: &gomcp.Implementation{
			Name:    "Obot MCP Gateway",
			Version: version.Get().String(),
		},
		WatchHeaders: map[string]string{compositeWatchHeader: "true"},
	})
	if err != nil {
		cancel()

		return nil, fmt.Errorf("failed to create composite MCP server: %w", err)
	}

	watches, stopWatches := context.WithCancel(context.Background())
	return &Handler{
		ctx:                       ctx,
		cancel:                    cancel,
		watches:                   watches,
		stopWatches:               stopWatches,
		mcpSessionManager:         mcpSessionManager,
		globalTokenStore:          globalTokenStore,
		tokenService:              tokenService,
		auditLogCollector:         auditLogCollector,
		composite:                 composite,
		adminMCP:                  adminmcp.NewHandler(authProviders),
		hookRunner:                mcp.NewHookRunner(mcpSessionManager),
		guardrails:                guardrailEngine,
		tunnelManager:             tunnelManager,
		secretBindingAllowedLabel: secretBindingAllowedLabel,
		serverURL:                 serverURL,
	}, nil
}

// Close releases the MMMCP composite server and its component resources.
func (h *Handler) Close() error {
	if h == nil {
		return nil
	}

	if h.cancel != nil {
		h.cancel()
	}
	h.StopCompositeWatches()
	if h.tunnelManager != nil {
		h.tunnelManager.CloseCompositeSessions()
	}

	if h.composite != nil {
		return h.composite.Close()
	}

	return nil
}

// StopCompositeWatches ends the watch streams this handler serves, and any it is asked to serve from now on, without
// closing the composite. The composite keeps a catalog's streams to its components open until the catalog goes idle,
// and they reach the components through this replica's own listener: a graceful shutdown would otherwise wait on
// them until its deadline. Other requests, the composite's own included, are left to finish. The composite reopens
// a stream with backoff, and while the listener is closed that fails, which only falls back to TTL freshness.
func (h *Handler) StopCompositeWatches() {
	if h != nil && h.stopWatches != nil {
		h.stopWatches()
	}
}

// forwardPublicVMCP selects the owner for an already authorized public vMCP
// request. The owner resolves component configuration and runs the MCP pipeline.
func (h *Handler) forwardPublicVMCP(req api.Context, vmcp *v1.VMCP, instance *v1.VMCPInstance) error {
	// Connections are stored under the caller's encoded principal, as the owner looks them up.
	userID, err := principal.CallerOwner(req.User)
	if err != nil {
		return err
	}
	// A canonical vMCP URL may authorize access to the vMCP without selecting
	// an instance. Affinity uses the caller's instance name, so look it up
	// and create a connection only when the caller has none.
	if instance == nil {
		instance, err = vmcpaccess.FindInstance(req.Context(), req.Storage, vmcp.Namespace, vmcp.Name, userID)
		if err == nil && instance == nil {
			if len(vmcp.Spec.Manifest.Components) == 0 {
				err = types.NewErrBadRequest("cannot connect to a VMCP without components")
			} else if err = mcp.CheckVMCPStaticOAuth(vmcp, nil, req.User); err == nil {
				instance, err = mcp.CreateVMCPConnection(req.Context(), req.Storage, vmcp, userID)
			}
		}
		if err != nil {
			// Answer as the owner's deployment would, so a plan refusal reaches the client as a JSON-RPC error.
			err = deploymentError(err)
			if response := mcpJSONRPCErrorResponse(req.Request, err); response != nil {
				response.write(req.ResponseWriter, nil)
				return nil
			}
			return err
		}
	}

	if h.tokenService == nil {
		return errors.New("forwarding a vMCP request needs the token service")
	}
	// The owner reads only the host and path the client used.
	publicURL := url.URL{Host: req.Host, Path: req.URL.Path, RawPath: req.URL.RawPath}
	token, err := compositeHandoffToken(req.Context(), h.tokenService, req.User, publicURL.String(), instance.Name, req.PathValue("mcp_id"), time.Now())
	if err != nil {
		return err
	}
	key := tunnel.CompositeSessionKey(instance.Name)
	operation := "claim"
	if !h.tunnelManager.HasCompositeSession(key) {
		err = h.tunnelManager.ClaimCompositeSession(req.Context(), h.ctx, key)
	}
	var mayHaveReachedOwner bool
	// The body streams to the owner; a copy is kept to answer a call the owner may have run on its own id.
	var captured ownerRequestCapture
	if err == nil {
		operation = "forward"
		// Leave http.NoBody as it is: the forwarder sends it without a body.
		if req.Request.Body != nil && req.Request.Body != http.NoBody {
			req.Request.Body = struct {
				io.Reader
				io.Closer
			}{io.TeeReader(req.Request.Body, &captured), req.Request.Body}
		}
		mayHaveReachedOwner, err = h.tunnelManager.ForwardPublicComposite(req.ResponseWriter, req.Request, key, instance.Name, token)
	}
	if err == nil {
		return nil
	}

	slog.WarnContext(req.Context(), "vMCP owner forwarding failed",
		"operation", operation, "vmcp_id", vmcp.Name, "instance_id", instance.Name,
		"method", req.Method, "may_have_reached_owner", mayHaveReachedOwner)

	// A call the owner may have run must not look like a 503, which clients retry.
	if mayHaveReachedOwner {
		if response := ownerInterruptedResponse(req.Request, captured.Bytes()); response != nil {
			response.write(req.ResponseWriter, nil)
			return nil
		}
	}

	// Write an ingress audit entry only when delivery failed before the owner
	// could audit the request. If delivery is uncertain, the warning above
	// records the failure without risking a duplicate audit entry.
	if !mayHaveReachedOwner {
		if h.auditLogCollector != nil {
			entry := buildMCPProxyAuditEntry(req.Request, map[string]string{
				"mcpID": vmcp.Name, "mcpServerDisplayName": vmcp.Spec.Manifest.DisplayName, "userID": userID,
			})
			entry.CallType = "transport/error"
			entry.ResponseStatus = http.StatusServiceUnavailable
			entry.Error = "composite owner is unavailable"
			entry.SetProcessingTime()
			h.auditLogCollector.CollectMCPProxyAuditEntry(entry, true, "", "")
		}
	}
	http.Error(req.ResponseWriter, "composite owner is unavailable", http.StatusServiceUnavailable)
	return nil
}

func (c *ownerRequestCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := maxJSONRPCErrorRequestBody + 1 - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// Bytes returns a copy of what has been captured so far.
func (c *ownerRequestCapture) Bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.buf.Bytes())
}

// ownerInterruptedResponse answers captured, the body of req that was forwarded to an owner which then went away,
// when the owner may have run it: a JSON-RPC call with an error on its id, and a body too large to read the id from
// with a 500, which clients don't retry as they do 502, 503 and 504. It returns nil for a call that is safe to
// repeat, which keeps the retryable 503, and for anything else.
func ownerInterruptedResponse(req *http.Request, captured []byte) *mcpResponse {
	replay := req.Clone(req.Context())
	replay.Body = io.NopCloser(bytes.NewReader(captured))
	call, tooLarge := decodeMCPCall(replay)
	if tooLarge || len(captured) > maxJSONRPCErrorRequestBody {
		return mcpTextResponse(http.StatusInternalServerError, errOwnerInterrupted.Error())
	}
	if call == nil || call.Method == "initialize" || call.Method == "ping" || strings.HasSuffix(call.Method, "/list") {
		return nil
	}
	return jsonRPCCallErrorResponse(call, errOwnerInterrupted)
}

// Proxy serves the public MCP route. A vMCP request is forwarded to the
// replica that owns its connection, so that one catalog supplies its tools for
// both policy and execution.
func (h *Handler) Proxy(req api.Context) error {
	return h.proxy(req, false)
}

// ProxyComposite serves the internal composite route: public vMCP requests
// another replica forwarded to this connection's owner, and scoped composite
// traffic, which runs here only on its owner.
func (h *Handler) ProxyComposite(req api.Context) error {
	// Only the owner's own loopback and its tunnel deliver composite traffic, and both mark it.
	throughTunnel := h.tunnelManager.CompositeTunnelRequest(req.Request)
	if _, valid := h.tunnelManager.ConsumeCompositeOwnerRequest(req.Request); !valid {
		http.Error(req.ResponseWriter, "invalid composite owner marker", http.StatusForbidden)
		return nil
	}
	// The tunnel delivers only handoffs, and a handoff arrives only through it: neither a loopback token sent through
	// the tunnel nor a handoff token sent to the local loopback runs here.
	handoff := slices.Contains(req.User.GetGroups(), types.GroupVMCPHandoff)
	if handoff != throughTunnel {
		http.Error(req.ResponseWriter, "invalid composite forwarding", http.StatusForbidden)
		return nil
	}
	if handoff {
		public, caller, err := restoreHandoff(req.Request, req.User)
		if err != nil {
			http.Error(req.ResponseWriter, "invalid composite forwarding", http.StatusForbidden)
			return nil
		}
		req.Request, req.User = public, caller
	}
	return h.proxy(req, true)
}

// restoreHandoff returns the public request that caller's signed handoff token names, and caller without the handoff
// group. The token must be bound to this connection.
func restoreHandoff(r *http.Request, caller user.Info) (*http.Request, user.Info, error) {
	instance, extra := r.PathValue("mcp_id"), caller.GetExtra()
	public, err := url.Parse(cmp.Or(extra["resource"]...))
	if err != nil {
		return nil, nil, err
	}
	id, ok := strings.CutPrefix(public.Path, "/mcp-connect/")
	if !ok || id == "" || strings.Contains(id, "/") || public.Host == "" || !slices.Equal(extra["mcp_id"], []string{instance}) {
		return nil, nil, errors.New("the handoff token is not bound to this connection")
	}
	r = r.WithContext(context.WithValue(r.Context(), handoffInstanceKey{}, instance))
	r.URL = &url.URL{Path: public.Path, RawPath: public.RawPath, RawQuery: r.URL.RawQuery, ForceQuery: r.URL.ForceQuery}
	r.Host = public.Host
	r.RequestURI = r.URL.RequestURI()
	r.RemoteAddr = cmp.Or(r.Header.Get(tunnel.HandoffClientAddrHeader), r.RemoteAddr)
	r.Header.Del(tunnel.HandoffClientAddrHeader)
	r.SetPathValue("mcp_id", id)
	// The token carries only the handoff group. Delivered through this owner's tunnel, its caller is the MCP caller
	// ingress admitted.
	groups := slices.DeleteFunc(slices.Clone(caller.GetGroups()), func(group string) bool { return group == types.GroupVMCPHandoff })
	for _, group := range []string{types.GroupMCP, types.GroupAuthenticated} {
		if !slices.Contains(groups, group) {
			groups = append(groups, group)
		}
	}
	return r, &user.DefaultInfo{
		Name:   caller.GetName(),
		UID:    caller.GetUID(),
		Groups: groups,
		Extra:  extra,
	}, nil
}

// handoffInstance returns the connection a handoff restored by restoreHandoff was forwarded to, or "".
func handoffInstance(r *http.Request) string {
	instance, _ := r.Context().Value(handoffInstanceKey{}).(string)
	return instance
}

// proxy forwards a public vMCP request to the replica that owns its connection,
// unless this replica is that owner, and serves every other request here.
func (h *Handler) proxy(req api.Context, owner bool) error {
	isCompositeRequest := strings.HasPrefix(req.URL.Path, "/mcp-connect-composite/")
	internalComposite := authz.IsCompositeMCPRequest(req.User, req.PathValue("mcp_id"))
	if !req.UserIsAuthenticated() {
		mcpAuthRequiredResponse(req, false).write(req.ResponseWriter, nil)

		return nil
	}

	// Authorization has already checked component membership. Only signed,
	// scoped composite callers may supply attribution generated at the outer gateway.
	if !internalComposite {
		attribution.Strip(req.Request.Header)
	}
	if !isCompositeRequest {
		h.tunnelManager.ConsumeCompositeOwnerRequest(req.Request)
	}

	// Only handlers built without a tunnel manager, in tests, skip forwarding; a vMCP request can't be served without one.
	if !owner && h.tunnelManager != nil {
		// Resolved as authorization did, which already checked access to it.
		vmcp, instance, err := vmcpaccess.ResolveConnectID(req.Context(), req.Storage, req.PathValue("mcp_id"), req.User.GetUID())
		if err != nil {
			return err
		}
		if vmcp != nil {
			return h.forwardPublicVMCP(req, vmcp, instance)
		}
	}
	return h.serve(req)
}

// serve runs an MCP request's pipeline on this replica.
func (h *Handler) serve(req api.Context) error {
	isCompositeRequest := strings.HasPrefix(req.URL.Path, "/mcp-connect-composite/")
	internalComposite := authz.IsCompositeMCPRequest(req.User, req.PathValue("mcp_id"))
	ownerInstance := handoffInstance(req.Request)
	// A listen stream, or any request of a session the composite opened to watch a component, only watches it.
	if req.Request.Header.Get("Mcp-Method") == "subscriptions/listen" || internalComposite && req.Request.Header.Get(compositeWatchHeader) != "" {
		ctx, cancel := context.WithCancel(mcp.ContextForWatch(req.Context()))
		defer cancel()
		if h.watches != nil {
			defer context.AfterFunc(h.watches, cancel)()
		}
		req.Request = req.WithContext(ctx)
	}
	req.Request.Header.Del(compositeWatchHeader)

	serverConfig, err := h.ensureServerIsDeployed(req)
	if err != nil {
		if errors.Is(err, errMCPServerRequiresConfiguration) {
			return nil
		}
		if errors.Is(err, errMCPServerIdle) {
			http.Error(req.ResponseWriter, err.Error(), http.StatusServiceUnavailable)

			return nil
		}
		// An agent that is not set up for the vMCP learns why, before any MCP exchange, instead of being challenged.
		if notReady, ok := errors.AsType[*vmcpaccess.AgentNotReadyError](err); ok {
			agentReadinessResponse(notReady.Failure()).write(req.ResponseWriter, nil)

			return nil
		}
		// The preconfigured OAuth the vMCP holds for this component no longer works for an agent. The agent is refused
		// the component, never connected without the grant.
		if grantErr, ok := errors.AsType[*mcp.PreconfiguredOAuthError](err); ok {
			preconfiguredOAuthInvalidResponse(req, grantErr.ComponentID).write(req.ResponseWriter, nil)

			return nil
		}

		err = deploymentError(err)
		if response := mcpJSONRPCErrorResponse(req.Request, err); response != nil {
			response.write(req.ResponseWriter, nil)

			return nil
		}

		return err
	}

	if serverConfig.Runtime == types.RuntimeBuiltin {
		h.serveAdminMCP(req, serverConfig)
		return nil
	}

	var (
		token       string
		tokenSource oauth2.TokenSource
		now         = time.Now()
		// pairCall is the call of a request that authorizes with the upstream account a user connected through an agent
		// (usesPairToken), so that it can be answered with a tool error when the account no longer works.
		pairCall    *mcpCall
		pairToken   = !isCompositeRequest && serverConfig.Runtime != types.RuntimeVMCP && usesPairToken(serverConfig)
		localHeader string
		capability  string
	)
	if pairToken {
		pairCall = peekMCPCall(req.Request)
	}
	if !isCompositeRequest {
		if serverConfig.Runtime == types.RuntimeVMCP {
			if ownerInstance == "" {
				return types.NewErrHTTP(http.StatusServiceUnavailable, "composite connection changed")
			}
			compositeAudienceURL, _ := compositeLoopbackURLs(h.serverURL, serverConfig.MCPServerName, h.mcpSessionManager.TransformObotHostname)
			serverConfig.URL, localHeader, capability = h.tunnelManager.LocalCompositeTarget(serverConfig.MCPServerName)

			authorizedMCPIDs := make([]string, 0, len(serverConfig.Components))

			for _, component := range serverConfig.Components {
				authorizedMCPIDs = append(authorizedMCPIDs, component.ConnectID())
			}

			// In order for the loopback to work, we need to authenticate as a composite MCP server.
			token, err = compositeLoopbackToken(req.Context(), h.tokenService, req.User, compositeAudienceURL, serverConfig.MCPServerName, authorizedMCPIDs, req.PathValue("mcp_id"), now)
			if err != nil {
				return err
			}
		} else {
			// Token refreshes go to the server-supplied token endpoint, so they use a client
			// with the admin's egress policy and the server's network path, and none of the
			// server's configured headers.
			refreshClient, err := h.mcpSessionManager.OAuthClientForServer(serverConfig)
			if err != nil {
				return fmt.Errorf("failed to get HTTP client for token refresh: %w", err)
			}

			// A connection to a component that the vMCP preconfigures OAuth for uses the vMCP's grant, which the session
			// manager selected for it, whoever's connection it is. Otherwise a user's uses the user's own token, and an
			// agent's none (ServerConfig.OAuthTokenKey).
			if tokenOwner, tokenMCPID, ok := serverConfig.OAuthTokenKey(); ok {
				tokenStore := h.globalTokenStore.ForUserAndMCP(tokenOwner, tokenMCPID, serverConfig.URL, serverConfig.TunnelName)
				tokenSource, err = tokenStore.TokenSource(context.WithValue(h.ctx, oauth2.HTTPClient, refreshClient))
				if err == nil && (serverConfig.OAuthGrant != nil || pairToken) && tokenSource != nil {
					// Many users and agents share a vMCP's grant, so it is refreshed, if it must be, before the request
					// is proxied: a refresh the provider refuses fails the component for everyone who uses the grant,
					// with no one asked to authorize it but an administrator, and one that fails for a reason that may
					// pass is a 503, not a proxy error. The account a user connected through an agent is refreshed first
					// as well, so that the agent acting for them learns that it must ask the user to connect it again.
					_, err = tokenSource.Token()
				}
				if pairToken && err != nil {
					if mcp.RefusedRefresh(err) {
						forgetRefusedPairToken(req, tokenStore, tokenOwner, tokenMCPID)
						vmcpID, componentID := pairComponent(req, serverConfig)
						delegatedSetupBrokenResponse(req, pairCall, vmcpID, componentID).write(req.ResponseWriter, nil)
						return nil
					}
					slog.WarnContext(req.Context(), "Failed to refresh an upstream account connected through an agent", "mcpID", tokenMCPID, "error", refreshFailure(err))
					http.Error(req.ResponseWriter, "the upstream account could not be refreshed; retry later", http.StatusServiceUnavailable)
					return nil
				}
				if grant := serverConfig.OAuthGrant; grant != nil && err != nil {
					if errors.Is(err, mcp.ErrOAuthGrantInvalid) {
						preconfiguredOAuthInvalidResponse(req, grant.ComponentID).write(req.ResponseWriter, nil)
						return nil
					}
					slog.WarnContext(req.Context(), "Failed to get the token of a vMCP preconfigured OAuth grant", "mcpID", grant.MCPID, "error", err)
					http.Error(req.ResponseWriter, "the upstream OAuth grant could not be refreshed; retry later", http.StatusServiceUnavailable)
					return nil
				}
				if err != nil {
					return fmt.Errorf("failed to get token source: %w", err)
				}
			}
		}

		// At the outer vMCP gateway, derive attribution for this frontend request.
		// At a component gateway, select the trusted values forwarded by mmmcp;
		// re-deriving them from its pooled JWT would restore the opening caller.
		var obotHeaders http.Header
		if internalComposite && serverConfig.Runtime != types.RuntimeVMCP {
			// The connection's JWT can belong to an earlier request. Use only the
			// trusted forwarded values selected by this component, including omissions.
			obotHeaders = attribution.Selected(req.Request.Header, serverConfig.Runtime, serverConfig.InjectObotHeaders)
			attribution.Strip(req.Request.Header)
		} else if types.SupportsObotHeaders(serverConfig.Runtime) || serverConfig.Runtime == types.RuntimeVMCP {
			obotHeaders, err = attribution.ForCaller(req.Context(), req.GatewayClient, serverConfig.InjectObotHeaders, req.User)
			if err != nil {
				return err
			}
		}

		transport := http.DefaultTransport
		if localHeader == "" {
			client, err := h.mcpSessionManager.HTTPClientForServer(serverConfig, mcp.HTTPClientOptions{
				TokenSource:   tokenSource,
				DirectConnect: true,
			})
			if err != nil {
				return fmt.Errorf("failed to get HTTP client for server: %w", err)
			}
			transport = client.Transport
		}

		u, err := url.Parse(serverConfig.URL)
		if err != nil {
			return err
		}

		hookConfig, hookServers := mcp.ServerHookConfig(serverConfig)

		connectionID := serverConfig.MCPServerInstanceID
		if connectionID == "" {
			connectionID = serverConfig.MCPServerName
		}
		sessionSpec := v1.MCPClientSessionSpec{
			ConnectionID: connectionID,
			UserID:       callerSessionOwner(req.User, req.User.GetUID()),
			MCPServerID:  cmp.Or(serverConfig.AuditLogMetadata["mcpID"], serverConfig.MCPServerName),
		}
		audit, err := newProxyAudit(req.Request, serverConfig.AuditLogMetadata, h.auditLogCollector)
		if err != nil {
			return fmt.Errorf("failed to prepare MCP request audit log: %w", err)
		}
		audit.setCaller(req.User)
		if handoffInstance(req.Request) != "" {
			// The owner never sees the client's key, which ingress replaced with the handoff token.
			audit.setAPIKey(req.User)
		}

		// Initialization starts a new session, even if the client retained a stale ID.
		if audit != nil && audit.initialize {
			req.Request.Header.Del(mcpSessionHeader)
			audit.entry.SessionID = ""
		}

		sessionID, err := suppliedSessionID(req.Request)
		if err != nil {
			http.Error(req.ResponseWriter, err.Error(), http.StatusBadRequest)
			return nil
		}

		session, err := loadMCPClientSession(req.Context(), req.Storage, sessionSpec, sessionID)
		if errors.Is(err, errMCPSessionNotFound) && audit == nil && isMCPInitializeRequest(req.Request) {
			req.Request.Header.Del(mcpSessionHeader)
			sessionID = ""
			err = nil
		}
		if err != nil {
			status := http.StatusServiceUnavailable
			if errors.Is(err, errMCPSessionNotFound) {
				status = http.StatusNotFound
			}
			http.Error(req.ResponseWriter, err.Error(), status)
			return nil
		}

		audit.setClientSession(session)

		if session != nil && session.Spec.Virtual {
			req.Request.Header.Del(mcpSessionHeader)
		}

		var resolvedCall *resolvedToolCall
		if serverConfig.Runtime == types.RuntimeVMCP && serverConfig.ToolSearch {
			// Guardrail filters run in-process, without the hook runner.
			inspect := audit != nil || (len(hookConfig) > 0 && (h.hookRunner != nil || (h.guardrails != nil && hookConfig.HasGuardrails())))
			cfg, configErr := compositeConfig(req, serverConfig)
			if configErr != nil {
				return configErr
			}

			resolvedCall, err = h.resolveGenericToolCall(req.Request, cfg, token, obotHeaders, inspect)
			if err != nil {
				if challenges := component.AuthorizationErrors(err); len(challenges) > 0 {
					response, captureErr := upstreamOAuthResponse(req, serverConfig, h.mcpSessionManager, challenges)
					if captureErr != nil {
						return captureErr
					}

					response.write(req.ResponseWriter, audit)

					return nil
				}

				if handleGenericToolCallError(req, audit, err) {
					return nil
				}

				return err
			}

			if resolvedCall != nil && audit != nil {
				audit.entry.CallIdentifier = resolvedCall.name
				audit.setComponent(serverConfig, resolvedCall.componentURL)
			}
		}

		var filterGuardrails *mcpGuardrails

		// Resolve the caller for guardrail filters on every method: tool results can also
		// arrive on a GET stream (stream resumption, or the legacy SSE transport).
		if h.guardrails != nil && hookConfig.HasGuardrails() {
			identity, _, err := guardrails.ResolveIdentity(req.Context(), req.GatewayClient, req.User)
			if err != nil {
				return err
			}

			filterGuardrails = newMCPGuardrails(h.guardrails, identity, serverConfig, req.Request.Header)
		}

		hooks, err := newHookProcessor(req.Request, h.hookRunner, hookConfig, hookServers, audit, newHookCorrelationStore(req.Storage, serverConfig.AuditLogMetadata), resolvedCall, filterGuardrails)
		if err != nil {
			if errors.Is(err, errMCPCaseVariantFieldNames) && handleGenericToolCallError(req, audit, err) {
				return nil
			}

			return fmt.Errorf("failed to prepare MCP request hooks: %w", err)
		}

		audit.recordRequest()

		if body, blocked, hookErr := hooks.blockedRequest(); blocked {
			audit.recordBlockedRequest(body, hookErr)
			req.ResponseWriter.Header().Set("Content-Type", "application/json")
			req.WriteHeader(http.StatusOK)
			_, _ = req.ResponseWriter.Write(body)

			return nil
		}

		(&httputil.ReverseProxy{
			Transport: transport,
			Rewrite: func(r *httputil.ProxyRequest) {
				rewriteProxyRequest(r, u)
				if localHeader != "" {
					r.Out.URL.Path, r.Out.URL.RawPath = u.Path, ""
					r.Out.Header.Set(localHeader, capability)
					r.Out.Header.Set("Authorization", "Bearer "+token)
				}
				// The transport closes the body when a dial is refused, before reading any of it; keep it readable
				// so that ErrorHandler can answer the call. The server closes the request body itself.
				if r.Out.Body != nil {
					r.Out.Body = io.NopCloser(r.Out.Body)
				}
				for name := range obotHeaders {
					r.Out.Header.Set(name, obotHeaders.Get(name))
				}
			},
			ModifyResponse: func(resp *http.Response) error {
				responseSessionID := mcpSessionID(resp.Header, nil)
				if session == nil || (audit != nil && audit.initialize) || (responseSessionID != "" && responseSessionID != sessionID) {
					spec := sessionSpec
					if audit != nil {
						spec.ClientName = audit.entry.ClientName
						spec.ClientVersion = audit.entry.ClientVersion
					} else if session != nil {
						spec.ClientName = session.Spec.ClientName
						spec.ClientVersion = session.Spec.ClientVersion
					}
					if err := saveMCPClientSession(req.Context(), req.Storage, resp, spec, audit != nil && audit.initialize); err != nil {
						slog.ErrorContext(req.Context(), "failed to save MCP client session", "error", err)
					}
				}

				// An upstream that refuses the account a user connected through an agent answers the agent's tool call
				// with a tool error, so that its session goes on and it asks the user to connect the account again.
				if pairToken && pairCall != nil && pairCall.method == mcpToolsCallMethod && len(component.AuthorizationChallenges(resp)) > 0 {
					vmcpID, componentID := pairComponent(req, serverConfig)
					replaceMCPAuthResponse(resp, delegatedSetupBrokenResponse(req, pairCall, vmcpID, componentID))
				}

				if err := rewriteUpstreamOAuthResponse(req, resp); err != nil {
					return err
				}

				if err := hooks.filterResponse(resp); err != nil {
					return err
				}

				return audit.wrapResponse(resp)
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				audit.recordTransportError(err, http.StatusBadGateway)
				// A destination the address policy blocks fails here, when it is dialed. Answer with the error the
				// check before connecting gave, without the address the URL resolved to; only the audit record above
				// has it. Answer a JSON-RPC call in JSON-RPC, when its body can still be read.
				if blocked, ok := errors.AsType[*safehttp.BlockedAddressError](err); ok {
					err = mcp.BlockedURLError(serverConfig.URL, blocked.Reason)
					if response := mcpJSONRPCErrorResponse(r, deploymentError(err)); response != nil {
						response.write(w, nil)
						return
					}
				}
				mcpServerName := serverConfig.MCPServerDisplayName
				if mcpServerName == "" {
					mcpServerName = serverConfig.MCPServerName
				}

				http.Error(w, fmt.Sprintf("failed to proxy request to MCP server %s: %v", mcpServerName, err), http.StatusBadGateway)
			},
		}).ServeHTTP(req.ResponseWriter, req.Request)

		return nil
	}

	maps.Copy(req.Request.Header, attribution.Configured(nil, serverConfig.PassthroughHeaderNames, serverConfig.PassthroughHeaderValues))

	cfg, err := compositeConfig(req, serverConfig)
	if err != nil {
		return err
	}

	ctx := context.WithValue(req.Context(), compositeAPIContextKey{}, req)
	ctx = context.WithValue(ctx, upstreamCaptureConfigKey{}, serverConfig)
	ctx = mmmcp.ContextWithConfig(ctx, cfg)
	ctx = mmmcp.ContextWithConfigID(ctx, compositeConfigID(serverConfig, req.User))
	// Stateless requests with the same loopback claims share component connections instead of opening one per
	// operation; requests without a loopback token open their own.
	if h.tokenService != nil {
		if key, ok := compositeCallerKey(req.Context(), h.tokenService, req.Request.Header.Get("Authorization")); ok {
			ctx = mmmcp.ContextWithCallerKey(ctx, key)
		}
	}
	h.composite.HTTPHandler().ServeHTTP(req.ResponseWriter, req.WithContext(ctx))

	return nil
}

// compositeConfigID identifies a composite's configuration to mmmcp, which keeps component sessions and discovered
// catalogs per configuration. The connection name is the caller's own vMCP instance, and UserID is the caller's encoded
// principal, so neither two callers nor a user and an agent with the same numeric ID ever share one. An agent acting on
// behalf of a user uses the agent's instance, but has a configuration of its own for each user
// (callerSessionOwner), so that what it does for one user is never done in another user's sessions.
func compositeConfigID(serverConfig mcp.ServerConfig, caller user.Info) string {
	return fmt.Sprintf("%s++%s", serverConfig.MCPServerName, callerSessionOwner(caller, serverConfig.UserID))
}

// NotifyToolsChanged tells the open sessions of a vMCP connection that their tool list changed. userID is whom the
// sessions belong to: the caller's encoded principal, or for an agent acting on behalf of a user, their pair
// (callerSessionOwner).
func (h *Handler) NotifyToolsChanged(connectionID, userID string) {
	h.composite.NotifyToolsChanged(compositeConfigID(mcp.ServerConfig{MCPServerName: connectionID, UserID: userID}, nil))
}

// callerSessionOwner returns whom the MCP sessions and composite configuration of caller belong to: owner, its encoded
// principal, or for an agent acting on behalf of a user, the pair of the agent and the user (principal.DelegatedOwner),
// so that the agent's sessions for one user are never used for another user, or for the agent acting for itself.
func callerSessionOwner(caller user.Info, owner string) string {
	if delegated, ok := principal.DelegatedOwnerOf(caller); ok {
		return delegated.String()
	}
	return owner
}

// isLoopbackHost reports whether a Host header value, with or without a port,
// names localhost or a loopback address.
func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func rewriteProxyRequest(r *httputil.ProxyRequest, upstreamURL *url.URL) {
	// These headers may authenticate the client to Obot and must not cross the
	// trust boundary to the upstream MCP server. The transport adds any
	// explicitly configured upstream credentials after this rewrite.
	for _, header := range []string{"Authorization", "Cookie", "Proxy-Authorization", "X-API-Key", "X-Obot-Api-Key"} {
		r.Out.Header.Del(header)
	}

	// SetXForwarded preserves the X-Forwarded-For handling that ReverseProxy
	// applied automatically under the deprecated Director. It also writes
	// X-Forwarded-Host and X-Forwarded-Proto from this hop, which are rewritten
	// below: dropped for a loopback host, otherwise the host the client used
	// over https.
	r.SetXForwarded()

	if isLoopbackHost(r.In.Host) {
		// Obot dialed itself (a vMCP component's local connect URL) or the client
		// connected locally. A loopback host means nothing to the upstream, and a
		// proxy in front of it that trusts these headers (ingress-nginx with
		// force-ssl-redirect) answers with a redirect to https://localhost/.
		r.Out.Header.Del("X-Forwarded-Host")
		r.Out.Header.Del("X-Forwarded-Proto")
	} else {
		r.Out.Header.Set("X-Forwarded-Host", r.In.Host)
		r.Out.Header.Set("X-Forwarded-Proto", "https")
	}

	r.Out.Host = upstreamURL.Host
	r.Out.URL.Scheme = upstreamURL.Scheme
	r.Out.URL.Host = upstreamURL.Host
	r.Out.URL.Path = upstreamURL.Path

	// Merge query parameters from the incoming request and the upstream URL.
	// Preserve all values; if a key exists in both, both values will be present.
	upstreamQuery := upstreamURL.Query()
	origQuery := r.In.URL.Query()
	for k, vs := range origQuery {
		for _, v := range vs {
			upstreamQuery.Add(k, v)
		}
	}
	r.Out.URL.RawQuery = upstreamQuery.Encode()
}

// serveAdminMCP serves a built-in component. Authorization has already limited the request to a signed vMCP
// component connection.
func (h *Handler) serveAdminMCP(req api.Context, config mcp.ServerConfig) {
	if config.MCPCatalogEntryName != adminmcp.EntryID {
		http.Error(req.ResponseWriter, fmt.Sprintf("no built-in MCP server serves catalog entry %q", config.MCPCatalogEntryName), http.StatusForbidden)
		return
	}

	// The outer vMCP request applies hooks and records the audit entry.
	// Pass a nil interface, not a nil *Client, so the tool can tell the gateway is unavailable.
	var users operations.UserDirectory
	var groups adminmcp.GroupDirectory
	if req.GatewayClient != nil {
		users, groups = req.GatewayClient, req.GatewayClient
	}
	h.adminMCP.ServeHTTP(req.ResponseWriter, adminmcp.WithRequestAccess(req.Request, req.User, req.Storage, users, groups))
}

// deploymentError is what a client is told when its server can't be deployed. A plan without room for the server is
// said as storage said it, since the client shows the message to its user.
func deploymentError(err error) error {
	if _, ok := mcp.ComputeLimitRefusal(err); ok {
		refusal, _ := errors.AsType[*apierrors.StatusError](err)
		return refusal
	}
	// Every 503 here reaches clients as its message alone, so write it for them, as for a missing catalog entry.
	if unavailable, ok := errors.AsType[*types.ErrHTTP](err); ok && unavailable.Code == http.StatusServiceUnavailable {
		return unavailableError{unavailable}
	}
	return fmt.Errorf("failed to ensure server is deployed: %w", err)
}

func (e unavailableError) Error() string { return e.Message }

func (e unavailableError) Unwrap() error { return e.ErrHTTP }

func (h *Handler) ensureServerIsDeployed(req api.Context) (mcp.ServerConfig, error) {
	ownerInstance := handoffInstance(req.Request)
	mcpID := cmp.Or(ownerInstance, req.PathValue("mcp_id"))

	if system.IsSystemMCPServerID(mcpID) {
		return h.ensureSystemServerIsDeployed(req, mcpID)
	}
	if system.IsVMCPID(mcpID) || system.IsVMCPInstanceID(mcpID) {
		serverConfig, err := h.mcpSessionManager.ServerConfigForVMCP(req.Context(), mcpID, req.User)
		if err != nil {
			return mcp.ServerConfig{}, err
		}
		return requireVMCPConfiguration(req, serverConfig)
	}

	mcpID, mcpServer, mcpServerConfig, missingConfig, err := h.mcpSessionManager.ServerForActionWithConnectIDAllowMissingConfig(req.Context(), mcpID, req.User)
	if err != nil {
		return mcp.ServerConfig{}, fmt.Errorf("failed to get mcp server config: %w", err)
	}
	if mcpServerConfig.Runtime == types.RuntimeBuiltin {
		return mcpServerConfig, nil
	}
	if mcpServerConfig.Runtime == types.RuntimeVMCP {
		// Legacy slugs can resolve to vMCPs, which have no deployment of their own.
		return requireVMCPConfiguration(req, mcpServerConfig)
	}
	if mcpServer.Spec.Template {
		return mcp.ServerConfig{}, apierrors.NewNotFound(schema.GroupResource{Group: "obot.obot.ai", Resource: "mcpserver"}, mcpID)
	}
	if len(missingConfig) > 0 {
		if headlessCaller(req) {
			// An agent reaches a server only as a vMCP component, through the composite loopback, and cannot enter
			// configuration, so it is told what is missing rather than challenged.
			agentConfigurationRequiredResponse(req, mcpServer.Spec.VMCPComponentID, missingConfig).write(req.ResponseWriter, nil)
		} else {
			mcpAuthRequiredResponse(req, true).write(req.ResponseWriter, nil)
		}
		return mcp.ServerConfig{}, errMCPServerRequiresConfiguration
	}

	// Refused from the moment idle shutdown begins (Idle false), not only once it ends: a watch reconnecting as the
	// server stops would start it again.
	if mcp.IsWatch(req.Context()) && mcpServer.Status.Idle != nil && mcpServerConfig.Runtime != types.RuntimeRemote {
		return mcp.ServerConfig{}, errMCPServerIdle
	}

	mcpServerConfig, err = h.mcpSessionManager.LaunchServerForProxy(req.Context(), mcpServerConfig)
	if err != nil {
		return mcp.ServerConfig{}, fmt.Errorf("failed to launch mcp server: %w", err)
	}

	return mcpServerConfig, nil
}

// requireVMCPConfiguration answers with a configuration 401 when the vMCP connection lacks
// values its user must supply. Components cannot start without them, so the client is asked
// to reauthorize the same way a single server's is; consent collects the values.
//
// Claude environments cannot reauthorize interactively. Their composite defers component
// authorization instead (compositeConfig), keeping the session connected and linking the
// user to Obot to configure the vMCP, so they pass through. Their loopback token carries
// the same group, so the composite request passes through too.
func requireVMCPConfiguration(req api.Context, serverConfig mcp.ServerConfig) (mcp.ServerConfig, error) {
	if len(serverConfig.MissingUserConfiguration) > 0 && !authz.IsClaudeEnvironment(req.User) {
		mcpAuthRequiredResponse(req, true).write(req.ResponseWriter, nil)
		return mcp.ServerConfig{}, errMCPServerRequiresConfiguration
	}
	return serverConfig, nil
}

func mcpAuthChallenge(req api.Context) string {
	baseURL := strings.TrimSuffix(req.APIBaseURL, "/api")
	connectPath := "mcp-connect"
	if strings.HasPrefix(req.URL.Path, "/mcp-connect-composite/") {
		connectPath = "mcp-connect-composite"
	}

	return fmt.Sprintf(`Bearer realm="Obot MCP Gateway", resource_metadata="%s/.well-known/oauth-protected-resource/%s/%s"`, baseURL, connectPath, req.PathValue("mcp_id"))
}

// Replace upstream headers and bodies so credentials and provider details stay upstream.
func replaceMCPAuthResponse(resp *http.Response, response *mcpResponse) {
	if resp.Body != nil {
		_ = resp.Body.Close()
	}

	resp.StatusCode = response.status
	resp.Header = response.headers.Clone()
	resp.Header.Del("Content-Length")
	resp.Body = io.NopCloser(bytes.NewReader(response.body))
	resp.ContentLength = int64(len(response.body))
	resp.TransferEncoding = nil
	resp.Trailer = nil
}

// mcpAuthRequiredResponse is the 401 that starts the MCP authorization flow. A headless caller, an agent or a request
// with an agent's credential, gets a plain 401 without a challenge: it only gets here when its credential is refused,
// and it cannot log in.
func mcpAuthRequiredResponse(req api.Context, requiresConfig bool) *mcpResponse {
	message := "MCP server requires authentication"
	if requiresConfig {
		message = "MCP server requires configuration"
	}
	response := mcpTextResponse(http.StatusUnauthorized, message)
	if !headlessCaller(req) {
		response.headers.Set("WWW-Authenticate", mcpAuthChallenge(req))
	}
	return response
}

// compositeLoopbackTokenContext returns the token a composite server's loopback authenticates with, for the caller
// that reached the composite server.
func compositeLoopbackTokenContext(caller user.Info, audience, mcpServerName string, authorizedMCPIDs []string, connectionID string, now time.Time) persistent.TokenContext {
	tokenContext := persistent.TokenContext{
		Audience:              audience,
		IssuedAt:              persistent.NewTime(now),
		ExpiresAt:             persistent.NewTime(now.Add(10 * time.Minute)),
		UserID:                caller.GetUID(),
		UserName:              caller.GetName(),
		UserEmail:             cmp.Or(caller.GetExtra()["email"]...),
		UserGroups:            []string{types.GroupMCP, types.GroupCompositeMCP, types.GroupAuthenticated},
		MCPID:                 mcpServerName,
		OAuthClientID:         cmp.Or(caller.GetExtra()["oauth_client_id"]...),
		OAuthConnectionID:     connectionID,
		AuthorizedMCPIDs:      authorizedMCPIDs,
		AuthProviderName:      cmp.Or(caller.GetExtra()["auth_provider_name"]...),
		AuthProviderNamespace: cmp.Or(caller.GetExtra()["auth_provider_namespace"]...),
	}
	// The subject is the caller's encoded ID, "agent:<id>" for an agent, and the token records its kind as well, so
	// that the loopback authenticates as the same principal. NewToken refuses a kind that disagrees with the subject.
	if p, ok := principal.FromUserInfo(caller); ok {
		tokenContext.PrincipalKind = string(p.Kind)
	}
	if key, ok := principal.APIKeyAttributionFromUser(caller); ok {
		tokenContext.APIKeyID = fmt.Sprint(key.ID)
		tokenContext.APIKeyName = key.Name
		tokenContext.APIKeyRawName = cmp.Or(caller.GetExtra()[principal.APIKeyRawNameExtra]...)
	}
	if authz.IsClaudeEnvironment(caller) {
		tokenContext.UserGroups = append(tokenContext.UserGroups, types.GroupClaudeEnvironment)
	}

	return tokenContext
}

func (h *Handler) ensureSystemServerIsDeployed(req api.Context, mcpID string) (mcp.ServerConfig, error) {
	var systemServer v1.SystemMCPServer
	if err := req.Get(&systemServer, mcpID); err != nil {
		return mcp.ServerConfig{}, fmt.Errorf("failed to get system MCP server %q: %w", mcpID, err)
	}

	if systemServer.Spec.Manifest.Enabled != nil && !*systemServer.Spec.Manifest.Enabled {
		return mcp.ServerConfig{}, apierrors.NewNotFound(schema.GroupResource{Group: "obot.obot.ai", Resource: "systemmcpserver"}, mcpID)
	}

	// Only look up credentials if the manifest has env vars without static values.
	// This avoids expensive credential lookups on the hot path for servers
	// where all env vars have static values.
	credEnv := make(map[string]string)
	var needsCredentials bool
	for _, env := range systemServer.Spec.Manifest.Config {
		if env.Value == "" {
			needsCredentials = true
			break
		}
	}

	if needsCredentials {
		credCtx := systemServer.Name
		creds, err := req.GatewayClient.ListCredentials(req.Context(), gateway.ListCredentialsOptions{
			CredentialContexts: []string{credCtx},
		})
		if err != nil {
			return mcp.ServerConfig{}, fmt.Errorf("failed to list credentials for system server: %w", err)
		}

		for _, cred := range creds {
			credDetail, err := req.GatewayClient.RevealCredential(req.Context(), []string{credCtx}, cred.Name)
			if err != nil {
				continue
			}
			maps.Copy(credEnv, credDetail.Secrets)
		}
	}

	credEnv, err := mcp.MergeBoundCreds(req.Context(), req.LocalK8sClient, req.ObotNamespace, systemServer.Spec.Manifest.Config, credEnv, h.secretBindingAllowedLabel)
	if err != nil {
		return mcp.ServerConfig{}, fmt.Errorf("failed to resolve secret bindings: %w", err)
	}

	baseURL := strings.TrimSuffix(req.APIBaseURL, "/api")
	audiences := systemServer.ValidConnectURLs(baseURL)

	// Ownership, not the acting identity: a system server deployed for an agent
	// belongs to the person who created that agent.
	serverConfig, _, err := mcp.SystemServerToServerConfig(systemServer, audiences, req.User.GetUID(), credEnv)
	if err != nil {
		return mcp.ServerConfig{}, fmt.Errorf("failed to convert system server to config: %w", err)
	}

	serverConfig, err = h.mcpSessionManager.LaunchServerForProxy(req.Context(), serverConfig)
	if err != nil {
		return mcp.ServerConfig{}, fmt.Errorf("failed to launch system MCP server: %w", err)
	}

	return serverConfig, nil
}
