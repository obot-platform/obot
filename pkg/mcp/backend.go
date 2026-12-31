package mcp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oasdiff/yaml"
	mmmcpconfig "github.com/obot-platform/mmmcp/config"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/mcp/attribution"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/version"
	"golang.org/x/net/http/httpproxy"
)

const (
	defaultContainerPort          = 8099
	defaultWebhookToolName        = "fire-webhook"
	serviceUnavailableGracePeriod = 10 * time.Second
	// mcpEndpointHostAttempts bounds the initialize POSTs mcpEndpointHost sends each Host while its answers are
	// inconclusive.
	mcpEndpointHostAttempts = 5

	runtimeBackendDocker          = "docker"
	RuntimeBackendKubernetes      = "kubernetes"
	runtimeBackendKubernetesShort = "k8s"
	RuntimeBackendNone            = "none"
)

var (
	ErrHealthCheckTimeout     = errors.New("timed out waiting for MCP server to be ready")
	ErrHealthCheckFailed      = errors.New("MCP server is not healthy")
	ErrPodCrashLoopBackOff    = errors.New("pod is in CrashLoopBackOff state")
	ErrImagePullFailed        = errors.New("failed to pull container image")
	ErrPodSchedulingFailed    = errors.New("pod could not be scheduled")
	ErrPodConfigurationFailed = errors.New("pod configuration is invalid")
	ErrInsufficientCapacity   = errors.New("insufficient cluster capacity to deploy MCP server")
)

type backend interface {
	// ensureServerDeployment validates before deployment, skips validation on cache hits,
	// and returns the updated ServerConfig.
	ensureServerDeployment(ctx context.Context, serverConfig ServerConfig) (ServerConfig, error)

	// deployServer will deploy a server if it is not already deployed, and will not wait or do any readiness checks
	deployServer(ctx context.Context, server ServerConfig) error
	streamServerLogs(ctx context.Context, id string) (io.ReadCloser, error)
	getServerDetails(ctx context.Context, id string) (types.MCPServerDetails, error)
	restartServer(ctx context.Context, server ServerConfig) error
	shutdownServer(ctx context.Context, id string, hardShutdown bool) error
	transformObotHostname(url string) string
	remoteConfig(globalConfig RemoteMCPURLValidationConfig) (RemoteMCPURLValidationConfig, []string)
	// listToolPreviewServers returns every deployed tool preview server, whichever Obot replica launched it.
	listToolPreviewServers(ctx context.Context) ([]toolPreviewServer, error)
}

type ErrNotSupportedByBackend struct {
	Feature, Backend string
}

type mmmcpFileConfig struct {
	Name    string            `json:"name" yaml:"name"`
	Version string            `json:"version" yaml:"version"`
	Servers []mmmcpFileServer `json:"servers" yaml:"servers"`
}

type mmmcpFileServer struct {
	Name               string            `json:"name" yaml:"name"`
	URL                string            `json:"url,omitempty" yaml:"url,omitempty"`
	Headers            map[string]string `json:"headers,omitempty" yaml:"headers,omitempty"`
	PassthroughHeaders []string          `json:"passthroughHeaders,omitempty" yaml:"passthroughHeaders,omitempty"`
	Command            string            `json:"command,omitempty" yaml:"command,omitempty"`
	Args               []string          `json:"args,omitempty" yaml:"args,omitempty"`
	Env                map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	Timeout            string            `json:"timeout,omitempty" yaml:"timeout,omitempty"`
}

func IsKubernetesBackend(backend string) bool {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case RuntimeBackendKubernetes, runtimeBackendKubernetesShort:
		return true
	default:
		return false
	}
}

func (e *ErrNotSupportedByBackend) Error() string {
	if e.Backend == RuntimeBackendNone {
		return fmt.Sprintf("%s is unavailable: Obot is running in remote-only mode (MCP runtime backend %q), which supports only remote MCP servers", e.Feature, e.Backend)
	}
	return fmt.Sprintf("feature %s is not supported by %s backend", e.Feature, e.Backend)
}

