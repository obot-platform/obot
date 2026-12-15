package mcp

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	neturl "net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/docker/go-connections/nat"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/api/types/filters"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"
	otypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/utils"
	"golang.org/x/sync/singleflight"
)

const (
	// initFilesDir is where runInitContainer places files before the init container starts.
	initFilesDir = "/init-files"
)

var (
	containerFileNameSanitizer = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
)

type dockerBackend struct {
	client                 *client.Client
	containerEnv           bool
	network                string
	httpListenPort         int
	hostBaseURLWithPort    string
	containerizedBaseImage string
	openAPIImage           string
	validationOptions      ValidationOptions
	authEnabled            bool
	deploymentCacheMu      sync.RWMutex
	deploymentCache        map[string]*dockerDeploymentCacheEntry
	ensureGroup            singleflight.Group
	fileSyncMu             sync.RWMutex
	syncedFilesHash        map[string]string
}

type dockerDeploymentCacheEntry struct {
	hash         string
	serverConfig ServerConfig
	containerIDs map[string]string
}

func newDockerBackend(ctx context.Context, authEnabled bool, exposedPort int, opts Options, validationOptions ValidationOptions) (backend, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("failed to create Docker client: %w", err)
	}

	containerEnv, network, host, err := detectDockerBackendNetwork(ctx, cli)
	if err != nil {
		return nil, err
	}

	d := &dockerBackend{
		client:         cli,
		containerEnv:   containerEnv,
		network:        network,
		httpListenPort: exposedPort,
		// JoinHostPort brackets an IPv6 address, which the local IP can be on an IPv6-only host.
		hostBaseURLWithPort:    "http://" + net.JoinHostPort(host, strconv.Itoa(exposedPort)),
		containerizedBaseImage: opts.MCPBaseImage,
		openAPIImage:           opts.MCPOpenAPIImage,
		validationOptions:      validationOptions,
		authEnabled:            authEnabled,
		deploymentCache:        map[string]*dockerDeploymentCacheEntry{},
		syncedFilesHash:        map[string]string{},
	}

	if err = d.cleanupDeprecatedContainers(ctx); err != nil {
		return nil, fmt.Errorf("failed to cleanup deprecated containers: %w", err)
	}
	d.startDeploymentCacheEventWatcher(ctx)
	return d, nil
}

func detectDockerBackendNetwork(ctx context.Context, cli *client.Client) (bool, string, string, error) {
	return dockerBackendNetworkConfig(
		func() (string, string, error) {
			return detectContainerCurrentNetworkIP(ctx, cli)
		},
		detectCurrentLocalIP,
	)
}

func dockerBackendNetworkConfig(detectContainer func() (string, string, error), detectLocal func() (string, error)) (bool, string, string, error) {
	const defaultNetwork = "bridge"

	if network, host, err := detectContainer(); err == nil && host != "" {
		return true, network, host, nil
	}

	host, err := detectLocal()
	if err != nil {
		return false, "", "", fmt.Errorf("failed to detect current IP: %w", err)
	}

	return false, defaultNetwork, host, nil
}

// detectContainerCurrentNetworkIP detects the Docker network and IP of the current container.
func detectContainerCurrentNetworkIP(ctx context.Context, cli *client.Client) (string, string, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return "", "", fmt.Errorf("failed to get hostname: %w", err)
	}

	// Try to inspect container using hostname as container ID
	inspect, err := cli.ContainerInspect(ctx, hostname)
	if err != nil {
		// Not running in a container or can't access Docker socket
		return "", "", fmt.Errorf("failed to inspect container: %w", err)
	}

	// Get the first network (most containers are on a single network)
	for networkName, networkSettings := range inspect.NetworkSettings.Networks {
		return networkName, networkSettings.IPAddress, nil
	}

	return "bridge", "", nil
}

// detectCurrentLocalIP detects the local IP.
func detectCurrentLocalIP() (string, error) {
	return localIP(func() (net.Conn, error) {
		// Use UDP dial to determine the source IP address that would be used to reach an
		// external IP. This is equivalent to `ip route get 1.1.1.1` on Linux. No actual
		// connection is made since UDP is connectionless.
		return net.Dial("udp", "1.1.1.1:80")
	}, upInterfaceAddrs), nil
}

// localIP returns the address Obot would reach the outside from, given a way to dial out and
// the addresses of the network interfaces that are up.
func localIP(dial func() (net.Conn, error), interfaceAddrs func() ([]net.Addr, error)) string {
	conn, err := dial()
	if err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			return addr.IP.String()
		}
	}
	// Without a default route (e.g. an air-gapped host whose traffic goes through a proxy),
	// fall back to the first non-loopback interface address.
	if ip := firstInterfaceIP(interfaceAddrs); ip != "" {
		return ip
	}
	// Without any network, as in a container started with --network none, only the loopback
	// address is left. Obot still starts; MCP servers it runs in Docker can't reach it then.
	slog.Warn("no network interface besides loopback; MCP servers run in Docker won't be able to reach Obot", "error", err)
	return "127.0.0.1"
}

// upInterfaceAddrs returns the addresses of the network interfaces that are up and aren't
// loopback interfaces.
func upInterfaceAddrs() ([]net.Addr, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var addrs []net.Addr
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		ifaceAddrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		addrs = append(addrs, ifaceAddrs...)
	}
	return addrs, nil
}

// firstInterfaceIP returns the first non-loopback IPv4 address interfaceAddrs returns, or
// the first such IPv6 address when there is no IPv4 one. Obot passes the addresses of the
// interfaces that are up.
func firstInterfaceIP(interfaceAddrs func() ([]net.Addr, error)) string {
	addrs, err := interfaceAddrs()
	if err != nil {
		return ""
	}
	var v6 string
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP.IsLoopback() || ipNet.IP.IsLinkLocalUnicast() || ipNet.IP.IsUnspecified() {
			continue
		}
		if ipNet.IP.To4() != nil {
			return ipNet.IP.String()
		}
		if v6 == "" {
			v6 = ipNet.IP.String()
		}
	}
	return v6
}

func (d *dockerBackend) remoteConfig(globalConfig RemoteMCPURLValidationConfig) (RemoteMCPURLValidationConfig, []string) {
	if d.containerEnv {
		// If Obot is running in a container, then Obot communicates with the MCP containers via the Docker network IPs.
		globalConfig.AllowPrivateIPMCP = true
	} else {
		// If Obot is not running in a container, then Obot communicates with the MCP containers via localhost.
		globalConfig.AllowLocalhostMCP = true
	}
	return globalConfig, []string{fmt.Sprintf("localhost:%d", d.httpListenPort), strings.TrimPrefix(d.hostBaseURLWithPort, "http://")}
}

