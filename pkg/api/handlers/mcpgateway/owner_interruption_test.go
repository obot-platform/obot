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
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	_, _ = io.WriteString(gz, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"write"}}`)
	_ = gz.Close()

	for _, tc := range []struct {
		name     string
		method   string
		encoding string
		captured []byte
		// wantID is the JSON of the response id, or "" when no JSON-RPC response is expected.
		wantID string
	}{
		{
			name:     "tools/call",
			method:   http.MethodPost,
			captured: []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"write"}}`),
			wantID:   `7`,
		},
		{
			name:     "string id",
			method:   http.MethodPost,
			captured: []byte(`{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"write"}}`),
			wantID:   `"a"`,
		},
		{
			name:     "gzip call",
			method:   http.MethodPost,
			encoding: "gzip",
			captured: compressed.Bytes(),
			wantID:   `7`,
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
			name:     "oversized body",
			method:   http.MethodPost,
			captured: bytes.Repeat([]byte(" "), maxJSONRPCErrorRequestBody+1),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The forwarded body has been consumed; only the captured copy is left.
			req := httptest.NewRequest(tc.method, "/mcp-connect/vmcp", strings.NewReader(""))
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			response := ownerInterruptedResponse(req, tc.captured)
			if tc.wantID == "" {
				if response != nil {
					t.Fatalf("response = %s, want none", response.body)
				}
				return
			}
			if response == nil {
				t.Fatal("response = nil, want a JSON-RPC error")
			}
			if response.status != http.StatusOK {
				t.Errorf("status = %d, want 200", response.status)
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
