package tunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	apitypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/rancher/remotedialer"
	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/user"
)

type compositeTestTransport func(*http.Request) (*http.Response, error)

func (f compositeTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCompositeSessionKey(t *testing.T) {
	first := CompositeSessionKey("mcp-server-one")
	if first != CompositeSessionKey("mcp-server-one") {
		t.Fatal("composite key is not deterministic")
	}
	if !strings.HasPrefix(first, compositeSessionKeyPrefix) || !validCompositeSessionKey(first) {
		t.Fatalf("composite key %q is not a valid namespaced key", first)
	}
	if first == CompositeSessionKey("mcp-server-two") {
		t.Fatal("different MCP server names shared a composite key")
	}
}

func TestCompositeConnectAuthorizationIsExact(t *testing.T) {
	if !compositeConnectAuthorized(compositeNetwork, compositeAddress) {
		t.Fatal("expected composite network/address to be authorized")
	}
	for _, pair := range [][2]string{
		{forwardNetwork, forwardAddress},
		{compositeNetwork, "other"},
		{"other", compositeAddress},
		{disconnectNetwork, disconnectAddress},
	} {
		if compositeConnectAuthorized(pair[0], pair[1]) {
			t.Fatalf("unexpected authorization for %s/%s", pair[0], pair[1])
		}
	}
}

func TestCompositeRegistrationRequiresCapability(t *testing.T) {
	manager, server := newManagerTestServer(t.Context(), t)
	defer server.Close()
	defer manager.Close()

	key := CompositeSessionKey("server")
	response, err := http.Get(server.URL + compositeRegisterPath + key)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unauthenticated registration status = %d, want 404", response.StatusCode)
	}

	request, err := http.NewRequest(http.MethodGet, server.URL+compositeRegisterPath+"not-a-key", nil)
	if err != nil {
		t.Fatal(err)
	}
	name, value := manager.BridgeAuthorization()
	request.Header.Set(name, value)
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("invalid-key registration status = %d, want 404", response.StatusCode)
	}
}

func TestCompositeClaimCoalescesAndTearsDown(t *testing.T) {
	manager, server := newManagerTestServer(t.Context(), t)
	defer server.Close()
	defer manager.Close()

	lifetime, cancelLifetime := context.WithCancel(context.Background())
	key := CompositeSessionKey("coalesced")
	errors := make(chan error, 20)
	for range 20 {
		go func() {
			errors <- manager.ClaimCompositeSession(t.Context(), lifetime, key)
		}()
	}
	for range 20 {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}

	manager.compositeMu.Lock()
	registrations := len(manager.compositeRegistrations)
	manager.compositeMu.Unlock()
	if registrations != 1 {
		t.Fatalf("local registrations = %d, want 1", registrations)
	}
	if !manager.HasCompositeSession(key) {
		t.Fatal("claimed composite session is not advertised")
	}

	cancelLifetime()
	manager.CloseCompositeSessions()
	waitForTestCondition(t, 2*time.Second, func() bool {
		return !manager.HasCompositeSession(key)
	}, "composite session remained advertised after teardown")
}

func TestCompositeRegistrationReconnects(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewManager(t.Context(), "http://"+listener.Addr().String(), allowAllTunnelReader{}, PeerConfig{})
	if err != nil {
		listener.Close()
		t.Fatal(err)
	}
	defer manager.Close()

	accepted := make(chan net.Conn, 2)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tunnel/composite/register/{key}", func(w http.ResponseWriter, r *http.Request) {
		manager.ServeCompositeRegistration(&hijackTrackingResponseWriter{
			ResponseWriter: w,
			onHijack: func(connection net.Conn) bool {
				accepted <- connection
				return true
			},
		}, r)
	})
	server := httptest.NewUnstartedServer(mux)
	server.Listener = listener
	server.Start()
	defer server.Close()

	key := CompositeSessionKey("reconnect")
	if err := manager.ClaimCompositeSession(t.Context(), t.Context(), key); err != nil {
		t.Fatal(err)
	}
	var first net.Conn
	select {
	case first = <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("initial composite registration was not accepted")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-accepted:
	case <-time.After(3 * time.Second):
		t.Fatal("composite registration did not reconnect")
	}
	waitForTestCondition(t, 2*time.Second, func() bool {
		return manager.HasCompositeSession(key)
	}, "reconnected composite session was not advertised")
}

