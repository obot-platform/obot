package mcp

import (
	"context"
	"fmt"
	"io"
	"net"
	neturl "net/url"
	"strconv"

	"github.com/obot-platform/obot/apiclient/types"
)

// noneBackend runs no workloads: it serves remote MCP servers and vMCPs only, and needs neither Docker nor Kubernetes.
type noneBackend struct {
	// localBaseURL is Obot's own listener, which vMCP component and filter loopbacks dial instead of the public URL.
	localBaseURL string
}

func newNoneBackend(httpListenPort int) *noneBackend {
	return &noneBackend{localBaseURL: "http://" + net.JoinHostPort("localhost", strconv.Itoa(httpListenPort))}
}

// isRemoteOnlyBackend reports whether the runtime backend hosts no MCP server workloads.
func isRemoteOnlyBackend(backend string) bool {
	return backend == RuntimeBackendNone
}

// ErrHostedRuntimeUnavailable returns the error for a hosted runtime when the backend runs no workloads, or nil. Unknown
// runtimes return nil, so that validation still reports them as unsupported.
func ErrHostedRuntimeUnavailable(backend string, runtime types.Runtime) error {
	if !isRemoteOnlyBackend(backend) {
		return nil
	}
	switch runtime {
	case types.RuntimeNPX, types.RuntimeUVX, types.RuntimeContainerized, types.RuntimeOpenAPI:
		return errHostedRuntime(runtime)
	}
	return nil
}

func errHostedRuntime(runtime types.Runtime) error {
	return &ErrNotSupportedByBackend{
		Feature: fmt.Sprintf("hosted MCP server runtime %q", runtime),
		Backend: RuntimeBackendNone,
	}
}

func (n *noneBackend) ensureServerDeployment(_ context.Context, server ServerConfig) (ServerConfig, error) {
	if !DeploysNothing(server.Runtime) {
		return ServerConfig{}, errHostedRuntime(server.Runtime)
	}
	for i := range server.Components {
		server.Components[i].URL = n.transformObotHostname(server.Components[i].URL)
	}
	for i := range server.Webhooks {
		server.Webhooks[i].URL = n.transformObotHostname(server.Webhooks[i].URL)
	}
	return server, nil
}

func (n *noneBackend) deployServer(_ context.Context, server ServerConfig) error {
	if !DeploysNothing(server.Runtime) {
		return errHostedRuntime(server.Runtime)
	}
	return nil
}

func (n *noneBackend) restartServer(context.Context, ServerConfig) error {
	return &ErrNotSupportedByBackend{Feature: "restarting MCP servers", Backend: RuntimeBackendNone}
}

func (n *noneBackend) streamServerLogs(context.Context, string) (io.ReadCloser, error) {
	return nil, ErrServerNotRunning
}

func (n *noneBackend) getServerDetails(context.Context, string) (types.MCPServerDetails, error) {
	return types.MCPServerDetails{}, ErrServerNotRunning
}

// shutdownServer succeeds: there is never a workload to remove.
func (n *noneBackend) shutdownServer(context.Context, string, bool) error {
	return nil
}

func (n *noneBackend) listToolPreviewServers(context.Context) ([]toolPreviewServer, error) {
	return nil, nil
}

func (n *noneBackend) transformObotHostname(rawURL string) string {
	parsed, err := neturl.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return rawURL
	}
	base, _ := neturl.Parse(n.localBaseURL)
	parsed.Scheme = base.Scheme
	parsed.Host = base.Host
	parsed.User = nil
	return parsed.String()
}

func (n *noneBackend) remoteConfig(globalConfig RemoteMCPURLValidationConfig) (RemoteMCPURLValidationConfig, []string) {
	base, _ := neturl.Parse(n.localBaseURL)
	return globalConfig, []string{base.Host}
}