func (d *dockerBackend) transformObotHostname(rawURL string) string {
	if d.hostBaseURLWithPort == "" || rawURL == "" {
		return rawURL
	}

	parsed, err := neturl.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return rawURL
	}

	base, err := neturl.Parse(d.hostBaseURLWithPort)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return rawURL
	}

	parsed.Scheme = base.Scheme
	parsed.Host = base.Host
	parsed.User = nil
	return parsed.String()
}

// cleanupDeprecatedContainers removes containers with old ID and no config hash label.
// This is a migration for simplifying the container names and updating existing containers
// when configuration changes instead of possibly orphaning them.
// Additionally, it removes old webhook containers that were created with the previous webhook implementation.
func (d *dockerBackend) cleanupDeprecatedContainers(ctx context.Context) error {
	containers, err := d.client.ContainerList(ctx, container.ListOptions{
		All: true,
	})
	if err != nil {
		return fmt.Errorf("failed to list containers for cleanup: %w", err)
	}

	for _, c := range containers {
		id := c.Labels["mcp.server.id"]
		if deploymentID, ok := c.Labels["mcp.deployment.id"]; !ok && id != "" {
			if err := d.removeObjectsForContainer(ctx, &c, id, true); err != nil {
				return fmt.Errorf("failed to remove container with old ID %s: %w", c.ID, err)
			}
		} else if strings.HasPrefix(id, deploymentID+"-mwv1") {
			// This is an old webhook container, remove it
			if err := d.removeObjectsForContainer(ctx, &c, id, true); err != nil {
				return fmt.Errorf("failed to remove old webhook container %s: %w", c.ID, err)
			}
		}
	}

	return nil
}

// deployServer will deploy the underlying container for the server.
// This is only to give users the opportunity to view logs and debug the server they are trying to deploy.
func (d *dockerBackend) deployServer(ctx context.Context, server ServerConfig) error {
	if DeploysNothing(server.Runtime) {
		return nil
	}

	configHash := serverID(server)
	// Check if container already exists
	existing, err := d.getContainer(ctx, server.MCPServerName)
	if err == nil && existing != nil {
		// Server is already deployed; nothing to do
		return nil
	}

	_, _, err = d.createAndStartContainer(ctx, server, server.MCPServerName, configHash, fileEnvKeysHash(server.Files))
	return err
}

func (d *dockerBackend) ensureServerDeployment(ctx context.Context, server ServerConfig) (ServerConfig, error) {
	for i, component := range server.Components {
		component.URL = d.transformObotHostname(component.URL)
		server.Components[i] = component
	}

	for i, webhook := range server.Webhooks {
		webhook.URL = d.transformObotHostname(webhook.URL)
		server.Webhooks[i] = webhook
	}

	if DeploysNothing(server.Runtime) {
		return server, nil
	}

	serverConfigHash := utils.Digest(server)
	if serverConfig, ok, err := d.cachedDeployment(ctx, server.MCPServerName, serverConfigHash); err != nil {
		return ServerConfig{}, err
	} else if ok {
		return serverConfig, nil
	}

	result, err, _ := d.ensureGroup.Do(server.MCPServerName+"/"+serverConfigHash, func() (any, error) {
		return d.ensureServerDeploymentSlow(ctx, server, serverConfigHash)
	})
	if err != nil {
		return ServerConfig{}, err
	}
	return result.(ServerConfig), nil
}

func (d *dockerBackend) ensureServerDeploymentSlow(ctx context.Context, server ServerConfig, serverConfigHash string) (ServerConfig, error) {
	if serverConfig, ok, err := d.cachedDeployment(ctx, server.MCPServerName, serverConfigHash); err != nil {
		return ServerConfig{}, err
	} else if ok {
		return serverConfig, nil
	}

	expectedContainers := make(map[string]string, 1)
	mcpServerName := server.MCPServerName

	server, err := d.ensureDeployment(ctx, server, mcpServerName, d.containerEnv)
	if err != nil {
		return ServerConfig{}, err
	}
	expectedContainers[server.MCPServerName] = server.Scope

	d.setDeploymentCache(mcpServerName, dockerDeploymentCacheEntry{
		hash:         serverConfigHash,
		serverConfig: server,
		containerIDs: expectedContainers,
	})
	return server, nil
}

func (d *dockerBackend) ensureDeployment(ctx context.Context, server ServerConfig, mcpServerName string, containerEnv bool) (ServerConfig, error) {
	if !d.authEnabled {
		server.Audiences = nil
	}

	configHash := serverID(server)
	desiredFileEnvKeysHash := fileEnvKeysHash(server.Files)

	// Check if container already exists
	existing, err := d.getContainer(ctx, server.MCPServerName)
	if err == nil && existing != nil {
		currentFileEnvKeysHash, hasFileEnvHash := existing.Labels["mcp.file.env.keys.hash"]
		if !hasFileEnvHash {
			currentFileEnvKeysHash = ""
		}

		desiredImage := d.deploymentImage(server)
		if existing.Labels["mcp.config.hash"] != configHash ||
			currentFileEnvKeysHash != desiredFileEnvKeysHash ||
			existing.NetworkSettings == nil ||
			existing.NetworkSettings.Networks[d.network] == nil ||
			desiredImage != "" && existing.Image != desiredImage {
			// Clear the state. The below logic will remove and recreate the container.
			existing.State = ""
		}

		// Container exists, check state
		switch existing.State {
		case container.StateCreated:
			// Container exists and is created, start it and wait for it to be ready.
			if err := validateDeployment(ctx, server, d.validationOptions); err != nil {
				return ServerConfig{}, err
			}
			if err := d.client.ContainerStart(ctx, existing.ID, container.StartOptions{}); err != nil {
				return ServerConfig{}, fmt.Errorf("failed to start container: %w", err)
			}

			if err := d.waitForContainer(ctx, existing.ID); err != nil {
				return ServerConfig{}, fmt.Errorf("failed to wait for container: %w", err)
			}

			existing, err = d.getContainer(ctx, server.MCPServerName)
			if err != nil {
				return ServerConfig{}, fmt.Errorf("failed to get running container: %w", err)
			}

			// The container is ready now, so fallthrough to the next case.
			fallthrough
		case container.StateRunning:
			if err := d.waitForContainer(ctx, existing.ID); err != nil {
				return ServerConfig{}, fmt.Errorf("container failed to become ready: %w", err)
			}

			if err := d.syncContainerFiles(ctx, server, existing); err != nil {
				return ServerConfig{}, fmt.Errorf("failed syncing container files: %w", err)
			}

			containerPort := defaultContainerPort
			if isHTTPContainerRuntime(server.Runtime) && server.ContainerPort != 0 {
				containerPort = server.ContainerPort
			}

			if server.HostHeader, err = d.ensureServerReady(ctx, existing, server, containerPort); err != nil {
				return ServerConfig{}, fmt.Errorf("server running, but readiness check failed: %w", err)
			}

			return d.buildServerConfig(server, existing, containerPort, containerEnv)
		default:
			// Container exists but not running, remove it and recreate
			if err := validateDeployment(ctx, server, d.validationOptions); err != nil {
				return ServerConfig{}, err
			}
			if err := d.client.ContainerRemove(ctx, existing.ID, container.RemoveOptions{Force: true}); cerrdefs.IsConflict(err) {
				// The container is already being removed, wait for it to finish
				statusCh, errCh := d.client.ContainerWait(ctx, existing.ID, container.WaitConditionRemoved)
				select {
				case err := <-errCh:
					// It's OK if the container is already gone.
					if err != nil && !cerrdefs.IsNotFound(err) {
						return ServerConfig{}, fmt.Errorf("error waiting for stopped container to be removed: %w", err)
					}
				case <-statusCh:
				}
			} else if err != nil {
				return ServerConfig{}, fmt.Errorf("failed to remove stopped container: %w", err)
			}
		}
	} else if err := validateDeployment(ctx, server, d.validationOptions); err != nil {
		return ServerConfig{}, err
	}

	// Create new container
	return d.createAndStartAndWaitForContainer(ctx, server, mcpServerName, configHash, desiredFileEnvKeysHash, containerEnv)
}

