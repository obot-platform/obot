package vmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/require"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	probeFixedURL = "https://fixed.example.com/mcp"
	// probeConfiguredURL is the URL the vMCP fixes for the hostname-constrained component.
	probeConfiguredURL = "https://tenant.example.com/seven?token=secret"
	// probeUsersOnlyURL is the URL of a remote component that only the profile for every user grants.
	probeUsersOnlyURL = "https://users.example.com/mcp"
	probeSeven        = "vp1seven"
	probeEight        = "vp1eight"
	probeUsers        = "vp1users"
)

// fakeProber answers probes from a result per URL, and resolves the URL that the vMCP fixes for a component whose URL
// comes from configuration.
type fakeProber struct {
	lock sync.Mutex
	// results are what a probe of each URL finds; a URL without one fails.
	results map[string]bool
	// failing are URLs whose probe fails.
	failing map[string]bool
	// urls are the URLs the vMCP fixes, by component ID.
	urls   map[string]string
	probed []string
	// resolved counts the components whose URL was resolved from the vMCP's configuration.
	resolved int
}

type probeResponse struct {
	delay time.Duration
}

// probeHarness runs ProbeComponentOAuth on a vMCP in storage at a time the test sets.
type probeHarness struct {
	t       *testing.T
	client  kclient.WithWatch
	key     kclient.ObjectKey
	prober  *fakeProber
	handler *Handler
	now     time.Time
}

func (f *fakeProber) ProbeOAuthRequirement(_ context.Context, url, _ string) (bool, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	f.probed = append(f.probed, url)
	required, ok := f.results[url]
	if !ok || f.failing[url] {
		return false, errors.New("Post \"" + url + "\": timed out")
	}
	return required, nil
}

func (f *fakeProber) ComponentTarget(_ context.Context, _ v1.VMCP, component types.VMCPComponent) (vmcpconfig.ComponentTarget, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	f.resolved++
	if url := f.urls[component.ID]; url != "" {
		return vmcpconfig.ComponentTarget{URL: url}, nil
	}
	return vmcpconfig.ComponentTarget{Missing: []string{"__url"}}, nil
}

// takeProbed returns the URLs probed since it was last called.
func (f *fakeProber) takeProbed() []string {
	f.lock.Lock()
	defer f.lock.Unlock()
	probed := f.probed
	f.probed = nil
	slices.Sort(probed)
	return probed
}

func (*probeResponse) Attributes() map[string]any {
	return map[string]any{}
}

func (r *probeResponse) RetryAfter(delay time.Duration) {
	if r.delay == 0 || delay < r.delay {
		r.delay = delay
	}
}

func probeRemote(id, fixedURL, hostname string) types.VMCPComponent {
	return types.VMCPComponent{ID: id, Name: id, MCPServerCatalogEntryID: id + "-entry", CatalogEntry: types.MCPServerCatalogEntrySnapshot{Manifest: types.MCPServerCatalogEntryManifest{
		Runtime:      types.RuntimeRemote,
		RemoteConfig: &types.RemoteCatalogConfig{FixedURL: fixedURL, Hostname: hostname},
	}}}
}