func TestCompositeOwnerMarkerAndControlHeaders(t *testing.T) {
	manager, err := NewManager(t.Context(), "http://127.0.0.1:8080", allowAllTunnelReader{}, PeerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()

	request := httptest.NewRequest(http.MethodPost, "/mcp-connect-composite/server", nil)
	request.Header.Set(compositeOwnerHeader, "spoofed")
	request.Header.Set(bridgeAuthorizationHeader, "spoofed")
	request.Header.Set(forwardTargetHeader, "spoofed")
	request.Header.Set(forwardErrorHeader, "spoofed")
	request.Header.Set(tunnelNameHeader, "spoofed")
	request.Header.Set(remotedialer.ID, "spoofed")
	request.Header.Set(remotedialer.Token, "spoofed")
	present, valid := manager.ConsumeCompositeOwnerRequest(request)
	if !present || valid {
		t.Fatalf("spoofed marker result = present %v valid %v", present, valid)
	}
	for _, name := range []string{
		compositeOwnerHeader, bridgeAuthorizationHeader, forwardTargetHeader,
		forwardErrorHeader, tunnelNameHeader, remotedialer.ID, remotedialer.Token,
	} {
		if value := request.Header.Get(name); value != "" {
			t.Fatalf("control header %s was not stripped: %q", name, value)
		}
	}

	request.Header.Set(compositeOwnerHeader, manager.bridgeAuthorization)
	request.Header.Set("Authorization", "Bearer original-user")
	if _, ok, err := manager.AuthenticateRequest(request); err != nil || ok {
		t.Fatalf("owner marker replaced bearer authentication: ok %v error %v", ok, err)
	}
	present, valid = manager.ConsumeCompositeOwnerRequest(request)
	if !present || !valid {
		t.Fatalf("authentic marker result = present %v valid %v", present, valid)
	}
}

func TestCompositeOwnerAcceptsOnlyItsOwnHandoffs(t *testing.T) {
	var delivered *http.Request
	owner := compositeOwnerRoundTripper{
		manager: &Manager{bridgeAuthorization: "capability", bridgeBaseURL: "http://127.0.0.1:8080"},
		next: compositeTestTransport(func(r *http.Request) (*http.Response, error) {
			delivered = r
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		}),
		key: CompositeSessionKey("vmcpi1own"),
	}
	exchange := func(instance, token string) (*http.Response, error) {
		request := httptest.NewRequest(http.MethodPost, "http://owner/mcp-connect-composite/"+instance, nil)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		return owner.RoundTrip(request)
	}

	for _, refused := range []struct {
		instance string
		token    string
	}{
		{instance: "vmcpi1other", token: "handoff"},
		{instance: "vmcpi1own", token: ""},
	} {
		delivered = nil
		_, err := exchange(refused.instance, refused.token)
		if _, undelivered := errors.AsType[compositeUndeliveredError](err); !undelivered || delivered != nil {
			t.Fatalf("instance %q with token %v: error %v, delivered %v", refused.instance, refused.token != "", err, delivered != nil)
		}
	}

	response, err := exchange("vmcpi1own", "handoff")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if delivered == nil || delivered.Header.Get(compositeOwnerHeader) != "capability" || delivered.Host != "127.0.0.1:8080" ||
		delivered.URL.Host != "127.0.0.1:8080" || delivered.Header.Get("Authorization") != "Bearer handoff" || delivered.Header.Get(compositeTunnelHeader) != "1" {
		t.Fatalf("own handoff was not delivered as a marked request carrying its token: %+v", delivered)
	}
}

func TestHandoffsAuthenticateOnlyThroughTheOwnerTunnel(t *testing.T) {
	manager := &Manager{bridgeAuthorization: "capability"}
	principalWith := func(groups ...string) authenticator.Request {
		return authenticator.RequestFunc(func(*http.Request) (*authenticator.Response, bool, error) {
			return &authenticator.Response{User: &user.DefaultInfo{UID: "42", Groups: groups}}, true, nil
		})
	}
	request := func(path, marker string, tunnel bool) *http.Request {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if marker != "" {
			req.Header.Set(compositeOwnerHeader, marker)
		}
		if tunnel {
			req.Header.Set(compositeTunnelHeader, "1")
		}
		return req
	}

	handoff := manager.RequireOwnerTunnelForHandoffs(principalWith(apitypes.GroupVMCPHandoff))
	if _, ok, err := handoff.AuthenticateRequest(request("/mcp-connect-composite/vmcpi1own", "capability", true)); err != nil || !ok {
		t.Fatalf("a handoff the owner's tunnel delivered was refused: ok %v error %v", ok, err)
	}
	for name, req := range map[string]*http.Request{
		"a public route":        request("/mcp-connect/vmcp1records", "capability", true),
		"another route":         request("/api/me", "", false),
		"no tunnel header":      request("/mcp-connect-composite/vmcpi1own", "capability", false),
		"no owner marker":       request("/mcp-connect-composite/vmcpi1own", "", true),
		"a forged owner marker": request("/mcp-connect-composite/vmcpi1own", "forged", true),
	} {
		if _, ok, err := handoff.AuthenticateRequest(req); err == nil || ok {
			t.Errorf("%s: a handoff token authenticated outside the owner's tunnel", name)
		}
	}
	if _, ok, err := manager.RequireOwnerTunnelForHandoffs(principalWith(apitypes.GroupMCP)).AuthenticateRequest(request("/mcp-connect/vmcp1records", "", false)); err != nil || !ok {
		t.Fatalf("another principal was refused: ok %v error %v", ok, err)
	}
}

func TestCompositeForwardsAcrossReplicaWithStateStreamingCancellationAndTeardown(t *testing.T) {
	type state struct {
		sync.Mutex
		initialized bool
		requests    int
	}
	ownerState := &state{}
	enteredBlock := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	ownerHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(compositeOwnerHeader, "downstream-control")
		w.Header().Set(forwardTargetHeader, "downstream-control")
		w.Header().Set(remotedialer.ID, "downstream-control")
		if r.Header.Get("Authorization") != "Bearer original-user" || r.Header.Get("Cookie") != "" {
			http.Error(w, "the handoff token did not replace the client's credentials", http.StatusUnauthorized)
			return
		}
		// httptest.NewRequest's RemoteAddr, which neither the client's value nor its Connection header changes.
		if r.Header.Get(HandoffClientAddrHeader) != "192.0.2.1:1234" {
			http.Error(w, "the client address did not reach the owner: "+r.Header.Get(HandoffClientAddrHeader), http.StatusBadRequest)
			return
		}
		for _, name := range []string{
			compositeOwnerHeader, bridgeAuthorizationHeader, forwardTargetHeader,
			forwardErrorHeader, tunnelNameHeader, remotedialer.ID, remotedialer.Token,
		} {
			if r.Header.Get(name) != "" {
				http.Error(w, "internal control header reached owner handler", http.StatusBadRequest)
				return
			}
		}
		if r.URL.Query().Get("block") == "true" {
			enteredBlock <- struct{}{}
			<-r.Context().Done()
			canceled <- struct{}{}
			return
		}

		ownerState.Lock()
		defer ownerState.Unlock()
		ownerState.requests++
		switch r.Method {
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			if string(body) == "initialize" {
				ownerState.initialized = true
				w.Header().Set("Mcp-Session-Id", "stateful-session")
				w.WriteHeader(http.StatusCreated)
				return
			}
			if !ownerState.initialized || r.Header.Get("Mcp-Session-Id") != "stateful-session" {
				http.Error(w, "session not found", http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, "post-on-owner")
		case http.MethodGet:
			if !ownerState.initialized || r.Header.Get("Mcp-Session-Id") != "stateful-session" {
				http.Error(w, "session not found", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message\ndata: on-owner\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		case http.MethodDelete:
			if !ownerState.initialized || r.Header.Get("Mcp-Session-Id") != "stateful-session" {
				http.Error(w, "session not found", http.StatusNotFound)
				return
			}
			ownerState.initialized = false
			w.WriteHeader(http.StatusNoContent)
		}
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, firstServer := newCompositeManagerTestServer(ctx, t, ownerHandler)
	defer firstServer.Close()
	defer first.Close()
	second, secondServer := newCompositeManagerTestServer(ctx, t, ownerHandler)
	defer secondServer.Close()
	defer second.Close()

	const peerToken = "composite-peer-token"
	configureTestPeer(first, "replica-a", peerToken)
	configureTestPeer(second, "replica-b", peerToken)
	first.ReconcilePeers(map[string]string{
		"replica-b": strings.Replace(secondServer.URL, "http://", "ws://", 1) + PeerConnectPath,
	})
	second.ReconcilePeers(map[string]string{
		"replica-a": strings.Replace(firstServer.URL, "http://", "ws://", 1) + PeerConnectPath,
	})

	key := CompositeSessionKey("resolved-server")
	if err := first.ClaimCompositeSession(t.Context(), ctx, key); err != nil {
		t.Fatal(err)
	}
	waitForTestCondition(t, 10*time.Second, func() bool {
		return second.HasCompositeSession(key)
	}, "second replica did not learn composite owner")

	forward := func(manager *Manager, method, path, body string, session bool) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer client-credential")
		request.Header.Set("Cookie", "obot_access_token=client")
		request.Header.Set(forwardTargetHeader, "external-spoof")
		request.Header.Set(HandoffClientAddrHeader, "203.0.113.66:1")
		request.Header.Set("Connection", HandoffClientAddrHeader)
		if session {
			request.Header.Set("Mcp-Session-Id", "stateful-session")
		}
		recorder := httptest.NewRecorder()
		if _, err := manager.ForwardPublicComposite(recorder, request, key, "resolved-server", "original-user"); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{compositeOwnerHeader, forwardTargetHeader, remotedialer.ID} {
			if value := recorder.Header().Get(name); value != "" {
				t.Fatalf("downstream control header %s was not stripped: %q", name, value)
			}
		}
		return recorder
	}

	initialized := forward(first, http.MethodPost, "http://replica-a/mcp-connect/alias-a", "initialize", false)
	if initialized.Code != http.StatusCreated || initialized.Header().Get("Mcp-Session-Id") != "stateful-session" {
		t.Fatalf("initialize response = %d %#v", initialized.Code, initialized.Header())
	}
	posted := forward(second, http.MethodPost, "http://replica-b/mcp-connect/alias-b", "stateful", true)
	if posted.Code != http.StatusOK || posted.Body.String() != "post-on-owner" {
		t.Fatalf("stateful POST response = %d %q", posted.Code, posted.Body.String())
	}
	streamed := forward(second, http.MethodGet, "http://replica-b/mcp-connect/another-alias", "", true)
	if streamed.Code != http.StatusOK || streamed.Body.String() != "event: message\ndata: on-owner\n\n" {
		t.Fatalf("SSE response = %d %q", streamed.Code, streamed.Body.String())
	}

	cancelCtx, cancelRequest := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "http://replica-b/mcp-connect/alias?block=true", nil).WithContext(cancelCtx)
	request.Header.Set("Authorization", "Bearer original-user")
	request.Header.Set("Mcp-Session-Id", "stateful-session")
	forwardDone := make(chan error, 1)
	go func() {
		_, err := second.ForwardPublicComposite(httptest.NewRecorder(), request, key, "resolved-server", "original-user")
		forwardDone <- err
	}()
	select {
	case <-enteredBlock:
	case <-time.After(2 * time.Second):
		t.Fatal("blocking request did not reach composite owner")
	}
	cancelRequest()
	select {
	case <-forwardDone: //nolint:errcheck // Cancellation errors are expected; only termination matters here.
	case <-time.After(2 * time.Second):
		t.Fatal("canceled composite request did not return")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("owner did not observe composite request cancellation")
	}

	deleted := forward(second, http.MethodDelete, "http://replica-b/mcp-connect/alias-b", "", true)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("DELETE response = %d %q", deleted.Code, deleted.Body.String())
	}

	first.CloseCompositeSessions()
	waitForTestCondition(t, 5*time.Second, func() bool {
		return !first.HasCompositeSession(key) && !second.HasCompositeSession(key)
	}, "composite owner remained advertised after owner teardown")
	unavailable := httptest.NewRequest(http.MethodPost, "http://replica-b/mcp-connect/alias-b", strings.NewReader("stateful"))
	if _, err := second.ForwardPublicComposite(httptest.NewRecorder(), unavailable, key, "resolved-server", "original-user"); err == nil {
		t.Fatal("request unexpectedly succeeded after owner failure; client must reinitialize")
	}
}

func newCompositeManagerTestServer(ctx context.Context, t *testing.T, owner http.Handler) (*Manager, *httptest.Server) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewManager(ctx, "http://"+listener.Addr().String(), allowAllTunnelReader{}, PeerConfig{})
	if err != nil {
		listener.Close()
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+PeerConnectPath, manager.ServePeer)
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
	return manager, server
}