func (d *dockerBackend) deploymentImage(server ServerConfig) string {
	switch server.Runtime {
	case otypes.RuntimeUVX, otypes.RuntimeNPX:
		return d.containerizedBaseImage
	case otypes.RuntimeOpenAPI:
		return d.openAPIImage
	default:
		return ""
	}
}

func (d *dockerBackend) streamServerLogs(ctx context.Context, id string) (io.ReadCloser, error) {
	logs, err := d.client.ContainerLogs(ctx, id, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     true,
		Timestamps: true,
		Tail:       "100",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get container logs: %w", err)
	}

	return logs, nil
}

func (d *dockerBackend) getServerDetails(ctx context.Context, id string) (otypes.MCPServerDetails, error) {
	container, err := d.getContainer(ctx, id)
	if err != nil {
		return otypes.MCPServerDetails{}, fmt.Errorf("failed to get container: %w", err)
	}
	if container == nil {
		return otypes.MCPServerDetails{}, ErrServerNotRunning
	}

	// Get container events for the last 24 hours
	since := time.Now().Add(-24 * time.Hour).Format(time.RFC3339)
	eventFilters := filters.NewArgs()
	eventFilters.Add("container", container.ID)

	eventOptions := events.ListOptions{
		Since:   since,
		Filters: eventFilters,
	}

	eventMessages, errs := d.client.Events(ctx, eventOptions)
	var mcpEvents []otypes.MCPServerEvent

	// Collect events (but don't block if there are none)
	timeout := time.After(100 * time.Millisecond)
eventLoop:
	for {
		select {
		case event := <-eventMessages:
			mcpEvents = append(mcpEvents, otypes.MCPServerEvent{
				Time:         otypes.Time{Time: time.Unix(event.Time, 0)},
				Reason:       string(event.Action),
				Message:      fmt.Sprintf("Container %s: %s", event.Actor.Attributes["name"], string(event.Action)),
				EventType:    string(event.Type),
				Action:       string(event.Action),
				Count:        1,
				ResourceName: id,
				ResourceKind: "Container",
			})
		case err := <-errs:
			if err != nil && err != io.EOF {
				slog.Warn("Error getting container events", "error", err)
			}
			break eventLoop
		case <-timeout:
			break eventLoop
		}
	}

	inspect, err := d.client.ContainerInspect(ctx, container.ID)
	if err != nil {
		return otypes.MCPServerDetails{}, fmt.Errorf("failed to inspect container: %w", err)
	}

	var lastRestart time.Time
	if inspect.State != nil && inspect.State.StartedAt != "" {
		lastRestart, err = time.Parse(time.RFC3339, inspect.State.StartedAt)
		if err != nil {
			return otypes.MCPServerDetails{}, fmt.Errorf("failed to parse container start time: %w", err)
		}
	} else {
		// Fallback to creation time
		lastRestart = time.Unix(container.Created, 0)
	}

	var readyReplicas int32
	if container.State == "running" {
		readyReplicas = 1
	}

	return otypes.MCPServerDetails{
		DeploymentName: id,
		Namespace:      "docker",
		LastRestart:    otypes.Time{Time: lastRestart},
		ReadyReplicas:  readyReplicas,
		Replicas:       1,
		IsAvailable:    container.State == "running",
		Events:         mcpEvents,
	}, nil
}

func (d *dockerBackend) restartServer(ctx context.Context, server ServerConfig) error {
	id := server.MCPServerName
	if id == "" {
		return fmt.Errorf("server name is required")
	}

	d.deleteDeploymentCache(id)

	inspect, err := d.client.ContainerInspect(ctx, id)
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to inspect container %s: %w", id, err)
	}

	if inspect.Config == nil {
		return fmt.Errorf("container %s has no config", id)
	}

	applyServerConfigToContainerConfig(inspect.Config, server)

	if err := d.pullImage(ctx, inspect.Config.Image, false); err != nil {
		return fmt.Errorf("failed to pull image for container %s: %w", id, err)
	}

	if err := d.client.ContainerRemove(ctx, inspect.ID, container.RemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("failed to remove container %s: %w", id, err)
	}

	networkingConfig := &network.NetworkingConfig{}
	if inspect.NetworkSettings != nil && len(inspect.NetworkSettings.Networks) > 0 {
		networkingConfig.EndpointsConfig = make(map[string]*network.EndpointSettings, len(inspect.NetworkSettings.Networks))
		for networkName, endpointConfig := range inspect.NetworkSettings.Networks {
			networkingConfig.EndpointsConfig[networkName] = &network.EndpointSettings{
				Aliases:    endpointConfig.Aliases,
				IPAMConfig: endpointConfig.IPAMConfig,
				Links:      endpointConfig.Links,
			}
		}
	}

	containerName := strings.TrimPrefix(inspect.Name, "/")
	if containerName == "" {
		containerName = id
	}

	resp, err := d.client.ContainerCreate(ctx, inspect.Config, inspect.HostConfig, networkingConfig, nil, containerName)
	if err != nil {
		return fmt.Errorf("failed to recreate container %s: %w", id, err)
	}

	if err := d.client.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		return fmt.Errorf("failed to start recreated container %s: %w", id, err)
	}

	if err := d.waitForContainer(ctx, resp.ID); err != nil {
		return fmt.Errorf("recreated container %s failed to become ready: %w", id, err)
	}

	return nil
}

func applyServerConfigToContainerConfig(config *container.Config, server ServerConfig) {
	if config == nil || server.ContainerImage == "" {
		return
	}

	config.Image = server.ContainerImage
	if config.Labels == nil {
		config.Labels = map[string]string{}
	}

	config.Labels["mcp.config.hash"] = serverID(server)
	config.Labels["mcp.file.env.keys.hash"] = fileEnvKeysHash(server.Files)
}