// probeTestVMCP returns a shared vMCP with a remote component whose definition fixes its URL, one whose URL the vMCP
// fixes, and components that are not probed: a remote whose URL nothing fixes, a remote that takes a header, one with
// static OAuth, a server that is not remote, and a remote that no agent-capable profile grants. Agents 7 and 8 have a
// profile each, and every user a third, which names no agent and alone grants the last remote.
func probeTestVMCP() *v1.VMCP {
	header := probeRemote("header", "https://header.example.com/mcp", "")
	header.CatalogEntry.Manifest.Config = []types.MCPConfig{{Key: "X-API-Key", Usage: types.Header}}
	static := probeRemote("static", "https://static.example.com/mcp", "")
	static.CatalogEntry.Manifest.RemoteConfig.StaticOAuthRequired = true
	agentComponents := map[string]types.VMCPComponentSet{"fixed": {}, "configured": {}, "unfixed": {}, "header": {}, "static": {}, "local": {}}
	return &v1.VMCP{Name: "vmcp1probe", Namespace: "default", Spec: v1.VMCPSpec{
		Manifest: types.VMCPManifest{
			Components: []types.VMCPComponent{
				probeRemote("fixed", probeFixedURL, ""),
				probeRemote("configured", "", "tenant.example.com"),
				probeRemote("unfixed", "", "tenant.example.com"),
				header,
				static,
				{ID: "local", Name: "local"},
				probeRemote("users-only", probeUsersOnlyURL, ""),
			},
			Profiles: []types.VMCPProfile{
				{ID: probeSeven, Name: "seven", Subjects: []types.Subject{{Type: types.SubjectTypeAgent, ID: "7"}}, Permissions: types.VMCPProfilePermissions{AllowedComponents: agentComponents}},
				{ID: probeEight, Name: "eight", Subjects: []types.Subject{{Type: types.SubjectTypeAgent, ID: "8"}}, Permissions: types.VMCPProfilePermissions{AllowedComponents: agentComponents}},
				{ID: probeUsers, Name: "users", Subjects: []types.Subject{{Type: types.SubjectTypeSelector, ID: types.SubjectWildcardID}}, Permissions: types.VMCPProfilePermissions{AllowAllComponents: true}},
			},
		},
		ComponentStaticConfigurationHashes: map[string]string{"configured": "fixed-url"},
	}}
}

func newProbeHarness(t *testing.T, vmcp *v1.VMCP) *probeHarness {
	t.Helper()
	h := &probeHarness{
		t:      t,
		client: fake.NewClientBuilder().WithScheme(scheme.Scheme).WithStatusSubresource(&v1.VMCP{}).WithObjects(vmcp).Build(),
		key:    kclient.ObjectKeyFromObject(vmcp),
		prober: &fakeProber{
			results: map[string]bool{probeFixedURL: true, probeUsersOnlyURL: false},
			failing: map[string]bool{},
			urls:    map[string]string{"configured": probeConfiguredURL},
		},
		now: time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC),
	}
	h.handler = &Handler{now: func() time.Time { return h.now }, componentOAuth: h.prober}
	return h
}

func (h *probeHarness) stored() *v1.VMCP {
	h.t.Helper()
	current := &v1.VMCP{}
	require.NoError(h.t, h.client.Get(h.t.Context(), h.key, current))
	return current
}

// run runs the handler and returns the URLs it probed, the delay it asked to be run again after, and the vMCP stored
// after it.
func (h *probeHarness) run() ([]string, time.Duration, *v1.VMCP) {
	h.t.Helper()
	response := &probeResponse{}
	require.NoError(h.t, h.handler.ProbeComponentOAuth(router.Request{Ctx: h.t.Context(), Client: h.client, Object: h.stored()}, response))
	return h.prober.takeProbed(), response.delay, h.stored()
}

func (h *probeHarness) update(change func(*v1.VMCP)) {
	h.t.Helper()
	current := h.stored()
	change(current)
	require.NoError(h.t, h.client.Update(h.t.Context(), current))
}

// targetHash returns the target hash of vmcp's component with componentID.
func targetHash(t *testing.T, vmcp *v1.VMCP, componentID string) string {
	t.Helper()
	components := vmcpconfig.ComponentsForInstance(*vmcp, v1.VMCPInstance{})
	index := slices.IndexFunc(components, func(component types.VMCPComponent) bool { return component.ID == componentID })
	require.GreaterOrEqual(t, index, 0)
	return vmcpconfig.ComponentOAuthTargetHash(*vmcp, components[index])
}

