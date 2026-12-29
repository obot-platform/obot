package mcpgateway

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOwnerInterruptedResponse(t *testing.T) {
	gzipped := func(body string) []byte {
		var compressed bytes.Buffer
		gz := gzip.NewWriter(&compressed)
		_, _ = io.WriteString(gz, body)
		_ = gz.Close()
		return compressed.Bytes()
	}
	tooLarge := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"write","arguments":{"data":"` +
		strings.Repeat("x", maxJSONRPCErrorRequestBody) + `"}}}`

	for _, tc := range []struct {
		name     string
		method   string
		encoding string
		captured []byte
		// wantStatus is 0 when the caller should keep its retryable 503.
		wantStatus int
		// wantID is the JSON of the response id of a JSON-RPC error.
		wantID string
	}{
		{
			name:       "tools/call",
			method:     http.MethodPost,
			captured:   []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"write"}}`),
			wantStatus: http.StatusOK,
			wantID:     `7`,
		},
		{
			name:       "string id",
			method:     http.MethodPost,
			captured:   []byte(`{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"write"}}`),
			wantStatus: http.StatusOK,
			wantID:     `"a"`,
		},
		{
			name:       "gzip call",
			method:     http.MethodPost,
			encoding:   "gzip",
			captured:   gzipped(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"write"}}`),
			wantStatus: http.StatusOK,
			wantID:     `7`,
		},
		{
			name:     "initialize",
			method:   http.MethodPost,
			captured: []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`),
		},
		{
			name:     "ping",
			method:   http.MethodPost,
			captured: []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`),
		},
		{
			name:     "tools/list",
			method:   http.MethodPost,
			captured: []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`),
		},
		{
			name:     "notification",
			method:   http.MethodPost,
			captured: []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`),
		},
		{
			name:   "GET",
			method: http.MethodGet,
		},
		{
			name:     "truncated body",
			method:   http.MethodPost,
			captured: []byte(`{"jsonrpc":"2.0","id":7,"meth`),
		},
		{
			name:       "oversized body",
			method:     http.MethodPost,
			captured:   []byte(tooLarge)[:maxJSONRPCErrorRequestBody+1],
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:       "oversized once decompressed",
			method:     http.MethodPost,
			encoding:   "gzip",
			captured:   gzipped(tooLarge),
			wantStatus: http.StatusInternalServerError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The forwarded body has been consumed; only the captured copy is left.
			req := httptest.NewRequest(tc.method, "/mcp-connect/vmcp", strings.NewReader(""))
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			response := ownerInterruptedResponse(req, tc.captured)
			if tc.wantStatus == 0 {
				if response != nil {
					t.Fatalf("response = %d %s, want none", response.status, response.body)
				}
				return
			}
			if response == nil {
				t.Fatalf("response = nil, want %d", tc.wantStatus)
			}
			if response.status != tc.wantStatus {
				t.Errorf("status = %d, want %d", response.status, tc.wantStatus)
			}
			if tc.wantID == "" {
				if !strings.Contains(string(response.body), errOwnerInterrupted.Error()) {
					t.Errorf("body = %q, want it to say %q", response.body, errOwnerInterrupted)
				}
				return
			}
			var decoded struct {
				ID    json.RawMessage `json:"id"`
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(response.body, &decoded); err != nil {
				t.Fatal(err)
			}
			if string(decoded.ID) != tc.wantID {
				t.Errorf("id = %s, want %s", decoded.ID, tc.wantID)
			}
			if decoded.Error.Message != errOwnerInterrupted.Error() {
				t.Errorf("message = %q, want %q", decoded.Error.Message, errOwnerInterrupted)
			}
		})
	}
}

func TestOwnerRequestCaptureKeepsOnlyWhatDecodingNeeds(t *testing.T) {
	var capture ownerRequestCapture
	body := bytes.Repeat([]byte("x"), maxJSONRPCErrorRequestBody+10)
	if n, err := io.Copy(io.Discard, io.TeeReader(bytes.NewReader(body), &capture)); err != nil || n != int64(len(body)) {
		t.Fatalf("copied %d, %v; want %d, nil", n, err, len(body))
	}
	if got := len(capture.Bytes()); got != maxJSONRPCErrorRequestBody+1 {
		t.Errorf("captured %d bytes, want %d", got, maxJSONRPCErrorRequestBody+1)
	}
}

// The transport can still be writing the request body when an early error response makes the forward return.
func TestOwnerRequestCaptureIsSafeWhileTheForwarderWrites(t *testing.T) {
	var capture ownerRequestCapture
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			_, _ = capture.Write([]byte("x"))
		}
	}()
	for range 100 {
		_ = capture.Bytes()
	}
	<-done
	if got := len(capture.Bytes()); got != 100 {
		t.Errorf("captured %d bytes, want 100", got)
	}
}