func (d *dockerBackend) shutdownServer(ctx context.Context, id string, hardShutdown bool) error {
	d.deleteDeploymentCache(id)

	c, err := d.getContainer(ctx, id)
	if err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("failed to get container %s for shutdown: %w", id, err)
	}

	if err := d.removeObjectsForContainer(ctx, c, id, hardShutdown); err != nil {
		return fmt.Errorf("failed to remove objects for container %s: %w", id, err)
	}

	id, ok := strings.CutSuffix(id, "-shim")
	if !ok {
		id = id + "-shim"
	}

	c, err = d.getContainer(ctx, id)
	if err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("failed to check for legacy shim container %s for shutdown: %w", id, err)
	} else if err == nil {
		if err = d.removeObjectsForContainer(ctx, c, id, hardShutdown); err != nil {
			return fmt.Errorf("failed to remove objects for legacy shim container %s: %w", id, err)
		}
	}

	return nil
}

func (d *dockerBackend) removeObjectsForContainer(ctx context.Context, c *container.Summary, id string, includeVolumes bool) error {
	if includeVolumes {
		var volumeNames []string
		if c != nil {
			// Get container inspection to find volumes
			inspect, err := d.client.ContainerInspect(ctx, c.ID)
			if err == nil {
				// Clean up volumes associated with this container
				for _, mount := range inspect.Mounts {
					if mount.Type == "volume" {
						// Check if this is our volume based on labels
						volumeInspect, err := d.client.VolumeInspect(ctx, mount.Name)
						if err == nil {
							if serverID, exists := volumeInspect.Labels["mcp.server.id"]; exists && serverID == id {
								// This is our volume, remove it
								volumeNames = append(volumeNames, mount.Name)
							}
						}
					}
				}
			}
		} else {
			// We don't have the container, so try to find volumes by label
			volumes, err := d.client.VolumeList(ctx, volume.ListOptions{
				Filters: filters.NewArgs(filters.KeyValuePair{
					Key:   "label",
					Value: fmt.Sprintf("mcp.server.id=%s", id),
				}),
			})
			if err == nil {
				for _, v := range volumes.Volumes {
					volumeNames = append(volumeNames, v.Name)
				}
			}
		}

		defer func() {
			for _, volumeName := range volumeNames {
				if err := d.client.VolumeRemove(ctx, volumeName, true); err != nil && !cerrdefs.IsNotFound(err) {
					slog.Warn("Failed to remove volume", "volumeName", volumeName, "error", err)
				}
			}
		}()
	}

	// Stop and remove the container
	if err := d.client.ContainerStop(ctx, id, container.StopOptions{}); err != nil && !cerrdefs.IsNotFound(err) {
		// If container doesn't exist, that's fine
		return fmt.Errorf("failed to stop container %s: %w", id, err)
	}

	if err := d.client.ContainerRemove(ctx, id, container.RemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
		// If container doesn't exist, that's fine
		return fmt.Errorf("failed to remove container %s: %w", id, err)
	}

	return nil
}

func (d *dockerBackend) listToolPreviewServers(ctx context.Context) ([]toolPreviewServer, error) {
	// Unlabelled previews from earlier releases are only recognisable by name, so list every MCP server container.
	containers, err := d.client.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("label", "mcp.server.id")),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list tool preview containers: %w", err)
	}

	var servers []toolPreviewServer
	for _, c := range containers {
		name := c.Labels["mcp.server.id"]
		if name == "" || !isToolPreviewServer(name, c.Labels) {
			continue
		}
		servers = append(servers, toolPreviewServer{
			Name:    name,
			Created: time.Unix(c.Created, 0),
		})
	}
	return servers, nil
}

// Helper methods

func (d *dockerBackend) getContainer(ctx context.Context, name string) (*container.Summary, error) {
	containers, err := d.client.ContainerList(ctx, container.ListOptions{
		All: true,
		Filters: filters.NewArgs(filters.KeyValuePair{
			Key:   "name",
			Value: name,
		}),
	})
	if err != nil {
		return nil, err
	}

	for _, c := range containers {
		for _, containerName := range c.Names {
			if strings.TrimPrefix(containerName, "/") == name {
				return &c, nil
			}
		}
	}

	return nil, nil
}

func (d *dockerBackend) getDeploymentCache(mcpServerName string) *dockerDeploymentCacheEntry {
	d.deploymentCacheMu.RLock()
	defer d.deploymentCacheMu.RUnlock()

	return d.deploymentCache[mcpServerName]
}

func (d *dockerBackend) setDeploymentCache(mcpServerName string, entry dockerDeploymentCacheEntry) {
	entry.containerIDs = maps.Clone(entry.containerIDs)

	d.deploymentCacheMu.Lock()
	defer d.deploymentCacheMu.Unlock()

	d.deploymentCache[mcpServerName] = &entry
}

func (d *dockerBackend) deleteDeploymentCache(mcpServerName string) {
	d.deploymentCacheMu.Lock()
	defer d.deploymentCacheMu.Unlock()

	delete(d.deploymentCache, mcpServerName)
}

func (d *dockerBackend) clearDeploymentCache() {
	d.deploymentCacheMu.Lock()
	defer d.deploymentCacheMu.Unlock()

	clear(d.deploymentCache)
}