// TestProbeComponentOAuthProbesEveryRemoteComponent checks which components are probed: every remote component of the
// shared vMCP, whichever profiles grant it, to agents or only to users, at the URL its definition or the vMCP fixes,
// and none whose URL nothing fixes, that takes headers, requires static OAuth, or is not remote. Each result is
// recorded once per component, for its target, and the status never holds a URL.
func TestProbeComponentOAuthProbesEveryRemoteComponent(t *testing.T) {
	h := newProbeHarness(t, probeTestVMCP())
	probed, delay, stored := h.run()
	require.Equal(t, []string{probeFixedURL, probeConfiguredURL, probeUsersOnlyURL}, probed)
	require.Equal(t, []string{"configured", "fixed", "users-only"}, slices.Sorted(maps.Keys(stored.Status.ComponentOAuth)))
	for componentID, record := range stored.Status.ComponentOAuth {
		require.Equal(t, targetHash(t, stored, componentID), record.TargetHash)
	}
	require.Equal(t, v1.VMCPComponentOAuthNotRequired, stored.Status.ComponentOAuth["users-only"].Required)
	require.Equal(t, v1.VMCPComponentOAuthRequired, stored.Status.ComponentOAuth["fixed"].Required)
	failed := stored.Status.ComponentOAuth["configured"]
	require.Equal(t, v1.VMCPComponentOAuthUnknown, failed.Required)
	require.Equal(t, 1, failed.Failures)
	require.Equal(t, h.now, failed.CheckedAt.UTC())
	// The failed probe is retried first.
	require.Equal(t, componentOAuthRetryBase, delay)

	encoded, err := json.Marshal(stored.Status)
	require.NoError(t, err)
	for _, url := range []string{probeFixedURL, probeConfiguredURL, probeUsersOnlyURL, "tenant.example.com", "secret"} {
		require.NotContains(t, string(encoded), url)
	}

	// Nothing is due, so nothing is probed or saved again. Only the URL of the component whose URL nothing fixes, which
	// has no record to wait on, is resolved again: the others' wait for their next probe.
	resourceVersion := stored.ResourceVersion
	h.now = h.now.Add(30 * time.Second)
	h.prober.resolved = 0
	probed, delay, stored = h.run()
	require.Empty(t, probed)
	require.Equal(t, 1, h.prober.resolved)
	require.Equal(t, 30*time.Second, delay)
	require.Equal(t, resourceVersion, stored.ResourceVersion)
}

// TestProbeComponentOAuthSchedule checks when components are probed again: a failed probe after a wait that doubles
// with each failure in a row, up to componentOAuthRetryMax, and a successful one componentOAuthRecheckInterval later.
// A failure after a success keeps what the success found; a first failure is unknown.
func TestProbeComponentOAuthSchedule(t *testing.T) {
	h := newProbeHarness(t, probeTestVMCP())
	h.run()

	// The failing component is probed again after 1, 2, 4 and 8 minutes, each wait doubling.
	waits := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute}
	for i, wait := range waits[:len(waits)-1] {
		h.now = h.now.Add(wait)
		probed, delay, stored := h.run()
		require.Equal(t, []string{probeConfiguredURL}, probed, "retry %d", i+1)
		require.Equal(t, waits[i+1], delay, "retry %d", i+1)
		record := stored.Status.ComponentOAuth["configured"]
		require.Equal(t, i+2, record.Failures)
		require.Equal(t, v1.VMCPComponentOAuthUnknown, record.Required)
	}
	require.Equal(t, componentOAuthRetryMax, nextComponentOAuthProbe(v1.VMCPComponentOAuth{Failures: 30}).Sub(time.Time{}))

	// It succeeds: the next probe of every component is the daily recheck.
	h.prober.results[probeConfiguredURL] = true
	h.now = h.now.Add(8 * time.Minute)
	probed, delay, stored := h.run()
	require.Equal(t, []string{probeConfiguredURL}, probed)
	record := stored.Status.ComponentOAuth["configured"]
	require.Equal(t, v1.VMCPComponentOAuthRequired, record.Required)
	require.Zero(t, record.Failures)
	// The vMCP is run again for the first component whose daily recheck comes due.
	earliest := time.Duration(0)
	for _, record := range stored.Status.ComponentOAuth {
		if until := nextComponentOAuthProbe(record).Sub(h.now); earliest == 0 || until < earliest {
			earliest = until
		}
	}
	require.Equal(t, earliest, delay)

	// The daily recheck, give or take a tenth, probes every component again. A failure keeps what the last success
	// found.
	h.prober.failing[probeConfiguredURL] = true
	h.now = h.now.Add(componentOAuthRecheckInterval + componentOAuthRecheckInterval/10)
	probed, delay, stored = h.run()
	require.Equal(t, []string{probeFixedURL, probeConfiguredURL, probeUsersOnlyURL}, probed)
	record = stored.Status.ComponentOAuth["configured"]
	require.Equal(t, v1.VMCPComponentOAuthRequired, record.Required)
	require.Equal(t, 1, record.Failures)
	require.Equal(t, componentOAuthRetryBase, delay)
	require.Equal(t, v1.VMCPComponentOAuthRequired, stored.Status.ComponentOAuth["fixed"].Required)
}

