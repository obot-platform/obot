package mcpgateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/obot-platform/obot/pkg/mcp"
)

// BenchmarkDecodeMCPHookJSON compares the hook decoder with the encoding/json decode it
// replaced, for the whole message and for the params alone.
func BenchmarkDecodeMCPHookJSON(b *testing.B) {
	for _, size := range benchmarkPayloadSizes {
		body := benchmarkToolCall(size)
		params := benchmarkParams(b, body)
		b.Run("message/encoding-json/"+benchmarkSizeName(size), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				var message mcp.Message
				if err := json.Unmarshal(body, &message); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("message/hook-decoder/"+benchmarkSizeName(size), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				var message mcp.Message
				if err := decodeMCPHookJSON(body, &message); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("name/encoding-json/"+benchmarkSizeName(size), func(b *testing.B) {
			b.SetBytes(int64(len(params)))
			b.ReportAllocs()
			for b.Loop() {
				var p struct {
					Name string `json:"name"`
				}
				if err := json.Unmarshal(params, &p); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("name/hook-decoder/"+benchmarkSizeName(size), func(b *testing.B) {
			b.SetBytes(int64(len(params)))
			b.ReportAllocs()
			for b.Loop() {
				var p struct {
					Name string `json:"name"`
				}
				if err := decodeMCPHookJSON(params, &p); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func authorizationFilters(n int) mcp.Hooks {
	hooks := make(mcp.Hooks, 0, n)
	for i := range n {
		hooks = append(hooks, mcp.HookMapping{Name: "tools/call", Authorization: authorizationHook(fmt.Sprintf("authorization-%d", i))})
	}
	return hooks
}

// BenchmarkAuthorizationFilterRequest is scenarios d-f. The runner answers in-process, so the
// benchmarks measure Obot's own work: parsing, building each authorization request, and the
// rewrite check.
func BenchmarkAuthorizationFilterRequest(b *testing.B) {
	contentFilter := mcp.HookMapping{Name: "tools/call", Params: map[string]string{"direction": "request"}, Targets: []mcp.HookTarget{{Target: "content/filter"}}}
	for _, size := range benchmarkPayloadSizes {
		body := benchmarkToolCall(size)
		params := benchmarkParams(b, body)
		for _, scenario := range []struct {
			name    string
			filters int
			rewrite bool
		}{
			{
				name:    "d-one-filter",
				filters: 1,
			},
			{
				name:    "e-one-filter-content-rewrite",
				filters: 1,
				rewrite: true,
			},
			{
				name:    "f-three-filters",
				filters: 3,
			},
		} {
			b.Run(scenario.name+"/"+benchmarkSizeName(size), func(b *testing.B) {
				hooks := authorizationFilters(scenario.filters)
				runner := new(scriptedMCPHookRunner)
				if scenario.rewrite {
					hooks = append(hooks, contentFilter)
					runner = redactingRunner(params)
				}
				runner.unrecorded = true
				b.SetBytes(int64(len(body)))
				b.ReportAllocs()
				for b.Loop() {
					// The content runner records its calls; drop them so they don't accumulate.
					runner.calls = nil
					req, err := http.NewRequest(http.MethodPost, "http://obot.example/mcp", bytes.NewReader(body))
					if err != nil {
						b.Fatal(err)
					}
					req.Header.Set("Content-Type", "application/json")
					// The handler builds an authorizer per request, as here.
					processor, err := newHookProcessor(req, runner, hooks, nil, nil, nil, nil, nil, testAuthorizer())
					if err != nil {
						b.Fatal(err)
					}
					if _, blocked, err := processor.blockedRequest(); blocked {
						b.Fatalf("request blocked: %v", err)
					}
				}
			})
		}
	}
}