// hostedContainerHost returns the Host a containerized server at serverURL listens as, localhost on its container port,
// or "" for other runtimes. Images that guard against DNS rebinding, such as mcp-grafana, accept only this Host.
func hostedContainerHost(server ServerConfig, serverURL string) string {
	if server.Runtime != types.RuntimeContainerized || server.ContainerPort <= 0 {
		return ""
	}
	// Go asks an HTTP proxy for the URL built from Host, so a proxied request would reach the proxy's own loopback.
	u, err := url.Parse(serverURL)
	if err != nil {
		return ""
	}
	if proxy, err := httpproxy.FromEnvironment().ProxyFunc()(u); err != nil || proxy != nil {
		return ""
	}
	return net.JoinHostPort("localhost", strconv.Itoa(server.ContainerPort))
}

// withLoopbackHost adds loopbackHost to the Hosts readiness probes once the server rejected the dialed Host (host "")
// with the status a Host allowlist answers with: 403 from mcp-grafana and the Go and TypeScript MCP SDKs, 421 from the
// Python MCP SDK. The dialed Host stays first and keeps being retried, so a server that rejected it only transiently
// keeps it unless the loopback Host answers first.
func withLoopbackHost(hosts []string, host string, status int, loopbackHost string) []string {
	if host == "" && loopbackHost != "" && len(hosts) == 1 && hostRejected(status) {
		return append(hosts, loopbackHost)
	}
	return hosts
}

func hostRejected(status int) bool {
	return status == http.StatusForbidden || status == http.StatusMisdirectedRequest
}

