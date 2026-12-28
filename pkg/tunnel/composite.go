package tunnel

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	apitypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/rancher/remotedialer"
	"k8s.io/apiserver/pkg/authentication/authenticator"
)

const (
	compositeSessionKeyPrefix = "obot-mcp-composite-"
	compositeUndelivered      = "X-Obot-Composite-Undelivered"
	// compositeTunnelHeader marks an exchange the owner's registration delivered from another replica. Only that
	// registration's round tripper sets it, after removing any a sender supplied.
	compositeTunnelHeader = "X-Obot-MCP-Composite-Tunnel"
	// HandoffClientAddrHeader carries the address that reached ingress to the owner of a vMCP connection, which
	// restores it as the request's RemoteAddr.
	HandoffClientAddrHeader = "X-Obot-MCP-Handoff-Client-Addr"
)

var (
	// errHandoffOutsideTunnel refuses a vMCP handoff token presented anywhere but the owner's tunnel.
	errHandoffOutsideTunnel = errors.New("a vMCP handoff token is accepted only from the owner's tunnel")
)

type compositeUndeliveredError struct{ error }

type compositeRegistration struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type compositeOwnerRoundTripper struct {
	manager *Manager
	next    http.RoundTripper
	key     string
}

// CompositeSessionKey derives the opaque remotedialer session key for a
// composite MCP server. Only the resolved MCP server name participates in the
// key so aliases that resolve to the same server share one owner.
func CompositeSessionKey(mcpServerName string) string {
	digest := sha256.Sum256([]byte("obot-mcp-composite\x00" + mcpServerName))
	return compositeSessionKeyPrefix + base64.RawURLEncoding.EncodeToString(digest[:])
}

func validCompositeSessionKey(key string) bool {
	encoded, ok := strings.CutPrefix(key, compositeSessionKeyPrefix)
	if !ok {
		return false
	}
	digest, err := base64.RawURLEncoding.DecodeString(encoded)
	return err == nil && len(digest) == sha256.Size
}

// ConsumeCompositeOwnerRequest verifies and removes the private owner-local
// marker. It also strips every remotedialer control header before the request
// can reach MMMCP. A present but invalid marker must be rejected by the caller.
func (m *Manager) ConsumeCompositeOwnerRequest(req *http.Request) (present, valid bool) {
	marker := req.Header.Get(compositeOwnerHeader)
	present = marker != ""
	valid = m != nil && present && subtle.ConstantTimeCompare([]byte(marker), []byte(m.bridgeAuthorization)) == 1
	stripCompositeControlHeaders(req.Header)
	return present, valid
}

// HasCompositeSession reports whether this replica or one of its peers is
// currently advertising the composite owner key.
func (m *Manager) HasCompositeSession(key string) bool {
	return m != nil && validCompositeSessionKey(key) && m.remoteDialer.HasSession(key)
}

// ClaimCompositeSession coalesces local claims for key, starts a reconnecting
// loopback registration when needed, and waits for the key to become routable.
// waitCtx only bounds this caller; lifetimeCtx owns the registration.
func (m *Manager) ClaimCompositeSession(waitCtx, lifetimeCtx context.Context, key string) error {
	if !validCompositeSessionKey(key) {
		return errors.New("invalid composite session key")
	}
	if m.remoteDialer.HasSession(key) {
		return nil
	}

	m.compositeMu.Lock()
	registration := m.compositeRegistrations[key]
	if registration == nil {
		registrationCtx, cancel := context.WithCancel(lifetimeCtx)
		registration = &compositeRegistration{cancel: cancel, done: make(chan struct{})}
		m.compositeRegistrations[key] = registration
		go m.runCompositeRegistration(registrationCtx, key, registration)
	}
	m.compositeMu.Unlock()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if m.remoteDialer.HasSession(key) {
			return nil
		}
		select {
		case <-waitCtx.Done():
			return waitCtx.Err()
		case <-registration.done:
			return errors.New("composite registration stopped before becoming ready")
		case <-ticker.C:
		}
	}
}

