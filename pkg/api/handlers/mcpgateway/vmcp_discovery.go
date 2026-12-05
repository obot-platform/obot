package mcpgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/obot-platform/mmmcp"
	"github.com/obot-platform/mmmcp/catalog"
	"github.com/obot-platform/mmmcp/component"
	mmmcpconfig "github.com/obot-platform/mmmcp/config"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/singleflight"
	"k8s.io/component-base/metrics/legacyregistry"
)

const (
	// vmcpDiscoveryDefaultTimeout is the per-component discovery deadline when
	// the component does not configure one. It matches mmmcp's default.
	vmcpDiscoveryDefaultTimeout = 30 * time.Second
	// vmcpDiscoveryRetryBackoff is the delay before one retry of a component
	// that failed for a reason a quick retry may fix. Timeouts are not retried.
	vmcpDiscoveryRetryBackoff = 100 * time.Millisecond
	// vmcpDiscoverySuccessTTL keeps a complete component availability view.
	vmcpDiscoverySuccessTTL = 30 * time.Second
	// vmcpDiscoveryFailureTTL retries a view with unavailable components sooner.
	vmcpDiscoveryFailureTTL = 5 * time.Second
)

var (
	vmcpDiscoveryCompilations = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "obot",
		Subsystem: "vmcp_discovery",
		Name:      "compilations_total",
		Help:      "Component availability compilations for vMCP discovery.",
	}, []string{"result"})
	vmcpDiscoveryCacheHits = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "obot",
		Subsystem: "vmcp_discovery",
		Name:      "cache_hits_total",
		Help:      "vMCP discovery requests served from a cached component availability view.",
	}, []string{"result"})
	vmcpDiscoveryComponentDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "obot",
		Subsystem: "vmcp_discovery",
		Name:      "component_duration_seconds",
		Help:      "Discovery duration of one vMCP component.",
		Buckets:   prometheus.DefBuckets,
	}, []string{"component", "result"})
	vmcpDiscoveryUnavailable = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "obot",
		Subsystem: "vmcp_discovery",
		Name:      "component_unavailable_total",
		Help:      "vMCP components omitted from a catalog because their discovery failed.",
	}, []string{"component"})
)

func init() {
	legacyregistry.RawMustRegister(
		vmcpDiscoveryCompilations,
		vmcpDiscoveryCacheHits,
		vmcpDiscoveryComponentDuration,
		vmcpDiscoveryUnavailable,
	)
}

// compositeServer is the subset of mmmcp's composite used by the gateway. The
// gateway wraps it to keep discovery resilient when one vMCP component fails.
type compositeServer interface {
	HTTPHandler() http.Handler
	ResolveToolCall(context.Context, *mmmcpconfig.Config, string, json.RawMessage) (catalog.ResolvedToolCall, bool, error)
	Refresh(context.Context) error
	RunStdio(context.Context) error
	NotifyToolsChanged(string)
	Close() error
}

// resilientComposite keeps a vMCP's healthy components discoverable when a
// sibling is slow or unavailable. mmmcp compiles a configuration atomically, so
// one component's failure otherwise discards every healthy component's catalog.
type resilientComposite struct {
	*mmmcp.Composite
	discovery *vmcpDiscovery
}

func (c *resilientComposite) HTTPHandler() http.Handler {
	inner := c.Composite.HTTPHandler()
	if c.discovery == nil {
		return inner
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg, ok := mmmcp.ConfigFromContext(r.Context())
		if !ok || cfg == nil || !cfg.RequestScopedDiscovery || r.Method != http.MethodPost {
			inner.ServeHTTP(w, r)
			return
		}

		method, ok := peekMCPMethod(r)
		if !ok {
			inner.ServeHTTP(w, r)
			return
		}
		family := vmcpDiscoveryFamily(method)

		filtered, unavailable := c.discovery.filter(r.Context(), cfg, r.Header, family)
		if len(unavailable) > 0 {
			slog.WarnContext(r.Context(), "vMCP discovery omitted unavailable components",
				"components", unavailable, "method", method)
			w.Header().Set("X-Obot-Unavailable-MCP-Components", joinComponentNames(unavailable))
		}

		inner.ServeHTTP(w, r.WithContext(mmmcp.ContextWithConfig(r.Context(), filtered)))
	})
}

// vmcpDiscoveryFamily matches mmmcp's request-scoped discovery: a feature
// family's requests discover only that family, and everything else discovers
// the complete component, as initialize does.
func vmcpDiscoveryFamily(method string) string {
	family, _, _ := strings.Cut(method, "/")
	switch family {
	case "tools", "prompts", "resources":
		return family
	default:
		return ""
	}
}

// peekMCPMethod returns the JSON-RPC method a request carries and restores its
// body for the composite. Notifications participate in discovery too.
func peekMCPMethod(r *http.Request) (string, bool) {
	if r.Method != http.MethodPost || r.Body == nil {
		return "", false
	}
	body, err := readMCPProxyRequest(r)
	if err != nil {
		return "", false
	}
	var message struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(body, &message) != nil || message.Method == "" {
		return "", false
	}
	return message.Method, true
}

type vmcpDiscovery struct {
	factory component.Discoverer
	flights singleflight.Group

	mu      sync.Mutex
	entries map[string]vmcpDiscoveryEntry
}

type vmcpDiscoveryEntry struct {
	available   map[string]bool
	unavailable []string
	expires     time.Time
	complete    bool
}

func newVMCPDiscovery(factory component.Discoverer) *vmcpDiscovery {
	return &vmcpDiscovery{factory: factory, entries: make(map[string]vmcpDiscoveryEntry)}
}

