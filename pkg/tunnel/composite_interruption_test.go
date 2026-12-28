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

// TestForwardPublicCompositeOwnerInterruption cancels the owner's registration while a forwarded request is in flight.
func TestForwardPublicCompositeOwnerInterruption(t *testing.T) {
	for _, tc := range []struct {
		name        string
		contentType string
		// written is what the owner sends before it goes away, or the whole response when complete.
		written    string
		complete   bool
		wantStatus int
		wantErr    bool
	}{
		{
			name:       "before headers",
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:        "SSE cut mid-event",
			contentType: "text/event-stream",
			written:     `data: {"partial"`,
			wantStatus:  http.StatusOK,
			wantErr:     true,
		},
		{
			name:        "JSON cut mid-body",
			contentType: "application/json",
			written:     `{"jsonrpc":"2.0"`,
			wantStatus:  http.StatusOK,
			wantErr:     true,
		},
		{
			name:        "complete SSE",
			contentType: "text/event-stream",
			written:     "data: {\"ok\":true}\n\n",
			complete:    true,
			wantStatus:  http.StatusOK,
		},
		{
			name:        "complete JSON",
			contentType: "application/json",
			written:     `{"ok":true}`,
			complete:    true,
			wantStatus:  http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var executions atomic.Int32
			entered := make(chan struct{}, 1)
			manager, server := newCompositeManagerTestServer(t.Context(), t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				executions.Add(1)
				if tc.written != "" {
					w.Header().Set("Content-Type", tc.contentType)
					_, _ = io.WriteString(w, tc.written)
					_ = http.NewResponseController(w).Flush()
				}
				if tc.complete {
					return
				}
				entered <- struct{}{}
				<-r.Context().Done()
			}))
			defer server.Close()
			defer manager.Close()

			key := CompositeSessionKey("server")
			lifetime, stopOwner := context.WithCancel(context.Background())
			defer stopOwner()
			if err := manager.ClaimCompositeSession(t.Context(), lifetime, key); err != nil {
				t.Fatal(err)
			}

			var reached bool
			var forwardErr error
			done := make(chan struct{})
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				reached, forwardErr = manager.ForwardPublicComposite(w, r, key, "server", "token")
				if forwardErr != nil { // as Handler.forwardPublicVMCP answers an undelivered request
					http.Error(w, "composite owner is unavailable", http.StatusServiceUnavailable)
				}
			}))
			defer gateway.Close()
			if !tc.complete {
				go func() {
					<-entered
					if tc.written != "" {
						// Let the partial response reach the client before the owner goes away.
						time.Sleep(200 * time.Millisecond)
					}
					stopOwner()
				}()
			}

			client := &http.Client{Timeout: 10 * time.Second}
			response, err := client.Post(gateway.URL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write"}}`))
			if err != nil {
				<-done
				// An unflushed response is aborted before its headers leave the gateway: the client still sees an error.
				if !tc.wantErr {
					t.Fatal(err)
				}
				return
			}
			defer response.Body.Close()
			body, readErr := io.ReadAll(response.Body)
			<-done

			if response.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", response.StatusCode, tc.wantStatus, body)
			}
			if got := executions.Load(); got != 1 {
				t.Errorf("executions = %d, want 1", got)
			}
			if tc.wantErr != (readErr != nil) {
				t.Fatalf("read error = %v, want error %v (body %q)", readErr, tc.wantErr, body)
			}
			if tc.complete && string(body) != tc.written {
				t.Errorf("body = %q, want %q", body, tc.written)
			}
			if tc.wantStatus == http.StatusServiceUnavailable && (!reached || forwardErr == nil) {
				t.Errorf("mayHaveReachedOwner = %v, err = %v; want true and an error", reached, forwardErr)
			}
		})
	}
}