// TestProbeComponentOAuthReprobesChanges checks that a change to what a component's preconfigured OAuth is bound to is
// probed at once: a component whose definition changes, and one whose URL the vMCP now fixes to another value; and that
// results are dropped for components the vMCP no longer has, and for a vMCP that becomes personal. Which components are
// probed at all, whatever the profiles, is TestEveryRemoteComponentCanBePreconfigured's (pkg/vmcp).
func TestProbeComponentOAuthReprobesChanges(t *testing.T) {
	h := newProbeHarness(t, probeTestVMCP())
	h.run()

	// The vMCP now fixes another URL for the component.
	const changedURL = "https://tenant.example.com/changed"
	h.prober.urls["configured"] = changedURL
	h.prober.results[changedURL] = true
	h.update(func(vmcp *v1.VMCP) {
		vmcp.Spec.ComponentStaticConfigurationHashes["configured"] = "changed-url"
	})
	probed, _, stored := h.run()
	require.Equal(t, []string{changedURL}, probed)
	require.Equal(t, v1.VMCPComponentOAuthRequired, stored.Status.ComponentOAuth["configured"].Required)
	require.Zero(t, stored.Status.ComponentOAuth["configured"].Failures, "the result for the URL no longer fixed is dropped")
	require.Equal(t, targetHash(t, stored, "configured"), stored.Status.ComponentOAuth["configured"].TargetHash)

	// A new definition is probed anew, even at the same URL.
	h.update(func(vmcp *v1.VMCP) {
		vmcp.Spec.Manifest.Components[0].CatalogEntry.Manifest.RemoteConfig.TunnelName = "tunnel"
	})
	probed, _, stored = h.run()
	require.Equal(t, []string{probeFixedURL}, probed)
	require.Equal(t, targetHash(t, stored, "fixed"), stored.Status.ComponentOAuth["fixed"].TargetHash)

	// A component the vMCP no longer has is not probed, and its result is dropped.
	h.update(func(vmcp *v1.VMCP) {
		vmcp.Spec.Manifest.Components = vmcp.Spec.Manifest.Components[1:]
	})
	probed, _, stored = h.run()
	require.Empty(t, probed)
	require.NotContains(t, stored.Status.ComponentOAuth, "fixed")
	require.Contains(t, stored.Status.ComponentOAuth, "configured")

	// A vMCP that becomes personal holds no preconfigured OAuth, so its results are dropped.
	h.update(func(vmcp *v1.VMCP) { vmcp.Spec.UserID = "1" })
	probed, _, stored = h.run()
	require.Empty(t, probed)
	require.Nil(t, stored.Status.ComponentOAuth)
}

// TestProbeComponentOAuthSkipsComponentsMissingARequiredTunnel checks that a component whose catalog entry requires a
// tunnel it does not have is never contacted, and is probed once a tunnel is assigned.
func TestProbeComponentOAuthSkipsComponentsMissingARequiredTunnel(t *testing.T) {
	h := newProbeHarness(t, probeTestVMCP())
	probed, _, stored := h.run()
	require.Contains(t, probed, probeFixedURL)
	require.Contains(t, stored.Status.ComponentOAuth, "fixed")

	// Requiring a tunnel the component lacks stops probing it and drops its existing record.
	h.update(func(vmcp *v1.VMCP) {
		vmcp.Spec.Manifest.Components[0].CatalogEntry.Manifest.RemoteConfig.TunnelRequired = true
	})
	probed, _, stored = h.run()
	require.NotContains(t, probed, probeFixedURL)
	require.NotContains(t, stored.Status.ComponentOAuth, "fixed")

	h.update(func(vmcp *v1.VMCP) {
		vmcp.Spec.Manifest.Components[0].CatalogEntry.Manifest.RemoteConfig.TunnelName = "mt1office"
	})
	probed, _, _ = h.run()
	require.Contains(t, probed, probeFixedURL)
}