// filter returns cfg limited to components whose discovery succeeded, and the
// names of components that were omitted. If every component is unavailable the
// original configuration is returned so the composite reports the failure.
func (d *vmcpDiscovery) filter(ctx context.Context, cfg *mmmcpconfig.Config, headers http.Header, family string) (*mmmcpconfig.Config, []string) {
	if d == nil || len(cfg.Servers) == 0 {
		return cfg, nil
	}
	fingerprint, err := catalog.Fingerprint(cfg)
	if err != nil {
		return cfg, nil
	}
	key := fingerprint + "|" + family

	if entry, ok := d.cached(key); ok {
		vmcpDiscoveryCacheHits.WithLabelValues(entryLabel(entry)).Inc()
		return filterUnavailableComponents(cfg, entry)
	}

	value, _, _ := d.flights.Do(key, func() (any, error) {
		if entry, ok := d.cached(key); ok {
			return entry, nil
		}
		entry := d.discover(context.WithoutCancel(ctx), cfg, headers.Clone(), family)
		d.mu.Lock()
		if d.entries == nil {
			d.entries = make(map[string]vmcpDiscoveryEntry)
		}
		now := time.Now()
		for stale := range d.entries {
			if now.After(d.entries[stale].expires) {
				delete(d.entries, stale)
			}
		}
		d.entries[key] = entry
		d.mu.Unlock()
		return entry, nil
	})

	entry, ok := value.(vmcpDiscoveryEntry)
	if !ok {
		return cfg, nil
	}
	return filterUnavailableComponents(cfg, entry)
}

func (d *vmcpDiscovery) cached(key string) (vmcpDiscoveryEntry, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.entries[key]
	if !ok || time.Now().After(entry.expires) {
		return vmcpDiscoveryEntry{}, false
	}
	return entry, true
}

func (d *vmcpDiscovery) discover(ctx context.Context, cfg *mmmcpconfig.Config, headers http.Header, family string) vmcpDiscoveryEntry {
	available := make(map[string]bool, len(cfg.Servers))
	var unavailable []string
	var mu sync.Mutex

	var workers sync.WaitGroup
	for _, server := range cfg.Servers {
		workers.Go(func() {
			identity := vmcpComponentIdentity(server)
			result, _ := d.discoverComponent(ctx, server, headers, family)

			mu.Lock()
			defer mu.Unlock()
			if result == "unavailable" {
				unavailable = append(unavailable, server.Name)
				vmcpDiscoveryUnavailable.WithLabelValues(server.Name).Inc()
				return
			}
			available[identity] = true
		})
	}
	workers.Wait()

	complete := len(unavailable) == 0
	ttl := vmcpDiscoverySuccessTTL
	if !complete {
		ttl = vmcpDiscoveryFailureTTL
	}
	entry := vmcpDiscoveryEntry{
		available:   available,
		unavailable: unavailable,
		expires:     time.Now().Add(ttl),
		complete:    complete,
	}
	result := "success"
	if !complete {
		result = "partial"
		if len(available) == 0 {
			result = "failure"
		}
	}
	vmcpDiscoveryCompilations.WithLabelValues(result).Inc()
	return entry
}

func (d *vmcpDiscovery) discoverComponent(ctx context.Context, server mmmcpconfig.Server, headers http.Header, family string) (string, error) {
	timeout := server.Timeout
	if timeout <= 0 {
		timeout = vmcpDiscoveryDefaultTimeout
	}
	probe := server
	probe.DiscoveryMethod = family

	start := time.Now()
	result := "unavailable"
	defer func() {
		vmcpDiscoveryComponentDuration.WithLabelValues(server.Name, result).Observe(time.Since(start).Seconds())
	}()

	for attempt := 0; attempt < 2; attempt++ {
		probeCtx, cancel := context.WithTimeout(ctx, timeout)
		probeCtx = component.ContextWithRequestHeaders(probeCtx, headers)
		_, err := d.factory.Discover(probeCtx, probe)
		cancel()
		if err == nil {
			result = "available"
			return result, nil
		}
		if len(component.AuthorizationErrors(err)) > 0 {
			result = "authorization"
			return result, nil
		}
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || attempt == 1 {
			return result, err
		}
		select {
		case <-time.After(vmcpDiscoveryRetryBackoff):
		case <-ctx.Done():
			return result, ctx.Err()
		}
	}
	return result, nil
}

func filterUnavailableComponents(cfg *mmmcpconfig.Config, entry vmcpDiscoveryEntry) (*mmmcpconfig.Config, []string) {
	if entry.complete {
		return cfg, nil
	}
	servers := make([]mmmcpconfig.Server, 0, len(cfg.Servers))
	for _, server := range cfg.Servers {
		if entry.available[vmcpComponentIdentity(server)] {
			servers = append(servers, server)
		}
	}
	if len(servers) == 0 {
		return cfg, entry.unavailable
	}
	filtered := *cfg
	filtered.Servers = servers
	return &filtered, entry.unavailable
}

func vmcpComponentIdentity(server mmmcpconfig.Server) string {
	server.DiscoveryMethod = ""
	fingerprint, err := catalog.Fingerprint(&mmmcpconfig.Config{Servers: []mmmcpconfig.Server{server}})
	if err != nil {
		return fmt.Sprintf("%s|%s", server.Name, server.URL)
	}
	return fingerprint
}

func entryLabel(entry vmcpDiscoveryEntry) string {
	if entry.complete {
		return "success"
	}
	if len(entry.available) == 0 {
		return "failure"
	}
	return "partial"
}

func joinComponentNames(names []string) string {
	if len(names) == 0 {
		return ""
	}
	result := names[0]
	for _, name := range names[1:] {
		result += "," + name
	}
	return result
}