func (d *dockerBackend) startDeploymentCacheEventWatcher(ctx context.Context) {
	go func() {
		for {
			eventFilters := filters.NewArgs()
			eventFilters.Add("type", "container")
			eventFilters.Add("label", "mcp.deployment.id")

			eventMessages, errs := d.client.Events(ctx, events.ListOptions{Filters: eventFilters})

			var disconnected bool
			for !disconnected {
				select {
				case <-ctx.Done():
					return
				case eventMessage, ok := <-eventMessages:
					if !ok {
						disconnected = true
						break
					}
					d.handleDeploymentCacheDockerEvent(eventMessage)
				case err, ok := <-errs:
					if ok && err != nil && ctx.Err() == nil {
						slog.Warn("Docker MCP deployment cache event watcher disconnected", "error", err)
					}
					disconnected = true
				}
			}

			d.clearDeploymentCache()

			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
}

func (d *dockerBackend) handleDeploymentCacheDockerEvent(eventMessage events.Message) {
	action := string(eventMessage.Action)
	switch {
	case action == "die",
		action == "stop",
		action == "kill",
		action == "destroy",
		action == "oom",
		action == "pause",
		strings.HasPrefix(action, "health_status: unhealthy"):
	default:
		return
	}

	deploymentID := eventMessage.Actor.Attributes["mcp.deployment.id"]
	if deploymentID == "" {
		deploymentID = eventMessage.Actor.Attributes["mcp.server.id"]
		deploymentID = strings.TrimSuffix(deploymentID, "-shim")
	}
	if deploymentID == "" {
		return
	}

	d.deleteDeploymentCache(deploymentID)
}

func (d *dockerBackend) cachedDeployment(ctx context.Context, serverName, serverConfigHash string) (ServerConfig, bool, error) {
	cachedDeployment := d.getDeploymentCache(serverName)
	if cachedDeployment == nil || cachedDeployment.hash != serverConfigHash {
		return ServerConfig{}, false, nil
	}

	valid, err := d.deploymentCacheValid(ctx, cachedDeployment)
	if err != nil {
		return ServerConfig{}, false, err
	}
	if valid {
		return cachedDeployment.serverConfig, true, nil
	}

	d.deleteDeploymentCache(serverName)
	return ServerConfig{}, false, nil
}

func (d *dockerBackend) deploymentCacheValid(ctx context.Context, entry *dockerDeploymentCacheEntry) (bool, error) {
	if len(entry.containerIDs) == 0 {
		return false, nil
	}

	for name, expectedID := range entry.containerIDs {
		inspect, err := d.client.ContainerInspect(ctx, name)
		if err != nil {
			if cerrdefs.IsNotFound(err) {
				return false, nil
			}
			return false, fmt.Errorf("failed to verify cached container %s: %w", name, err)
		}
		if inspect.ID != expectedID || inspect.State == nil || !inspect.State.Running || inspect.State.Paused {
			return false, nil
		}
	}

	return true, nil
}

func (d *dockerBackend) getHostPort(container *container.Summary, containerPort int) (int, error) {
	for _, port := range container.Ports {
		if port.PrivatePort == uint16(containerPort) && port.PublicPort != 0 {
			return int(port.PublicPort), nil
		}
	}
	return 0, fmt.Errorf("no public port found for container port %d", containerPort)
}

func (d *dockerBackend) buildServerConfig(server ServerConfig, c *container.Summary, containerPort int, containerEnv bool) (ServerConfig, error) {
	var (
		host string
		port = containerPort
	)

	if containerEnv {
		if c == nil || c.NetworkSettings == nil {
			return ServerConfig{}, fmt.Errorf("container %s not found or has no network settings", c.ID)
		}

		n, ok := c.NetworkSettings.Networks[d.network]
		if !ok || n.IPAddress == "" {
			return ServerConfig{}, fmt.Errorf("container %s is not connected to %s network", c.ID, d.network)
		}

		host = n.IPAddress
	} else {
		host = "localhost"

		var err error
		port, err = d.getHostPort(c, containerPort)
		if err != nil {
			return ServerConfig{}, fmt.Errorf("failed to get host port: %w", err)
		}
	}

	url := fmt.Sprintf("http://%s:%d", host, port)
	if server.ContainerPath != "" {
		url = fmt.Sprintf("%s/%s", url, strings.TrimPrefix(server.ContainerPath, "/"))
	}

	return ServerConfig{
		URL:                     url,
		Internal:                true,
		HostHeader:              server.HostHeader,
		ContainerPort:           containerPort,
		MCPServerNamespace:      server.MCPServerNamespace,
		MCPServerName:           server.MCPServerName,
		MCPServerDisplayName:    server.MCPServerDisplayName,
		Scope:                   c.ID,
		UserID:                  server.UserID,
		OwnerUserID:             server.OwnerUserID,
		Runtime:                 otypes.RuntimeRemote,
		Audiences:               server.Audiences,
		AuditLogMetadata:        server.AuditLogMetadata,
		ContainerPath:           server.ContainerPath,
		PassthroughHeaderNames:  server.PassthroughHeaderNames,
		Headers:                 server.hostedConnectionHeaders(),
		InjectObotHeaders:       server.hostedConnectionObotHeaders(),
		PassthroughHeaderValues: server.PassthroughHeaderValues,
		StartupTimeout:          server.StartupTimeout,
		Webhooks:                server.Webhooks,
	}, nil
}

func (d *dockerBackend) createAndStartAndWaitForContainer(ctx context.Context, server ServerConfig, mcpServerName, configHash, fileEnvKeysHash string, containerEnv bool) (retConfig ServerConfig, retErr error) {
	containerID, containerPort, err := d.createAndStartContainer(ctx, server, mcpServerName, configHash, fileEnvKeysHash)
	if err != nil {
		return ServerConfig{}, err
	}

	// Wait for container to be running and healthy
	if err := d.waitForContainer(ctx, containerID); err != nil {
		return retConfig, fmt.Errorf("container failed to become ready: %w", err)
	}

	c, err := d.getContainer(ctx, server.MCPServerName)
	if err != nil {
		return retConfig, fmt.Errorf("failed to get container after starting: %w", err)
	}

	if server.HostHeader, err = d.ensureServerReady(ctx, c, server, containerPort); err != nil {
		return retConfig, fmt.Errorf("server readiness check failed: %w", err)
	}

	return d.buildServerConfig(server, c, containerPort, containerEnv)
}

func (d *dockerBackend) createAndStartContainer(ctx context.Context, server ServerConfig, mcpServerName, configHash, fileEnvKeysHash string) (string, int, error) {
	var (
		volumeMounts  []mount.Mount
		entrypoint    []string
		cmd           []string
		env           []string
		containerPort int
		image         string
	)

	// Prepare file volumes and environment variables
	fileVolumeName, fileEnvVars, err := d.prepareContainerFiles(ctx, server, mcpServerName)
	if err != nil {
		return "", 0, fmt.Errorf("failed to prepare container files: %w", err)
	}
	if fileVolumeName != "" {
		volumeMounts = append(volumeMounts, mount.Mount{
			Type:   mount.TypeVolume,
			Source: fileVolumeName,
			Target: "/files",
		})
	}

	if len(fileEnvVars) > 0 {
		if server.Command != "" {
			server.Command = expandEnvVars(server.Command, fileEnvVars, nil)
		}
		if server.ContainerImage != "" {
			server.ContainerImage = expandEnvVars(server.ContainerImage, fileEnvVars, nil)
		}

		if len(server.Args) > 0 {
			// Copy the args to a new slice, expanding environment variables as needed.
			// We need a copy here so we don't modify the original server.Args slice.
			args := make([]string, len(server.Args))
			for i, arg := range server.Args {
				args[i] = expandEnvVars(arg, fileEnvVars, nil)
			}

			server.Args = args
		}
	}

	// Configure based on runtime
	switch server.Runtime {
	case otypes.RuntimeUVX, otypes.RuntimeNPX:
		// Use the mmmcp base image to expose the command-based server over HTTP.
		image = d.containerizedBaseImage

		containerPort = defaultContainerPort

		mmmcpVolumeName, err := d.prepareMCPServerMMMCPConfig(ctx, server, fileEnvVars)
		if err != nil {
			return "", 0, fmt.Errorf("failed to prepare MCP server mmmcp config: %w", err)
		}

		volumeMounts = append(volumeMounts, mount.Mount{
			Type:   mount.TypeVolume,
			Source: mmmcpVolumeName,
			Target: "/config",
		})

		cmd = []string{"--listen", fmt.Sprintf(":%d", defaultContainerPort), "--config", "/config/mmmcp.yaml"}

	case otypes.RuntimeOpenAPI:
		server.ContainerImage = d.openAPIImage
		fallthrough
	case otypes.RuntimeContainerized:
		// Use specified container image or base image
		if server.ContainerImage == "" {
			return "", 0, fmt.Errorf("container image must be specified for containerized runtime")
		}

		image = server.ContainerImage
		containerPort = server.ContainerPort

		// Use server's command and args
		if server.Command != "" {
			entrypoint = []string{server.Command}
		}
		cmd = server.Args

		// Use server's environment variables plus file env vars
		metaEnvVar := make([]string, 0, len(server.Env)+len(fileEnvVars))
		for _, val := range server.Env {
			k, _, ok := strings.Cut(val, "=")
			if ok {
				metaEnvVar = append(metaEnvVar, k)
				env = append(env, val)
			}
		}
		for k, v := range fileEnvVars {
			env = append(env, fmt.Sprintf("%s=%s", k, v))
			metaEnvVar = append(metaEnvVar, k)
		}

		env = append(env, fmt.Sprintf("MMMCP_META_ENV=%s", strings.Join(metaEnvVar, ",")))
	default:
		return "", 0, fmt.Errorf("unsupported runtime: %s", server.Runtime)
	}

	// Prepare port binding
	containerPortStr := fmt.Sprintf("%d/tcp", containerPort)

	// Container config
	config := &container.Config{
		Image:        image,
		ExposedPorts: nat.PortSet{nat.Port(containerPortStr): struct{}{}},
		Env:          env,
		Entrypoint:   entrypoint,
		Cmd:          cmd,
		Labels: map[string]string{
			"mcp.server.displayName": server.MCPServerDisplayName,
			"mcp.deployment.id":      mcpServerName,
			"mcp.server.id":          server.MCPServerName,
			"mcp.user.id":            server.OwnerUserID,
			"mcp.config.hash":        configHash,
			"mcp.file.env.keys.hash": fileEnvKeysHash,
		},
	}
	if server.ToolPreview {
		config.Labels[ToolPreviewLabel] = "true"
	}

	// Host config with port bindings and volume mounts
	hostConfig := &container.HostConfig{
		PortBindings: map[nat.Port][]nat.PortBinding{nat.Port(containerPortStr): {{HostIP: "127.0.0.1"}}},
		Mounts:       volumeMounts,
		RestartPolicy: container.RestartPolicy{
			Name: "unless-stopped",
		},
	}

	if err := d.pullImage(ctx, image, false); err != nil {
		return "", 0, fmt.Errorf("failed to ensure image exists: %w", err)
	}

	// Configure network
	networkingConfig := &network.NetworkingConfig{}
	if d.network != "" {
		networkingConfig.EndpointsConfig = map[string]*network.EndpointSettings{
			d.network: {},
		}
	}

	var containerID string
	// There seems to be a race condition in the Docker API where creating the container fails with a conflict,
	// but getting the container with the name returns no results.
	// This hack addresses this by retrying 3 times, waiting a second each time.
	for range 3 {
		// Create container
		resp, err := d.client.ContainerCreate(ctx, config, hostConfig, networkingConfig, nil, server.MCPServerName)
		if err != nil {
			if !cerrdefs.IsConflict(err) && !cerrdefs.IsAlreadyExists(err) {
				return "", 0, fmt.Errorf("failed to create container: %w", err)
			}

			cont, getErr := d.getContainer(ctx, server.MCPServerName)
			if getErr != nil {
				return "", 0, fmt.Errorf("failed to create container: %w", err)
			}
			if cont == nil {
				time.Sleep(time.Second)
				continue
			}

			containerID = cont.ID
		} else {
			containerID = resp.ID
		}
		if containerID != "" {
			break
		}
	}
	if containerID == "" {
		return "", 0, fmt.Errorf("failed to create container")
	}

	// Start container
	if err := d.client.ContainerStart(ctx, containerID, container.StartOptions{}); err != nil {
		return "", 0, fmt.Errorf("failed to start container: %w", err)
	}

	return containerID, containerPort, nil
}

func (d *dockerBackend) waitForContainer(ctx context.Context, containerID string) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: timeout waiting for container to start: %w", ErrHealthCheckTimeout, err)
		}

		inspect, err := d.client.ContainerInspect(ctx, containerID)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return fmt.Errorf("%w: timeout waiting for container to start: %w", ErrHealthCheckTimeout, ctxErr)
			}
			return fmt.Errorf("failed to inspect container: %w", err)
		}

		shouldRetry, err := analyzeContainerState(inspect.State)
		if err != nil {
			return err
		}
		if !shouldRetry {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: timeout waiting for container to start: %w", ErrHealthCheckTimeout, ctx.Err())
		case <-ticker.C:
		}
	}
}