// TestProbeComponentOAuthCapsProbesPerReconcile checks that one reconcile probes at most componentOAuthProbeConcurrency
// URLs, and requeues the vMCP soon for those left over, which the next reconcile probes.
func TestProbeComponentOAuthCapsProbesPerReconcile(t *testing.T) {
	baseline, _, _ := newProbeHarness(t, probeTestVMCP()).run()
	// Remote components granted to every profile, enough for two more URLs than one reconcile probes.
	vmcp := probeTestVMCP()
	var urls []string
	for i := range componentOAuthProbeConcurrency + 2 - len(baseline) {
		id := fmt.Sprintf("many%d", i)
		url := fmt.Sprintf("https://%s.example.com/mcp", id)
		urls = append(urls, url)
		vmcp.Spec.Manifest.Components = append(vmcp.Spec.Manifest.Components, probeRemote(id, url, ""))
		for _, profile := range vmcp.Spec.Manifest.Profiles {
			if profile.Permissions.AllowedComponents != nil {
				profile.Permissions.AllowedComponents[id] = types.VMCPComponentSet{}
			}
		}
	}
	h := newProbeHarness(t, vmcp)
	for _, url := range urls {
		h.prober.results[url] = false
	}

	first, delay, _ := h.run()
	require.Len(t, first, componentOAuthProbeConcurrency)
	require.Equal(t, componentOAuthDeferredProbeDelay, delay)

	// The next reconcile probes the two left over, and nothing it already probed.
	second, _, _ := h.run()
	require.Len(t, second, 2)
	for _, url := range second {
		require.NotContains(t, first, url)
	}
}

// TestProbeComponentOAuthSkipsUnresolvableComponentsBeforeTheCap checks that components whose URL nothing fixes, which
// are never probed, never take the places of components that can be: with more of them than one reconcile probes,
// sorted first, every component that can be probed still is, and the vMCP is not requeued for the others.
func TestProbeComponentOAuthSkipsUnresolvableComponentsBeforeTheCap(t *testing.T) {
	baseline, _, _ := newProbeHarness(t, probeTestVMCP()).run()
	vmcp := probeTestVMCP()
	for i := range componentOAuthProbeConcurrency + 1 {
		vmcp.Spec.Manifest.Components = append(vmcp.Spec.Manifest.Components, probeRemote(fmt.Sprintf("aaa%d", i), "", "tenant.example.com"))
	}
	h := newProbeHarness(t, vmcp)

	probed, delay, _ := h.run()
	require.ElementsMatch(t, baseline, probed)
	require.NotEqual(t, componentOAuthDeferredProbeDelay, delay)
}

// TestComponentOAuthRecheckIsSpread checks that a successful probe stands for the daily recheck give or take a tenth,
// the same for the same target, and different for components probed together.
func TestComponentOAuthRecheckIsSpread(t *testing.T) {
	low, high := componentOAuthRecheckInterval*9/10, componentOAuthRecheckInterval*11/10
	seen := map[time.Duration]bool{}
	for i := range 20 {
		probe := v1.VMCPComponentOAuth{TargetHash: fmt.Sprintf("target-%d", i)}
		recheck := componentOAuthRecheck(probe)
		require.GreaterOrEqual(t, recheck, low)
		require.Less(t, recheck, high)
		require.Equal(t, recheck, componentOAuthRecheck(probe))
		seen[recheck] = true
	}
	require.Greater(t, len(seen), 10)
}
