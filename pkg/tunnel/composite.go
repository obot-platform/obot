package tunnel

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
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
	"k8s.io/apiserver/pkg/authentication/user"
)

const (
	compositeSessionKeyPrefix = "obot-mcp-composite-"
	compositePublicHeader     = "X-Obot-Composite-Public-Request"
	compositeUndelivered      = "X-Obot-Composite-Undelivered"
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

type compositePublicRequest struct {
	Caller     user.DefaultInfo
	Host       string
	Path       string
	RawPath    string
	RemoteAddr string
}

type compositePublicContextKey struct{}

type compositePublicCaller struct {
	user.Info
	instance string
}

// CompositeSessionKey derives the opaque remotedialer session key for a
// composite MCP server. Only the resolved MCP server name participates in the
// key so aliases that resolve to the same server share one owner.
//
// Every version derives the same key, so scoped composite traffic from any
// replica reaches one owner during a rolling upgrade.
func CompositeSessionKey(mcpServerName string) string {
	return compositeSessionKey("obot-mcp-composite", mcpServerName)
}

// PublicCompositeSessionKey derives the owner key for public vMCP handoffs.
// It differs from CompositeSessionKey so replicas that predate the handoff,
// which cannot verify it, never own a connection newer replicas forward to.
func PublicCompositeSessionKey(instance string) string {
	return compositeSessionKey("obot-mcp-composite-public", instance)
}

func compositeSessionKey(namespace, name string) string {
	digest := sha256.Sum256([]byte(namespace + "\x00" + name))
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
		if !compositeConnectAuthorized(network, address) {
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
	public := outbound.Header.Get(compositePublicHeader)
	stripCompositeControlHeaders(outbound.Header)
	// Only replicas that forward public requests claim public keys, so only they send a handoff.
	var publicHost string
	if public != "" {
		id, ok := strings.CutPrefix(outbound.URL.Path, "/mcp-connect-composite/")
		metadata, _, err := decodePublicComposite(public)
		if !ok || id == "" || strings.Contains(id, "/") || PublicCompositeSessionKey(id) != c.key || err != nil {
			return nil, compositeUndeliveredError{errors.New("invalid public composite exchange")}
		}
		outbound.Header.Set(compositePublicHeader, public)
		publicHost = metadata.Host
	}
	outbound.Header.Set(compositeOwnerHeader, c.manager.bridgeAuthorization)
	ownerBase, err := url.Parse(c.manager.bridgeBaseURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse composite owner loopback URL: %w", err)
	}
	outbound.URL.Scheme = ownerBase.Scheme
	outbound.URL.Host = ownerBase.Host
	outbound.Host = ownerBase.Host
	if public == "" {
		return c.next.RoundTrip(outbound)
	}
	// The owner's middleware checks a handoff against the public host, as ingress did,
	// such as the cross-origin check comparing it with Origin.
	outbound.Host = publicHost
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

// ForwardComposite forwards a complete HTTP exchange to the advertised owner.
// Any disappearance or transport failure is returned to the caller, which must
// surface it as 503 rather than executing against a different local MMMCP.
func (m *Manager) ForwardComposite(w http.ResponseWriter, r *http.Request, key, mcpServerName string) error {
	return m.forwardComposite(w, r, key, mcpServerName, "")
}

// ForwardPublicComposite sends the already admitted caller to the owner of a public key.
func (m *Manager) ForwardPublicComposite(w http.ResponseWriter, r *http.Request, key, instance string, caller user.Info) (mayHaveReachedOwner bool, err error) {
	// Refresh cookies belong to the ingress response and are unnecessary in the caller identity.
	extra := maps.Clone(caller.GetExtra())
	delete(extra, "set-cookies")
	metadata, err := json.Marshal(compositePublicRequest{
		Caller: user.DefaultInfo{Name: caller.GetName(), UID: caller.GetUID(), Groups: caller.GetGroups(), Extra: extra},
		Host:   r.Host, Path: r.URL.Path, RawPath: r.URL.RawPath, RemoteAddr: r.RemoteAddr,
	})
	if err != nil {
		return false, err
	}
	var connected atomic.Bool
	ctx := httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	err = m.forwardComposite(w, r.WithContext(ctx), key, instance, base64.RawURLEncoding.EncodeToString(metadata))
	_, undelivered := errors.AsType[compositeUndeliveredError](err)
	return connected.Load() && !undelivered, err
}

// ConsumePublicComposite verifies the loopback capability before restoring the public request.
func (m *Manager) ConsumePublicComposite(r *http.Request) (*http.Request, bool, error) {
	values, present := r.Header[compositePublicHeader]
	if !present {
		return nil, false, nil
	}
	_, trusted := m.ConsumeCompositeOwnerRequest(r)
	if !trusted || len(values) != 1 {
		return nil, true, errors.New("invalid public composite forwarding")
	}
	metadata, id, err := decodePublicComposite(values[0])
	if err != nil {
		return nil, true, err
	}
	r = r.WithContext(context.WithValue(r.Context(), compositePublicContextKey{}, compositePublicCaller{
		Info: &metadata.Caller, instance: r.PathValue("mcp_id"),
	}))
	r.URL = &url.URL{Path: metadata.Path, RawPath: metadata.RawPath, RawQuery: r.URL.RawQuery, ForceQuery: r.URL.ForceQuery}
	r.Host = metadata.Host
	r.RemoteAddr = metadata.RemoteAddr
	r.RequestURI = r.URL.RequestURI()
	r.SetPathValue("mcp_id", id)
	return r, true, nil
}

// authenticatePublicComposite returns the caller ingress admitted for a public
// handoff carrying this replica's owner marker. It leaves the marker for
// ConsumePublicComposite.
func (m *Manager) authenticatePublicComposite(r *http.Request) (user.Info, bool) {
	values, marker := r.Header[compositePublicHeader], r.Header.Get(compositeOwnerHeader)
	if m == nil || marker == "" || len(values) != 1 || !strings.HasPrefix(r.URL.Path, "/mcp-connect-composite/") ||
		subtle.ConstantTimeCompare([]byte(marker), []byte(m.bridgeAuthorization)) != 1 {
		return nil, false
	}
	metadata, _, err := decodePublicComposite(values[0])
	if err != nil {
		return nil, false
	}
	caller := metadata.Caller
	caller.Groups = append(slices.Clone(caller.Groups), apitypes.GroupVMCPHandoff)
	return &caller, true
}

// decodePublicComposite decodes handoff metadata and the client's connection ID.
func decodePublicComposite(value string) (compositePublicRequest, string, error) {
	var metadata compositePublicRequest
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return metadata, "", errors.New("invalid public composite metadata")
	}
	if err := json.Unmarshal(raw, &metadata); err != nil || metadata.Caller.UID == "" || metadata.Host == "" {
		return metadata, "", errors.New("invalid public composite metadata")
	}
	id, ok := strings.CutPrefix(metadata.Path, "/mcp-connect/")
	if !ok || id == "" || strings.Contains(id, "/") {
		return metadata, "", errors.New("invalid public composite metadata")
	}
	return metadata, id, nil
}

func PublicCompositeCaller(r *http.Request) (caller user.Info, instance string) {
	value, _ := r.Context().Value(compositePublicContextKey{}).(compositePublicCaller)
	return value.Info, value.instance
}

// LocalCompositeTarget is the private execution hop after the public request reaches its owner.
func (m *Manager) LocalCompositeTarget(instance string) (target, header, capability string) {
	return m.bridgeBaseURL + "/mcp-connect-composite/" + instance, compositeOwnerHeader, m.bridgeAuthorization
}

func (m *Manager) forwardComposite(w http.ResponseWriter, r *http.Request, key, mcpServerName, public string) error {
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
	if public != "" {
		header.Set(compositePublicHeader, public)
	}
	_ = http.NewResponseController(w).EnableFullDuplex()
	response, err := m.roundTripAddress(r.Context(), key, compositeNetwork, compositeAddress, "", r.Method, targetURL.String(), header, r.ContentLength, r.Body)
	if err != nil {
		return fmt.Errorf("failed to forward composite request: %w", err)
	}
	defer response.Body.Close()

	responseHeader := response.Header.Clone()
	stripCompositeControlHeaders(responseHeader)
	if public != "" {
		for name := range responseHeader {
			if strings.HasPrefix(strings.ToLower(name), "access-control-") {
				responseHeader.Del(name)
			}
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
	if isSSE {
		_ = copyFlushed(w, response.Body)
		return nil
	}
	_, _ = io.Copy(w, response.Body)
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
	header.Del(compositePublicHeader)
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