// analyzeContainerState determines whether Docker is still starting the container,
// or if it has reached either a running or terminal state. It mirrors the pod-state
// checks used by the Kubernetes backend before the MCP health endpoint is probed.
func analyzeContainerState(state *container.State) (bool, error) {
	if state == nil {
		return true, nil
	}

	if state.Running && !state.Paused {
		return false, nil
	}

	if state.Status == container.StateCreated || state.Status == "" {
		return true, nil
	}

	if state.Status == container.StateRestarting {
		if state.ExitCode == 0 {
			return true, nil
		}
		return false, fmt.Errorf("%w: container is restarting with exit code %d", ErrHealthCheckFailed, state.ExitCode)
	}

	var detail string
	if state.Error != "" {
		detail = ": " + state.Error
	}

	switch {
	case state.OOMKilled:
		return false, fmt.Errorf("%w: container was OOM-killed%s", ErrHealthCheckFailed, detail)
	case state.Dead:
		return false, fmt.Errorf("%w: container is dead%s", ErrHealthCheckFailed, detail)
	case state.Paused:
		return false, fmt.Errorf("%w: container is paused%s", ErrHealthCheckFailed, detail)
	default:
		return false, fmt.Errorf("%w: container is %s with exit code %d%s", ErrHealthCheckFailed, state.Status, state.ExitCode, detail)
	}
}

// ensureServerReady returns the Host the server answered readiness to, as the package-level ensureServerReady does.
func (d *dockerBackend) ensureServerReady(ctx context.Context, c *container.Summary, server ServerConfig, containerPort int) (string, error) {
	var (
		host       string
		hostHeader string
		err        error
		port       = containerPort
	)
	if d.containerEnv {
		if c == nil || c.NetworkSettings == nil {
			return "", fmt.Errorf("container %s not found or has no network settings", server.MCPServerName)
		}

		n, ok := c.NetworkSettings.Networks[d.network]
		if !ok || n.IPAddress == "" {
			return "", fmt.Errorf("container %s is not connected to %s network", server.MCPServerName, d.network)
		}

		host = n.IPAddress
	} else {
		port, err = d.getHostPort(c, containerPort)
		if err != nil {
			return "", fmt.Errorf("failed to get host port: %w", err)
		}

		host = "localhost"
	}

	if err = monitorContainerReadiness(ctx, time.Second,
		func(ctx context.Context) (container.InspectResponse, error) {
			return d.client.ContainerInspect(ctx, c.ID)
		},
		func(ctx context.Context) error {
			// hostHeader is read only after monitorContainerReadiness returns nil, which receives this result first.
			h, err := ensureServerReady(ctx, fmt.Sprintf("http://%s:%d", host, port), server)
			hostHeader = h
			return err
		},
	); err != nil {
		return "", fmt.Errorf("server readiness check failed: %w", err)
	}

	return hostHeader, nil
}