// newInitializeRequest returns the readiness initialize POST to the MCP endpoint at url, sent with Host host ("" for
// the dialed address).
func newInitializeRequest(ctx context.Context, url, host string, server ServerConfig) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(streamableHTTPHealthcheckBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Host = host
	req.Header.Set("Accept", "application/json,text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	maps.Copy(req.Header, attribution.Configured(nil, server.PassthroughHeaderNames, server.PassthroughHeaderValues))
	return req, nil
}

// sendInitialize sends req, ends the probe session it opens, and returns the answer's status and body.
func sendInitialize(client *http.Client, req *http.Request, server ServerConfig) (int, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if sessionID := resp.Header.Get("Mcp-Session-Id"); resp.StatusCode == http.StatusOK && sessionID != "" {
		// Send a cancellation, since we don't need this session.
		// If we get any errors, ignore them, because it doesn't matter for us.
		del, err := http.NewRequestWithContext(req.Context(), http.MethodDelete, req.URL.String(), nil)
		if err == nil {
			del.Host = req.Host
			del.Header.Set("Mcp-Session-Id", sessionID)
			maps.Copy(del.Header, attribution.Configured(nil, server.PassthroughHeaderNames, server.PassthroughHeaderValues))
			if resp, err := client.Do(del); err == nil {
				_ = resp.Body.Close()
			}
		}
	}
	return resp.StatusCode, body, nil
}

// hostAnswers reports the dialed Host's last answer and, once the loopback Host was tried, its last answer too.
func hostAnswers(dialedErr error, loopbackHost string, loopbackErr error) error {
	if loopbackErr == nil {
		return dialedErr
	}
	return fmt.Errorf("dialed Host: %w; Host %s: %w", dialedErr, loopbackHost, loopbackErr)
}

// mcpEndpointHost returns loopbackHost when the MCP endpoint at url rejects the dialed Host with 403 or 421 and
// accepts loopbackHost, and "" otherwise. A 404 for loopbackHost is not acceptance: a Host-routing proxy, such as
// Istio's Envoy, answers 404 for a Host it has no route for. It runs after the health endpoint passed, which stays the readiness gate, so
// it fails readiness only when ctx ends, so that no Host is cached from an unfinished probe.
func mcpEndpointHost(ctx context.Context, client *http.Client, url, loopbackHost string, server ServerConfig) (string, error) {
	for _, host := range []string{"", loopbackHost} {
		status, err := initializeStatus(ctx, client, url, host, server)
		if err != nil {
			return "", err
		}
		// Keep the dialed Host unless it is rejected and the loopback Host conclusively is not.
		if host == "" && !hostRejected(status) || host != "" && (status == 0 || status == http.StatusNotFound || hostRejected(status)) {
			return "", nil
		}
	}
	return loopbackHost, nil
}

// initializeStatus returns the status the MCP endpoint answers an initialize POST sent with Host host. A Host check
// answers at once, so when client times out it returns 408 at once: the Host was not rejected. Any other transport
// error, 502, 503 or 504 does not show whether the server accepted the Host, so it retries those up to
// mcpEndpointHostAttempts times and returns 0 if every answer was one of them. It returns an error only when ctx ends.
func initializeStatus(ctx context.Context, client *http.Client, url, host string, server ServerConfig) (int, error) {
	for attempt := range mcpEndpointHostAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return 0, fmt.Errorf("%w: %w", ErrHealthCheckTimeout, ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
		req, err := newInitializeRequest(ctx, url, host, server)
		if err != nil {
			return 0, nil
		}
		status, _, err := sendInitialize(client, req, server)
		if ctx.Err() != nil {
			return 0, fmt.Errorf("%w: %w", ErrHealthCheckTimeout, ctx.Err())
		}
		if os.IsTimeout(err) {
			// A Host check answers at once, so a slow answer is not a rejection.
			return http.StatusRequestTimeout, nil
		}
		if err == nil && status != http.StatusBadGateway && status != http.StatusServiceUnavailable && status != http.StatusGatewayTimeout {
			return status, nil
		}
	}
	return 0, nil
}

// ensureServerReady waits until the server at url answers like an MCP server and returns the Host it answered to: ""
// for the dialed address, or the server's own loopback Host when it rejected the dialed one.
func ensureServerReady(ctx context.Context, url string, server ServerConfig) (string, error) {
	// Ensure we can actually hit the service URL.
	client := &http.Client{
		Timeout: time.Second,
	}

	loopbackHost := hostedContainerHost(server, url)
	healthzURL := urlWithPath(url, server.HealthzPath)
	if server.ContainerPath != "" {
		// Try making a standard POST call to this MCP server to see if it responds.
		url = fmt.Sprintf("%s/%s", strings.TrimSuffix(url, "/"), strings.TrimPrefix(server.ContainerPath, "/"))
	}

	if server.HealthzPath != "" {
		host, err := ensureHTTPGetOK(ctx, client, healthzURL, loopbackHost)
		if err != nil || host != "" || loopbackHost == "" {
			return host, err
		}
		// An image can check Host on its MCP endpoint alone, as the Python MCP SDK does, so choose the Host there.
		return mcpEndpointHost(ctx, client, url, loopbackHost, server)
	}

	// These must be non-nil errors because Go does weird things when you use %w with a nil error.
	lastErr := errors.New("MCP server did not respond to health check")
	// loopbackErr is the loopback Host's answer, once it was tried. It says what else is wrong, such as the path.
	var loopbackErr error
	recordAnswer := func(host string, answer error) {
		if host == "" {
			lastErr = answer
		} else {
			loopbackErr = answer
		}
	}
	hosts := []string{""}
	for attempt := 0; ; attempt++ {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("%w: last error was %w", ErrHealthCheckTimeout, hostAnswers(lastErr, loopbackHost, loopbackErr))
		case <-time.After(100 * time.Millisecond):
		}

		host := hosts[attempt%len(hosts)]
		req, err := newInitializeRequest(ctx, url, host, server)
		if err != nil {
			return "", err
		}

		status, body, err := sendInitialize(http.DefaultClient, req, server)
		if err != nil {
			continue
		}
		if status == http.StatusOK {
			return host, nil
		}

		// We know here that we have a non-200 response.
		recordAnswer(host, fmt.Errorf("unexpected status code [%d]: %s", status, strings.TrimSpace(string(body))))
		hosts = withLoopbackHost(hosts, host, status, loopbackHost)

		// Fallback to trying SSE.
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return "", fmt.Errorf("failed to create request: %w", err)
		}
		req.Host = host
		req.Header.Set("Accept", "text/event-stream")
		maps.Copy(req.Header, attribution.Configured(nil, server.PassthroughHeaderNames, server.PassthroughHeaderValues))

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			continue
		}

		hosts = withLoopbackHost(hosts, host, resp.StatusCode, loopbackHost)
		if resp.StatusCode == http.StatusOK {
			readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)

			// Start looking for an event with "endpoint".
			scanner := bufio.NewScanner(resp.Body)
		scannerLoop:
			for scanner.Scan() {
				select {
				case <-readCtx.Done():
					break scannerLoop
				default:
					if strings.Contains(scanner.Text(), "endpoint") {
						resp.Body.Close()
						cancel()
						return host, nil
					}
				}
			}
			if err := scanner.Err(); err != nil {
				recordAnswer(host, fmt.Errorf("failed reading SSE stream: %w", err))
			}
			resp.Body.Close()
			cancel()
		}
	}
}

