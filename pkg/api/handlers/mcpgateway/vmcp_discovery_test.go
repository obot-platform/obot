package mcpgateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/obot-platform/mmmcp"
	"github.com/obot-platform/obot/apiclient/types"
	obotmcp "github.com/obot-platform/obot/pkg/mcp"
)

// A slow or unavailable component must not discard the catalog of its healthy
// siblings. Before this regression, mmmcp compiled a vMCP catalog atomically,
// so one component's discovery failure answered the whole sessionless request
// with HTTP 500.
func TestVMCPDiscoveryKeepsHealthyComponentsWhenSiblingFails(t *testing.T) {
	healthyServer := gomcp.NewServer(&gomcp.Implementation{Name: "healthy", Version: "test"}, nil)
	healthyServer.AddResource(&gomcp.Resource{URI: "test://healthy/resource", Name: "healthy-resource"}, func(context.Context, *gomcp.ReadResourceRequest) (*gomcp.ReadResourceResult, error) {
		return &gomcp.ReadResourceResult{Contents: []*gomcp.ResourceContents{{URI: "test://healthy/resource", Text: "healthy"}}}, nil
	})
	healthy := httptest.NewServer(gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return healthyServer }, nil))
	defer healthy.Close()

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(100 * time.Millisecond):
			http.Error(w, "discovery unavailable", http.StatusInternalServerError)
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()

	handler, err := NewHandler(t.Context(), nil, nil, nil, nil, "", "", "", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()

	cfg := obotmcp.MMMCPConfig(obotmcp.ServerConfig{
		Runtime:       types.RuntimeVMCP,
		MCPServerName: "vmcpi1discovery",
		Components: []obotmcp.ComponentServer{
			{DisplayName: "healthy", URL: healthy.URL},
			{DisplayName: "slow", URL: slow.URL},
		},
	}, nil)

	frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.composite.HTTPHandler().ServeHTTP(w, r.WithContext(mmmcp.ContextWithConfig(r.Context(), cfg)))
	}))
	defer frontend.Close()

	client := gomcp.NewClient(&gomcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &gomcp.StreamableClientTransport{Endpoint: frontend.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("sessionless initialize failed because one component was unavailable: %v", err)
	}
	defer session.Close()

	listed, err := session.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatalf("resources/list failed because one component was unavailable: %v", err)
	}
	for _, resource := range listed.Resources {
		if resource.URI == "test://healthy/resource" {
			return
		}
	}
	t.Fatalf("healthy component's resource is missing from %#v", listed.Resources)
}