// monitorContainerReadiness keeps checking the Docker workload while the MCP
// health check is running. A container can briefly report running between
// restart attempts, so a single pre-health inspection is not sufficient.
func monitorContainerReadiness(
	ctx context.Context,
	pollInterval time.Duration,
	inspectContainer func(context.Context) (container.InspectResponse, error),
	checkHealth func(context.Context) error,
) error {
	healthCtx, cancelHealth := context.WithCancel(ctx)
	defer cancelHealth()

	healthResult := make(chan error, 1)
	go func() {
		healthResult <- checkHealth(healthCtx)
	}()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case err := <-healthResult:
			return err
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ErrHealthCheckTimeout, ctx.Err())
		case <-ticker.C:
			// Prefer a completed health check over a simultaneous container poll.
			select {
			case err := <-healthResult:
				return err
			default:
			}

			inspect, err := inspectContainer(ctx)
			if err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return fmt.Errorf("%w: %w", ErrHealthCheckTimeout, ctxErr)
				}
				return fmt.Errorf("failed to inspect container while waiting for server readiness: %w", err)
			}

			if inspect.ContainerJSONBase == nil {
				continue
			}

			if inspect.RestartCount > 3 {
				if inspect.State != nil && inspect.State.ExitCode != 0 {
					return fmt.Errorf("%w: container repeatedly crashed (exit code %d, %d restarts)",
						ErrHealthCheckFailed, inspect.State.ExitCode, inspect.RestartCount)
				}
				return fmt.Errorf("%w: container repeatedly crashed (%d restarts)", ErrHealthCheckFailed, inspect.RestartCount)
			}

			_, err = analyzeContainerState(inspect.State)
			if err != nil {
				return err
			}
		}
	}
}

// prepareContainerFiles creates a volume for server.Files and returns volume name and env vars
func (d *dockerBackend) prepareContainerFiles(ctx context.Context, server ServerConfig, mcpServerName string) (string, map[string]string, error) {
	if len(server.Files) == 0 {
		return "", nil, nil
	}

	volumeName, envVars, err := d.createVolumeWithFiles(ctx, server.Files, server.MCPServerName, mcpServerName)
	if err != nil {
		return "", nil, fmt.Errorf("failed to create volume with files: %w", err)
	}

	return volumeName, envVars, nil
}

func (d *dockerBackend) syncContainerFiles(ctx context.Context, server ServerConfig, c *container.Summary) error {
	if c == nil {
		return nil
	}

	desiredFilesHash := utils.Digest(server.Files)

	d.fileSyncMu.RLock()
	if d.syncedFilesHash[c.ID] == desiredFilesHash {
		d.fileSyncMu.RUnlock()
		return nil
	}
	d.fileSyncMu.RUnlock()

	if _, _, err := d.createVolumeWithFiles(ctx, server.Files, server.MCPServerName, c.Labels["mcp.deployment.id"]); err != nil {
		return fmt.Errorf("failed to sync file volume: %w", err)
	}

	d.fileSyncMu.Lock()
	d.syncedFilesHash[c.ID] = desiredFilesHash
	d.fileSyncMu.Unlock()

	return nil
}

// createVolumeWithFiles creates an anonymous volume and populates it with file data using an init container
func (d *dockerBackend) createVolumeWithFiles(ctx context.Context, files []File, containerName, mcpServerName string) (string, map[string]string, error) {
	if len(files) == 0 {
		return "", nil, nil
	}

	volumeName := containerName + "-files"
	fileContents, envVars := containerFiles(files, containerName)

	// Create anonymous volume
	_, err := d.client.VolumeCreate(ctx, volume.CreateOptions{
		Labels: map[string]string{
			"mcp.server.id":     containerName,
			"mcp.deployment.id": mcpServerName,
			"mcp.purpose":       "files",
		},
		Name: volumeName,
	})
	if err != nil && !cerrdefs.IsAlreadyExists(err) {
		return "", nil, fmt.Errorf("failed to create volume: %w", err)
	}

	if err := d.populateFilesVolume(ctx, volumeName, containerName, fileContents); err != nil {
		return "", nil, fmt.Errorf("failed to populate files volume: %w", err)
	}

	return volumeName, envVars, nil
}

// runInitContainer pulls the configured MCP base image (if not present), runs a one-shot sh -c container
// with the given script and mounts, waits for it to exit, and returns any error. When files is
// not nil, initFilesDir is created in the container with those files before it starts, so their
// contents never pass through the script or the container's arguments.
func (d *dockerBackend) runInitContainer(ctx context.Context, namePrefix, script string, files map[string]string, mounts []mount.Mount) error {
	initImage := d.containerizedBaseImage
	if err := d.pullImage(ctx, initImage, true); err != nil {
		return fmt.Errorf("failed to ensure init image exists: %w", err)
	}

	networkingConfig := &network.NetworkingConfig{}
	if d.network != "" {
		networkingConfig.EndpointsConfig = map[string]*network.EndpointSettings{
			d.network: {},
		}
	}

	resp, err := d.client.ContainerCreate(ctx,
		&container.Config{
			Image:      initImage,
			User:       "0", // Setup must write to volumes even when the base image defaults to a non-root user.
			Entrypoint: []string{"sh", "-c"},
			Cmd:        []string{script},
		},
		&container.HostConfig{
			Mounts:     mounts,
			AutoRemove: true,
		},
		networkingConfig, nil,
		fmt.Sprintf("%s-%s", namePrefix, strings.ToLower(rand.Text())))
	if err != nil {
		return fmt.Errorf("failed to create init container: %w", err)
	}

	if files != nil {
		archive, err := initFilesArchive(files)
		if err != nil {
			return errors.Join(err, d.removeInitContainer(ctx, resp.ID))
		}
		if err := d.client.CopyToContainer(ctx, resp.ID, "/", archive, container.CopyToContainerOptions{}); err != nil {
			return errors.Join(fmt.Errorf("failed to copy files to init container: %w", err), d.removeInitContainer(ctx, resp.ID))
		}
	}

	if err := d.client.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		return errors.Join(fmt.Errorf("failed to start init container: %w", err), d.removeInitContainer(ctx, resp.ID))
	}

	statusCh, errCh := d.client.ContainerWait(ctx, resp.ID, container.WaitConditionNotRunning)
	select {
	case err := <-errCh:
		if err != nil && !cerrdefs.IsNotFound(err) {
			return fmt.Errorf("error waiting for init container: %w", err)
		}
	case status := <-statusCh:
		if status.StatusCode != 0 {
			return fmt.Errorf("init container %s failed with exit code %d", namePrefix, status.StatusCode)
		}
	}

	return nil
}