func (m *Manager) runCompositeRegistration(ctx context.Context, key string, registration *compositeRegistration) {
	defer close(registration.done)
	defer func() {
		m.compositeMu.Lock()
		if m.compositeRegistrations[key] == registration {
			delete(m.compositeRegistrations, key)
		}
		m.compositeMu.Unlock()
	}()

	backoff := 25 * time.Millisecond
	for ctx.Err() == nil {
		connection, err := m.dialCompositeRegistration(ctx, key)
		if err == nil {
			backoff = 25 * time.Millisecond
			err = m.serveCompositeConnection(ctx, connection, key)
			_ = connection.Close()
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		slog.Debug("Composite affinity registration disconnected, retrying", "error", err, "backoff", backoff)
		backoff = min(backoff*2, time.Second)
	}
}

func (m *Manager) dialCompositeRegistration(ctx context.Context, key string) (*websocket.Conn, error) {
	endpoint, err := url.Parse(m.bridgeBaseURL + compositeRegisterPath + key)
	if err != nil {
		return nil, err
	}
	if endpoint.Scheme == "https" {
		endpoint.Scheme = "wss"
	} else {
		endpoint.Scheme = "ws"
	}
	header := make(http.Header, 1)
	header.Set(bridgeAuthorizationHeader, m.bridgeAuthorization)
	connection, response, err := (&websocket.Dialer{HandshakeTimeout: 15 * time.Second}).DialContext(ctx, endpoint.String(), header)
	if err == nil {
		return connection, nil
	}
	if response == nil {
		return nil, fmt.Errorf("failed to register composite session: %w", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 4*1024))
	return nil, fmt.Errorf("failed to register composite session: %s: %s", response.Status, strings.TrimSpace(string(body)))
}

func (m *Manager) serveCompositeConnection(ctx context.Context, connection *websocket.Conn, key string) error {
	defer connection.Close()
	forwarder := &clientForwarder{
		client: &http.Client{
			Transport: compositeOwnerRoundTripper{manager: m, next: http.DefaultTransport, key: key},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	localDialer := func(_ context.Context, network, address string) (net.Conn, error) {
		if network != compositeNetwork || address != compositeAddress {
			return nil, fmt.Errorf("composite connection to %s/%s is not allowed", network, address)
		}
		forwardCtx, cancelForward := context.WithCancel(ctx)
		clientConnection, handlerConnection := net.Pipe()
		go func() {
			if err := forwarder.serve(forwardCtx, handlerConnection); err != nil &&
				!errors.Is(err, context.Canceled) && !errors.Is(err, net.ErrClosed) {
				slog.Debug("Composite forwarding connection closed", "error", err)
			}
			cancelForward()
		}()
		return &cancelOnCloseConn{Conn: clientConnection, cancel: cancelForward}, nil
	}
	authorize := compositeConnectAuthorized
	session := remotedialer.NewClientSessionWithDialer(authorize, connection, localDialer)
	defer session.Close()
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	_, err := session.Serve(ctx)
	return err
}

func compositeConnectAuthorized(network, address string) bool {
	return network == compositeNetwork && address == compositeAddress
}

func (c compositeOwnerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	outbound := req.Clone(req.Context())
	outbound.Header = req.Header.Clone()
	stripCompositeControlHeaders(outbound.Header)
	// The owner accepts only handoffs, each bound to the connection the registration owns. The owner authenticates
	// the signed caller token a handoff carries; nothing here vouches for who the caller is.
	id, ok := strings.CutPrefix(outbound.URL.Path, "/mcp-connect-composite/")
	if !ok || id == "" || strings.Contains(id, "/") || CompositeSessionKey(id) != c.key || outbound.Header.Get("Authorization") == "" {
		return nil, compositeUndeliveredError{errors.New("invalid public composite exchange")}
	}
	outbound.Header.Set(compositeOwnerHeader, c.manager.bridgeAuthorization)
	outbound.Header.Set(compositeTunnelHeader, "1")
	ownerBase, err := url.Parse(c.manager.bridgeBaseURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse composite owner loopback URL: %w", err)
	}
	outbound.URL.Scheme = ownerBase.Scheme
	outbound.URL.Host = ownerBase.Host
	outbound.Host = ownerBase.Host
	var wroteHeaders atomic.Bool
	ctx := httptrace.WithClientTrace(outbound.Context(), &httptrace.ClientTrace{
		WroteHeaders: func() { wroteHeaders.Store(true) },
	})
	response, err := c.next.RoundTrip(outbound.WithContext(ctx))
	if err != nil && !wroteHeaders.Load() {
		return nil, compositeUndeliveredError{err}
	}
	return response, err
}

// ServeCompositeRegistration accepts only capability-authenticated loopback
// websocket registrations for valid composite keys.
func (m *Manager) ServeCompositeRegistration(w http.ResponseWriter, r *http.Request) {
	if !m.bridgeRequestAuthorized(r) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, compositeRegisterPath) {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	key := r.PathValue("key")
	if key == "" {
		key = strings.TrimPrefix(r.URL.Path, compositeRegisterPath)
	}
	if !validCompositeSessionKey(key) || strings.Contains(key, "/") {
		http.NotFound(w, r)
		return
	}

	request := r.Clone(context.WithValue(r.Context(), sessionKeyContextKey{}, key))
	request.Header = request.Header.Clone()
	request.Header.Del(compositeOwnerHeader)
	request.Header.Del(remotedialer.ID)
	request.Header.Del(remotedialer.Token)
	m.remoteDialer.ServeHTTP(w, request)
}

// ForwardPublicComposite sends a public request to the owner of key, carrying the
// caller as token, a signed handoff token the owner authenticates. The client's own
// credentials are not forwarded. Any disappearance or transport failure before the
// response starts is returned with mayHaveReachedOwner reporting whether the owner
// may have received the request: for a JSON-RPC call, the caller must tell the
// client that the call may have run rather than answer 503, which invites a retry,
// and must never execute against a different local MMMCP. A response cut after it
// started aborts the connection with http.ErrAbortHandler, except for
// subscriptions/listen streams, which end cleanly because no tool runs on them.
func (m *Manager) ForwardPublicComposite(w http.ResponseWriter, r *http.Request, key, instance, token string) (mayHaveReachedOwner bool, err error) {
	var connected atomic.Bool
	ctx := httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	err = m.forwardComposite(w, r.WithContext(ctx), key, instance, token)
	_, undelivered := errors.AsType[compositeUndeliveredError](err)
	return connected.Load() && !undelivered, err
}

// CompositeTunnelRequest reports whether req reached this replica through its composite owner registration, from
// another replica. Read it before ConsumeCompositeOwnerRequest, which removes the header, and trust it only with a
// valid owner marker.
func (m *Manager) CompositeTunnelRequest(req *http.Request) bool {
	return m != nil && req.Header.Get(compositeTunnelHeader) != ""
}

// RequireOwnerTunnelForHandoffs wraps next so that a principal with GroupVMCPHandoff authenticates only on a request
// that this replica's owner registration delivered to the composite route. A captured handoff token, of a user, an
// agent, or an agent acting on behalf of a user, is refused everywhere else, before authorization or the rate limit
// sees it.
func (m *Manager) RequireOwnerTunnelForHandoffs(next authenticator.Request) authenticator.Request {
	return authenticator.RequestFunc(func(req *http.Request) (*authenticator.Response, bool, error) {
		response, ok, err := next.AuthenticateRequest(req)
		if ok && response != nil && slices.Contains(response.User.GetGroups(), apitypes.GroupVMCPHandoff) && !m.ownerTunnelRequest(req) {
			return nil, false, errHandoffOutsideTunnel
		}
		return response, ok, err
	})
}

// ownerTunnelRequest reports whether req is an exchange this replica's owner registration delivered to the composite
// route: the round tripper marks those with the owner marker and the tunnel header, after removing any a sender
// supplied.
func (m *Manager) ownerTunnelRequest(req *http.Request) bool {
	return m != nil && strings.HasPrefix(req.URL.Path, "/mcp-connect-composite/") && req.Header.Get(compositeTunnelHeader) != "" &&
		subtle.ConstantTimeCompare([]byte(req.Header.Get(compositeOwnerHeader)), []byte(m.bridgeAuthorization)) == 1
}

// LocalCompositeTarget is the private execution hop after the public request reaches its owner.
func (m *Manager) LocalCompositeTarget(instance string) (target, header, capability string) {
	return m.bridgeBaseURL + "/mcp-connect-composite/" + instance, compositeOwnerHeader, m.bridgeAuthorization
}

func (m *Manager) forwardComposite(w http.ResponseWriter, r *http.Request, key, mcpServerName, token string) error {
	if !m.HasCompositeSession(key) {
		return errors.New("composite owner is unavailable")
	}
	targetURL, err := url.Parse(m.bridgeBaseURL)
	if err != nil {
		return fmt.Errorf("failed to parse composite loopback URL: %w", err)
	}
	targetURL.Path = "/mcp-connect-composite/" + mcpServerName
	targetURL.RawQuery = r.URL.RawQuery
	targetURL.ForceQuery = r.URL.ForceQuery
	header := r.Header.Clone()
	stripCompositeControlHeaders(header)
	removeHopHeaders(header)
	// The handoff token replaces every credential of the client, which another replica has no use for.
	for _, name := range []string{"Authorization", "Cookie", "Proxy-Authorization", "X-API-Key", "X-Obot-Api-Key"} {
		header.Del(name)
	}
	header.Set("Authorization", "Bearer "+token)
	// Set after removeHopHeaders, so a client's Connection header can't remove it.
	header.Set(HandoffClientAddrHeader, r.RemoteAddr)
	_ = http.NewResponseController(w).EnableFullDuplex()
	response, err := m.roundTripAddress(r.Context(), key, compositeNetwork, compositeAddress, "", r.Method, targetURL.String(), header, r.ContentLength, r.Body)
	if err != nil {
		return fmt.Errorf("failed to forward composite request: %w", err)
	}
	defer response.Body.Close()

	responseHeader := response.Header.Clone()
	stripCompositeControlHeaders(responseHeader)
	for name := range responseHeader {
		if strings.HasPrefix(strings.ToLower(name), "access-control-") {
			responseHeader.Del(name)
		}
	}
	removeHopHeaders(responseHeader)
	isSSE := strings.HasPrefix(strings.ToLower(responseHeader.Get("Content-Type")), "text/event-stream")
	if isSSE {
		responseHeader.Del("Content-Length")
	}
	copyHeaders(w.Header(), responseHeader)
	w.WriteHeader(response.StatusCode)
	if r.Method == http.MethodHead {
		return nil
	}
	// A response cut after its headers were sent must not end as if it were complete: abort the connection so the
	// client sees an incomplete response. A subscriptions/listen stream only watches, so it may end cleanly between
	// events when its owner goes away.
	var copyErr error
	if isSSE {
		copyErr = copyFlushed(w, response.Body)
	} else {
		_, copyErr = io.Copy(w, response.Body)
	}
	if copyErr != nil && r.Header.Get("Mcp-Method") != "subscriptions/listen" {
		panic(http.ErrAbortHandler)
	}
	return nil
}

func copyFlushed(w http.ResponseWriter, body io.Reader) error {
	buffer := make([]byte, 32*1024)
	controller := http.NewResponseController(w)
	for {
		n, readErr := body.Read(buffer)
		if n > 0 {
			if _, err := w.Write(buffer[:n]); err != nil {
				return err
			}
			if err := controller.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
				return err
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func stripCompositeControlHeaders(header http.Header) {
	if header == nil {
		return
	}
	header.Del(bridgeAuthorizationHeader)
	header.Del(compositeOwnerHeader)
	header.Del(compositeTunnelHeader)
	header.Del(compositeUndelivered)
	header.Del(forwardTargetHeader)
	header.Del(forwardErrorHeader)
	header.Del(tunnelNameHeader)
	header.Del(remotedialer.ID)
	header.Del(remotedialer.Token)
}

// CloseCompositeSessions cancels local registrations and waits for every
// reconnect loop to stop before the local composite handler is closed.
func (m *Manager) CloseCompositeSessions() {
	if m == nil {
		return
	}
	m.compositeMu.Lock()
	registrations := make([]*compositeRegistration, 0, len(m.compositeRegistrations))
	for _, registration := range m.compositeRegistrations {
		registrations = append(registrations, registration)
		registration.cancel()
	}
	m.compositeMu.Unlock()
	for _, registration := range registrations {
		<-registration.done
	}
}
