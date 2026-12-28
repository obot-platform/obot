package tunnel

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// startCompositeOwnerThatGoesAway starts a composite owner that receives a request, optionally starts a response, and
// then loses its registration while the request is in flight.
func startCompositeOwnerThatGoesAway(t *testing.T, startResponse func(http.ResponseWriter)) (*Manager, string, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	manager, server := newCompositeManagerTestServer(t.Context(), t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls.Add(1)
		if startResponse != nil {
			startResponse(w)
			_ = http.NewResponseController(w).Flush()
		}
		entered <- struct{}{}
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	t.Cleanup(manager.Close)
	key := CompositeSessionKey("server")
	lifetime, stopOwner := context.WithCancel(context.Background())
	t.Cleanup(stopOwner)
	if err := manager.ClaimCompositeSession(t.Context(), lifetime, key); err != nil {
		t.Fatal(err)
	}
	go func() {
		<-entered
		time.Sleep(300 * time.Millisecond)
		stopOwner()
	}()
	return manager, key, &calls
}

func TestCompositeOwnerLossAfterDeliveryReportsMayHaveReachedOwner(t *testing.T) {
	manager, key, calls := startCompositeOwnerThatGoesAway(t, nil)
	request := httptest.NewRequest(http.MethodPost, "http://replica/mcp-connect/vmcp1test", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write"}}`))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	mayHaveReachedOwner, err := manager.ForwardPublicComposite(recorder, request, key, "server", "token")
	if err == nil {
		t.Fatal("forwarding succeeded after the owner went away")
	}
	if !mayHaveReachedOwner {
		t.Fatalf("mayHaveReachedOwner = false, want true: the owner received the request")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("owner executions = %d, want 1", got)
	}
	if recorder.Body.Len() != 0 || len(recorder.Header()) != 0 || recorder.Flushed {
		t.Fatalf("forwarding wrote a response before failing: headers=%v body=%q", recorder.Header(), recorder.Body.String())
	}
}

func TestCompositeCutResponseAbortsUnlessListening(t *testing.T) {
	for _, tc := range []struct {
		name        string
		headers     map[string]string
		contentType string
		body        string
		wantAbort   bool
	}{
		{
			name:        "SSE tool call cut mid-event",
			headers:     map[string]string{"Mcp-Method": "tools/call"},
			contentType: "text/event-stream",
			body:        `data: {"partial"`,
			wantAbort:   true,
		},
		{
			name:        "JSON response cut mid-body",
			headers:     map[string]string{"Mcp-Method": "tools/call"},
			contentType: "application/json",
			body:        `{"jsonrpc":"2.0","id":1,"result":`,
			wantAbort:   true,
		},
		{
			name:        "subscriptions/listen stream cut between events",
			headers:     map[string]string{"Mcp-Method": "subscriptions/listen"},
			contentType: "text/event-stream",
			body:        "event: message\ndata: {}\n\n",
			wantAbort:   false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, key, calls := startCompositeOwnerThatGoesAway(t, func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", tc.contentType)
				_, _ = io.WriteString(w, tc.body)
			})
			request := httptest.NewRequest(http.MethodPost, "http://replica/mcp-connect/vmcp1test", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`))
			request.Header.Set("Content-Type", "application/json")
			for name, value := range tc.headers {
				request.Header.Set(name, value)
			}
			recorder := httptest.NewRecorder()
			var (
				mayHaveReachedOwner bool
				forwardErr          error
				recovered           any
			)
			func() {
				defer func() { recovered = recover() }()
				mayHaveReachedOwner, forwardErr = manager.ForwardPublicComposite(recorder, request, key, "server", "token")
			}()
			if got := calls.Load(); got != 1 {
				t.Fatalf("owner executions = %d, want 1", got)
			}
			if recorder.Body.String() != tc.body {
				t.Fatalf("forwarded body = %q, want %q", recorder.Body.String(), tc.body)
			}
			if tc.wantAbort {
				if recovered != http.ErrAbortHandler {
					t.Fatalf("recovered = %v, want http.ErrAbortHandler", recovered)
				}
				if forwardErr != nil {
					t.Fatalf("forward error = %v, want nil because the connection was aborted", forwardErr)
				}
				return
			}
			if recovered != nil {
				t.Fatalf("recovered = %v, want no panic", recovered)
			}
			if forwardErr != nil {
				t.Fatalf("forward error = %v, want nil", forwardErr)
			}
			if !mayHaveReachedOwner {
				t.Fatal("mayHaveReachedOwner = false, want true")
			}
		})
	}
}

func TestCompositeCutStreamDoesNotLookComplete(t *testing.T) {
	for _, tc := range []struct {
		name      string
		headers   map[string]string
		body      string
		wantError bool
	}{
		{
			name:      "tool call stream",
			headers:   map[string]string{"Mcp-Method": "tools/call"},
			body:      `data: {"partial"`,
			wantError: true,
		},
		{
			name:      "subscriptions/listen stream",
			headers:   map[string]string{"Mcp-Method": "subscriptions/listen"},
			body:      "event: message\ndata: {}\n\n",
			wantError: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, key, calls := startCompositeOwnerThatGoesAway(t, func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.body)
			})
			done := make(chan struct{})
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				if _, err := manager.ForwardPublicComposite(w, r, key, "server", "token"); err != nil {
					http.Error(w, "composite owner is unavailable", http.StatusServiceUnavailable)
				}
			}))
			defer gateway.Close()
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, gateway.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/json")
			for name, value := range tc.headers {
				request.Header.Set(name, value)
			}
			response, err := gateway.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, readErr := io.ReadAll(response.Body)
			<-done
			if response.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", response.StatusCode)
			}
			if string(body) != tc.body {
				t.Fatalf("body = %q, want %q", body, tc.body)
			}
			if tc.wantError && readErr == nil {
				t.Fatal("a truncated stream ended as a complete response")
			}
			if !tc.wantError && readErr != nil {
				t.Fatalf("subscriptions/listen stream read error = %v, want clean end", readErr)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("owner executions = %d, want 1", got)
			}
		})
	}
}
