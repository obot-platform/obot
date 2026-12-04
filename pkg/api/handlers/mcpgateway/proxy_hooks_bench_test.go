package mcpgateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/obot-platform/obot/pkg/mcp"
)

// These benchmarks measure the request path every filtered MCP call takes, with no
// authorization filter configured. They compile against upstream main too, so the
// content-filter cost can be compared before and after authorization filters.

// benchmarkPayloadSizes are the tool-argument sizes measured: a typical call, a large one,
// and a worst case near the 10 MiB hook limit.
var (
	benchmarkPayloadSizes = []int{1 << 10, 100 << 10, 5 << 20}
)

// benchmarkToolCall returns a tools/call request whose arguments are about size bytes of
// nested records, which a decoder has to scan structurally rather than as one string.
func benchmarkToolCall(size int) []byte {
	var args strings.Builder
	args.WriteString(`{"records":[`)
	for i := 0; args.Len() < size; i++ {
		if i > 0 {
			args.WriteByte(',')
		}
		fmt.Fprintf(&args, `{"id":%d,"name":"customer-%d","active":true,"tags":["a","b"],"notes":"lorem ipsum dolor sit amet"}`, i, i)
	}
	args.WriteString(`]}`)
	return fmt.Appendf(nil, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_customer","arguments":%s}}`, args.String())
}

func benchmarkSizeName(size int) string {
	if size >= 1<<20 {
		return fmt.Sprintf("%dMiB", size>>20)
	}
	return fmt.Sprintf("%dKiB", size>>10)
}

// redactingRunner is a content filter that changes the arguments but not the tool, as a
// redaction filter would.
func redactingRunner(params json.RawMessage) *scriptedMCPHookRunner {
	redacted := json.RawMessage(bytes.Replace(params, []byte("customer-0"), []byte("customer-X"), 1))
	return &scriptedMCPHookRunner{run: func(input mcp.SessionMessageHook, _ string) (mcp.SessionMessageHook, bool, error) {
		message := *input.Message
		message.Params = redacted
		return mcp.SessionMessageHook{Accept: true, Mutated: true, Message: &message}, true, nil
	}}
}

func benchmarkParams(b *testing.B, body []byte) json.RawMessage {
	b.Helper()
	var message mcp.Message
	if err := json.Unmarshal(body, &message); err != nil {
		b.Fatal(err)
	}
	return message.Params
}

func runHookProcessorBenchmark(b *testing.B, body []byte, runner mcp.HookRunner, hooks mcp.Hooks) {
	b.Helper()
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		req, err := http.NewRequest(http.MethodPost, "http://obot.example/mcp", bytes.NewReader(body))
		if err != nil {
			b.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		processor, err := newHookProcessor(req, runner, hooks, nil, nil, nil, nil, nil)
		if err != nil {
			b.Fatal(err)
		}
		if _, blocked, err := processor.blockedRequest(); blocked {
			b.Fatalf("request blocked: %v", err)
		}
	}
}

// BenchmarkContentFilterRequest is scenarios a-c: no filters, a content filter that passes
// the request through, and one that rewrites its arguments.
func BenchmarkContentFilterRequest(b *testing.B) {
	contentFilter := mcp.Hooks{{Name: "tools/call", Params: map[string]string{"direction": "request"}, Targets: []mcp.HookTarget{{Target: "content/filter"}}}}
	for _, size := range benchmarkPayloadSizes {
		body := benchmarkToolCall(size)
		b.Run("a-no-filters/"+benchmarkSizeName(size), func(b *testing.B) {
			runHookProcessorBenchmark(b, body, new(scriptedMCPHookRunner), nil)
		})
		b.Run("b-content-passthrough/"+benchmarkSizeName(size), func(b *testing.B) {
			runHookProcessorBenchmark(b, body, new(scriptedMCPHookRunner), contentFilter)
		})
		b.Run("c-content-rewrite/"+benchmarkSizeName(size), func(b *testing.B) {
			runHookProcessorBenchmark(b, body, redactingRunner(benchmarkParams(b, body)), contentFilter)
		})
	}
}
