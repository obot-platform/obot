package mcpgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/mmmcp"
	"github.com/obot-platform/mmmcp/catalog"
	mmmcpconfig "github.com/obot-platform/mmmcp/config"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// componentInstructionTimeout bounds the instructions a vMCP collects from its
// components when a client initializes it. A component that does not answer in
// time contributes nothing, so a slow component cannot hold up the handshake.
const componentInstructionTimeout = 10 * time.Second

// compositeServer is the composite runtime the gateway serves. The instructions
// wrapper embeds *mmmcp.Composite and delegates every method except HTTPHandler.
type compositeServer interface {
	HTTPHandler() http.Handler
	ResolveToolCall(ctx context.Context, cfg *mmmcpconfig.Config, name string, arguments json.RawMessage) (catalog.ResolvedToolCall, bool, error)
	NotifyToolsChanged(id string)
	Close() error
}

// instructionsComposite forwards server instructions from a vMCP's components
// through the composite's initialize result. mmmcp does not yet carry the field,
// so the gateway collects the components' instructions and adds them to the
// frontend handshake its own HTTP handler returns.
type instructionsComposite struct {
	*mmmcp.Composite

	handler http.Handler
}

func newInstructionsComposite(composite *mmmcp.Composite) *instructionsComposite {
	wrapped := &instructionsComposite{Composite: composite}
	wrapped.handler = wrapped.wrap(composite.HTTPHandler())
	return wrapped
}

// HTTPHandler returns the composite handler with vMCP instructions added.
func (c *instructionsComposite) HTTPHandler() http.Handler { return c.handler }

func isMCPHandshakeRequest(req *http.Request) bool {
	if req.Method != http.MethodPost || req.Body == nil {
		return false
	}
	body, err := readMCPProxyRequest(req)
	if err != nil {
		return false
	}
	var message mcp.Message
	if decodeMCPHookMessage(body, &message) != nil {
		return false
	}
	return message.Method == "initialize" || message.Method == "server/discover"
}

func (c *instructionsComposite) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isMCPHandshakeRequest(r) {
			next.ServeHTTP(w, r)
			return
		}

		serverConfig, ok := r.Context().Value(upstreamCaptureConfigKey{}).(mcp.ServerConfig)
		if !ok || serverConfig.Runtime != types.RuntimeVMCP || len(serverConfig.Components) == 0 {
			next.ServeHTTP(w, r)
			return
		}

		authorization := r.Header.Get("Authorization")
		buffered := &bufferedResponse{header: make(http.Header)}
		next.ServeHTTP(buffered, r)

		body := buffered.body.Bytes()
		instructions := collectComponentInstructions(r.Context(), serverConfig.Components, authorization)
		body = injectInitializeInstructions(body, buffered.header.Get("Content-Type"), instructions)
		if len(body) != buffered.body.Len() {
			buffered.header.Del("Content-Length")
		}

		maps.Copy(w.Header(), buffered.header)
		status := buffered.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
}

func collectComponentInstructions(ctx context.Context, components []mcp.ComponentServer, authorization string) string {
	ctx, cancel := context.WithTimeout(ctx, componentInstructionTimeout)
	defer cancel()

	values := make([]string, len(components))
	var wg sync.WaitGroup
	for i := range components {
		if components[i].URL == "" {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			values[i] = componentInstructions(ctx, components[i].URL, authorization)
		}(i)
	}
	wg.Wait()

	var present []string
	var names []string
	for i, value := range values {
		if value == "" {
			continue
		}
		present = append(present, value)
		name := components[i].DisplayName
		if name == "" {
			name = components[i].Name
		}
		names = append(names, name)
	}

	switch len(present) {
	case 0:
		return ""
	case 1:
		return present[0]
	default:
		var combined strings.Builder
		for i, value := range present {
			if i > 0 {
				combined.WriteString("\n\n")
			}
			combined.WriteString("## ")
			combined.WriteString(names[i])
			combined.WriteString("\n\n")
			combined.WriteString(value)
		}
		return combined.String()
	}
}

type authorizationTransport struct {
	authorization string
}

func (t authorizationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	if t.authorization != "" {
		clone.Header.Set("Authorization", t.authorization)
	}
	return http.DefaultTransport.RoundTrip(clone)
}

func componentInstructions(ctx context.Context, endpoint, authorization string) string {
	client := gomcp.NewClient(&gomcp.Implementation{Name: "Obot MCP Gateway", Version: "instructions"}, nil)
	session, err := client.Connect(ctx, &gomcp.StreamableClientTransport{
		Endpoint:             endpoint,
		HTTPClient:           &http.Client{Transport: authorizationTransport{authorization: authorization}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		return ""
	}
	defer session.Close()

	result := session.InitializeResult()
	if result == nil {
		return ""
	}
	return result.Instructions
}

func injectInitializeInstructions(body []byte, contentType, instructions string) []byte {
	if instructions == "" || !strings.Contains(strings.ToLower(contentType), "application/json") {
		return body
	}
	if existing := gjson.GetBytes(body, "result.instructions"); existing.Exists() && existing.String() != "" {
		return body
	}
	if !gjson.GetBytes(body, "result").Exists() {
		return body
	}
	updated, err := sjson.SetBytes(body, "result.instructions", instructions)
	if err != nil {
		return body
	}
	return updated
}

type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *bufferedResponse) Header() http.Header { return r.header }
func (r *bufferedResponse) WriteHeader(statusCode int) {
	if r.status == 0 {
		r.status = statusCode
	}
}
func (r *bufferedResponse) Write(data []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(data)
}
func (r *bufferedResponse) Flush() {}