func containerFiles(files []File, containerName string) (map[string]string, map[string]string) {
	fileContents := make(map[string]string, len(files))
	envVars := make(map[string]string, len(files))
	usedFileNames := map[string]int{}

	for i, file := range files {
		baseName := file.EnvKey
		if baseName == "" {
			baseName = fmt.Sprintf("file-%d", i)
		}

		baseName = containerFileNameSanitizer.ReplaceAllString(baseName, "-")
		baseName = strings.Trim(baseName, "-.")
		if baseName == "" {
			baseName = fmt.Sprintf("file-%d", i)
		}

		filename := fmt.Sprintf("%s-%s", containerName, baseName)
		if n := usedFileNames[filename]; n > 0 {
			filename = fmt.Sprintf("%s-%d", filename, n+1)
		}
		usedFileNames[filename]++

		fileContents[filename] = file.Data
		if file.EnvKey != "" {
			envVars[file.EnvKey] = path.Join("/files", filename)
		}
	}

	return fileContents, envVars
}

func fileEnvKeysHash(files []File) string {
	keys := make([]string, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	for _, file := range files {
		if file.EnvKey == "" {
			continue
		}
		if _, ok := seen[file.EnvKey]; ok {
			continue
		}
		seen[file.EnvKey] = struct{}{}
		keys = append(keys, file.EnvKey)
	}
	sort.Strings(keys)
	return utils.Digest(keys)
}

func (d *dockerBackend) populateFilesVolume(ctx context.Context, volumeName, containerName string, fileContents map[string]string) error {
	if fileContents == nil {
		// A non-nil map makes runInitContainer create initFilesDir, which the script copies from.
		fileContents = map[string]string{}
	}
	script := "set -e\nrm -f /files/*\ncp -a " + initFilesDir + "/. /files/\n"
	return d.runInitContainer(ctx, containerName+"-init", script, fileContents, []mount.Mount{{
		Type:   mount.TypeVolume,
		Source: volumeName,
		Target: "/files",
	}})
}

// initFilesArchive returns a tar archive that places each file, followed by a newline, under
// initFilesDir when extracted at the container root.
func initFilesArchive(files map[string]string) (io.Reader, error) {
	names := slices.Sorted(maps.Keys(files))
	now := time.Now()

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeDir,
		Name:     strings.TrimPrefix(initFilesDir, "/") + "/",
		Mode:     0o755,
		ModTime:  now,
	}); err != nil {
		return nil, fmt.Errorf("failed to write init files archive: %w", err)
	}
	for _, name := range names {
		if name == "" || strings.Contains(name, "/") || name == "." || name == ".." {
			return nil, fmt.Errorf("invalid init file name %q", name)
		}
		// Files have always ended with a newline, so keep that for anything that depends on it.
		content := files[name] + "\n"
		if err := tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     path.Join(strings.TrimPrefix(initFilesDir, "/"), name),
			Mode:     0o644,
			Size:     int64(len(content)),
			ModTime:  now,
		}); err != nil {
			return nil, fmt.Errorf("failed to write init files archive: %w", err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			return nil, fmt.Errorf("failed to write init files archive: %w", err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("failed to write init files archive: %w", err)
	}
	return &buf, nil
}

// removeInitContainer removes an init container that was never started, so AutoRemove does not
// apply. It runs even when ctx is already canceled, since that is often why the start was skipped.
func (d *dockerBackend) removeInitContainer(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	if err := d.client.ContainerRemove(ctx, id, container.RemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("failed to remove init container: %w", err)
	}
	return nil
}

func (d *dockerBackend) pullImage(ctx context.Context, imageName string, ifNotExists bool) error {
	if ifNotExists {
		// Check if image exists locally
		_, err := d.client.ImageInspect(ctx, imageName)
		if err == nil {
			// Image exists locally
			return nil
		}
	}

	reader, err := d.client.ImagePull(ctx, imageName, image.PullOptions{})
	if err != nil {
		if cerrdefs.IsUnauthorized(err) || cerrdefs.IsPermissionDenied(err) || cerrdefs.IsNotFound(err) || cerrdefs.IsInternal(err) && strings.HasSuffix(err.Error(), "unauthorized") {
			// Check if image exists locally
			_, err := d.client.ImageInspect(ctx, imageName)
			if err == nil {
				// Image exists locally
				return nil
			}
		}
		return fmt.Errorf("failed to pull image %s: %w", imageName, err)
	}
	defer reader.Close()

	// Read the pull response to completion (required for the pull to actually happen)
	if _, err := io.ReadAll(reader); err != nil {
		return fmt.Errorf("failed to read image pull response: %w", err)
	}

	return nil
}

// prepareMCPServerMMMCPConfig creates a volume containing the mmmcp.yaml that configures
// how mmmcp proxies to the underlying MCP server (used for UVX and NPX runtimes).
func (d *dockerBackend) prepareMCPServerMMMCPConfig(ctx context.Context, server ServerConfig, envVars map[string]string) (string, error) {
	// Create all environment variables map
	allEnvVars := make(map[string][]byte, len(server.Env)+len(envVars))

	// Add server environment variables
	for _, env := range server.Env {
		if k, v, ok := strings.Cut(env, "="); ok {
			allEnvVars[k] = []byte(v)
		}
	}
	for k, v := range envVars {
		allEnvVars[k] = []byte(v)
	}

	mmmcpYAML, err := constructMCPServerMMMCPYAML(server, allEnvVars)
	if err != nil {
		return "", fmt.Errorf("failed to construct mmmcp YAML: %w", err)
	}

	volumeName := server.MCPServerName + "-mcp-server-mmmcp-config"
	_, err = d.client.VolumeCreate(ctx, volume.CreateOptions{
		Labels: map[string]string{
			"mcp.server.id": server.MCPServerName,
			"mcp.purpose":   "mcp-server-mmmcp-config",
		},
		Name: volumeName,
	})
	if err != nil && !cerrdefs.IsAlreadyExists(err) {
		return "", fmt.Errorf("failed to create MCP server mmmcp config volume: %w", err)
	}

	script := "set -e\ncp " + initFilesDir + "/mmmcp.yaml /config/mmmcp.yaml\n"
	if err = d.runInitContainer(ctx, server.MCPServerName+"-mmmcp-init", script, map[string]string{"mmmcp.yaml": string(mmmcpYAML)}, []mount.Mount{
		{
			Type:   mount.TypeVolume,
			Source: volumeName,
			Target: "/config",
		},
	}); err != nil {
		return "", err
	}

	return volumeName, nil
}