func ensureHTTPGetOK(ctx context.Context, client *http.Client, url, loopbackHost string) (string, error) {
	var firstServiceUnavailable time.Time
	// These must be non-nil errors because Go does weird things when you use %w with a nil error.
	dialedErr := errors.New("MCP server did not respond to health check")
	// loopbackErr is the loopback Host's last answer, once it was tried. It says what else is wrong, such as the path.
	var loopbackErr error
	hosts := []string{""}
	for attempt := 0; ; attempt++ {
		host := hosts[attempt%len(hosts)]
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
		if err != nil {
			return "", fmt.Errorf("failed to create request: %w", err)
		}
		req.Host = host

		resp, err := client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			hosts = withLoopbackHost(hosts, host, resp.StatusCode, loopbackHost)
			var lastErr error
			switch resp.StatusCode {
			case http.StatusOK:
				return host, nil
			case http.StatusServiceUnavailable:
				lastErr = fmt.Errorf("service unavailable: %s", strings.TrimSpace(string(body)))

				// Older nanobot versions return 503 when tool listing permanently fails, but service mesh sidecars
				// (e.g. Istio's envoy) also return 503 during startup. To avoid confusing the two, we don't treat 503
				// as a permanent failure until we've seen consecutive 503 responses for this duration.
				// Current nanobot returns 500 instead, which is handled as an immediate failure below.
				if firstServiceUnavailable.IsZero() {
					firstServiceUnavailable = time.Now()
				} else if time.Since(firstServiceUnavailable) > serviceUnavailableGracePeriod {
					return "", fmt.Errorf("%w: %v", ErrHealthCheckFailed, lastErr)
				}

			case http.StatusInternalServerError:
				lastErr = fmt.Errorf("internal server error: %s", strings.TrimSpace(string(body)))

				// Nanobot returns 500 when tool listing permanently fails.
				return "", fmt.Errorf("%w: %v", ErrHealthCheckFailed, lastErr)
			default:
				lastErr = fmt.Errorf("unexpected status code %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))

				// A non-503 response (e.g. 425 TooEarly) means we're reaching the actual
				// nanobot process, not a proxy. Reset the grace period so that any subsequent
				// 503 gets a fresh window.
				firstServiceUnavailable = time.Time{}
			}
			if host == "" {
				dialedErr = lastErr
			} else {
				loopbackErr = lastErr
			}
		}

		select {
		case <-ctx.Done():
			return "", fmt.Errorf("%w: %v", ErrHealthCheckFailed, hostAnswers(dialedErr, loopbackHost, loopbackErr))
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func urlWithPath(urlStr, path string) string {
	u, err := url.Parse(urlStr)
	if err != nil {
		return urlStr
	}
	u.Path = path
	return u.String()
}

// ServerHookConfig returns hook mappings and the MCP server configurations used
// by the native hook runner. The target MCP server itself is intentionally
// absent: its traffic continues through the reverse proxy.
func ServerHookConfig(server ServerConfig) (Hooks, HookServerConfigs) {
	replacer := strings.NewReplacer("/", "-", ":", "-", "?", "-")
	hooks := hookDefinitions(server.Webhooks, replacer)
	servers := make(HookServerConfigs, len(server.Webhooks))
	for _, webhook := range server.Webhooks {
		if webhook.Guardrail != nil {
			// Guardrail filters run in-process and have no server.
			continue
		}
		servers[webhookServerName(webhook, replacer)] = ServerConfig{
			Runtime:              types.RuntimeRemote,
			URL:                  webhook.URL,
			UserID:               server.UserID,
			MCPServerName:        system.SystemMCPServerPrefix + webhook.Name,
			MCPServerDisplayName: webhook.DisplayName,
			SystemMCPServer:      true,
			Audiences:            []string{webhook.Audience},
		}
	}
	return hooks, servers
}

// MMMCPConfig converts a server configuration into mmmcp's runtime configuration.
func MMMCPConfig(server ServerConfig, env map[string][]byte) *mmmcpconfig.Config {
	serverName := server.MCPServerDisplayName
	if serverName == "" {
		serverName = server.MCPServerName
	}

	config := &mmmcpconfig.Config{
		Name:    serverName,
		Version: version.Get().String(),
	}

	passthroughHeaders := slices.Clone(server.PassthroughHeaderNames)
	if server.Runtime == types.RuntimeVMCP {
		config.ToolSearch = server.ToolSearch
		config.RequestScopedDiscovery = true

		// Component connections are authenticated by the gateway's composite OAuth
		// handler, not the frontend Authorization header: pooled sessions replay
		// the headers of the request that opened them long after it expires.
		// Attribution was derived before the loopback and travels independently
		// of Authorization. Each component gateway applies its own selections.
		for _, name := range types.ReservedObotHeaders() {
			passthroughHeaders = append(passthroughHeaders, string(name))
		}

		servers := make([]mmmcpconfig.Server, 0, len(server.Components))

		for _, component := range server.Components {
			tools := make([]mmmcpconfig.ToolOverride, 0, len(component.Tools))

			for _, tool := range component.Tools {
				tools = append(tools, mmmcpconfig.ToolOverride{
					Name:                tool.Name,
					OverrideName:        tool.OverrideName,
					Description:         tool.Description,
					OverrideDescription: tool.OverrideDescription,
					Enabled:             tool.Enabled,
				})
			}

			servers = append(servers, mmmcpconfig.Server{
				DiscoveryRevision:  server.ConfigHash,
				Name:               component.DisplayName,
				Prefix:             component.ToolPrefix,
				URL:                component.URL,
				PassthroughHeaders: passthroughHeaders,
				Tools:              tools,
				DisableTools:       component.DisableTools,
			})
		}

		config.Servers = servers

		return config
	}

	replacer := strings.NewReplacer("/", "-", ":", "-", "?", "-")
	completeEnv := make(map[string]string, len(env))

	for k, v := range env {
		completeEnv[k] = string(v)
	}

	if server.Runtime == types.RuntimeNPX {
		// npx audits the installed tree against the registry before it execs the server. The
		// result is only logged, nothing here can act on it, and the audit endpoint is
		// intermittently unresponsive.
		completeEnv["NPM_CONFIG_AUDIT"] = "false"
	}

	componentName := replacer.Replace(serverName)

	headers := make(map[string]string)
	for name, values := range attribution.Configured(server.Headers, nil, nil) {
		if values[0] != "" {
			headers[name] = values[0]
		}
	}

	config.Servers = []mmmcpconfig.Server{{
		Name:               componentName,
		URL:                server.URL,
		Headers:            headers,
		PassthroughHeaders: passthroughHeaders,
		Command:            server.Command,
		Args:               slices.Clone(server.Args),
		Env:                completeEnv,
		Timeout:            server.StartupTimeout,
	}}

	return config
}

func constructMCPServerMMMCPYAML(server ServerConfig, env map[string][]byte) ([]byte, error) {
	config := MMMCPConfig(server, env)
	fileConfig := mmmcpFileConfig{
		Name:    config.Name,
		Version: config.Version,
		Servers: make([]mmmcpFileServer, 0, len(config.Servers)),
	}
	for _, server := range config.Servers {
		args := make([]string, len(server.Args))
		for i, arg := range server.Args {
			args[i] = escapeMMMCPInterpolation(arg)
		}

		headers := make(map[string]string, len(server.Headers))
		for key, value := range server.Headers {
			headers[key] = escapeMMMCPInterpolation(value)
		}

		env := make(map[string]string, len(server.Env))
		for key, value := range server.Env {
			env[key] = escapeMMMCPInterpolation(value)
		}

		var timeout string
		if server.Timeout > 0 {
			timeout = server.Timeout.String()
		}

		fileConfig.Servers = append(fileConfig.Servers, mmmcpFileServer{
			Name:               server.Name,
			URL:                escapeMMMCPInterpolation(server.URL),
			Headers:            headers,
			PassthroughHeaders: server.PassthroughHeaders,
			Command:            escapeMMMCPInterpolation(server.Command),
			Args:               args,
			Env:                env,
			Timeout:            timeout,
		})
	}

	data, err := yaml.Marshal(fileConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal mmmcp.yaml: %w", err)
	}

	return data, nil
}

// mmmcp treats ${NAME} as an environment reference and $$ as a literal dollar.
// Values in ServerConfig are already resolved, so preserve them literally.
func escapeMMMCPInterpolation(value string) string {
	return strings.ReplaceAll(value, "$", "$$")
}

func hookDefinitions(webhooks []Webhook, replacer *strings.Replacer) Hooks {
	definitions := make(Hooks, 0, len(webhooks))
	for _, webhook := range webhooks {
		webhookName := webhookServerName(webhook, replacer)
		target := HookTarget{
			Target:           webhookName + "/" + webhook.ToolName,
			MutateDisallowed: !webhook.MutateAllowed,
			Name:             webhook.DisplayName,
		}
		if webhook.Guardrail != nil {
			// A guardrail filter's action, not allowedToMutate, decides whether it may
			// change messages: redaction is its mutation.
			target = HookTarget{
				Target:    webhookName,
				Name:      webhook.DisplayName,
				Guardrail: &GuardrailTarget{FilterName: webhook.Name, Config: *webhook.Guardrail.DeepCopy()},
			}
		}

		if len(webhook.Definitions) == 0 {
			definitions = append(definitions, HookMapping{
				Name:    "*",
				Targets: []HookTarget{target},
			})
			continue
		}

		for _, def := range webhook.Definitions {
			method := def.Method
			if method == "" {
				method = "*"
			}
			if len(def.Identifiers) == 0 {
				definitions = append(definitions, HookMapping{
					Name:    method,
					Targets: []HookTarget{target},
				})
			}
			for _, id := range def.Identifiers {
				var params map[string]string
				if id != "*" {
					params = map[string]string{"name": id}
				}
				definitions = append(definitions, HookMapping{
					Name:    method,
					Params:  params,
					Targets: []HookTarget{target},
				})
			}
		}
	}

	return definitions
}

func webhookServerName(webhook Webhook, replacer *strings.Replacer) string {
	name := replacer.Replace(webhook.Name)
	if name == "" {
		name = replacer.Replace(webhook.DisplayName)
	}
	return name
}

// DeploysNothing reports whether a runtime has no container or deployment that Obot manages.
func DeploysNothing(runtime types.Runtime) bool {
	switch runtime {
	case types.RuntimeRemote, types.RuntimeVMCP, types.RuntimeBuiltin:
		return true
	}
	return false
}
