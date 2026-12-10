package vmcp

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// componentOAuthRecheckInterval is how long a probe that succeeded stands before the component is probed again, to
	// notice a server that starts or stops asking for OAuth.
	componentOAuthRecheckInterval = 24 * time.Hour
	// componentOAuthRetryBase and componentOAuthRetryMax bound the wait before a component whose probe failed is probed
	// again. The wait doubles with each failure in a row.
	componentOAuthRetryBase = time.Minute
	componentOAuthRetryMax  = time.Hour
	// componentOAuthProbeTimeout bounds one probe, all its requests included. Each request is also bounded by the
	// OAuth client's own timeout.
	componentOAuthProbeTimeout = 30 * time.Second
	// componentOAuthProbeConcurrency is how many components of one vMCP are probed in one reconcile, all at once, so
	// that a vMCP with many slow or unreachable components holds a worker, which the vMCP's other handlers share, for
	// at most about one componentOAuthProbeTimeout. The rest are probed in the reconciles that follow,
	// componentOAuthDeferredProbeDelay apart.
	componentOAuthProbeConcurrency   = 4
	componentOAuthDeferredProbeDelay = time.Second
)

// ComponentOAuthProber probes remote MCP servers for whether they ask for OAuth, and resolves the URL that a
// component's preconfigured OAuth is bound to (vmcpconfig.ComponentTargetResolver). The MCP session manager implements
// it.
type ComponentOAuthProber interface {
	vmcpconfig.ComponentTargetResolver
	ProbeOAuthRequirement(ctx context.Context, url, tunnelName string) (bool, error)
}

// componentOAuthTarget is the URL of a component to probe, for its current target.
type componentOAuthTarget struct {
	targetHash string
	tunnelName string
	component  types.VMCPComponent
}

// componentOAuthProbeJob is one component due for a probe, and what the probe found.
type componentOAuthProbeJob struct {
	componentID string
	url, tunnel string
	required    bool
	err         error
}

// ProbeComponentOAuth learns whether the remote components of a shared vMCP ask for OAuth, by probing them without any
// credential, and records it in the vMCP's status (v1.VMCPStatus.ComponentOAuth), where agent readiness and the
// components' preconfigured OAuth state read it (vmcpconfig.ProbedOAuthRequirement). That is how a server that uses
// dynamic client registration is known to need preconfigured OAuth before an agent connects. Probes never run on a
// request.
//
// It probes each component that componentOAuthTargets returns, at the URL its preconfigured OAuth would be bound to
// (vmcpconfig.ResolveComponentTarget):
//
//   - when it is first seen, or its target changes (vmcpconfig.ComponentOAuthTargetHash);
//   - componentOAuthRecheckInterval after it was last probed successfully;
//   - after a failed probe, once a backoff from componentOAuthRetryBase to componentOAuthRetryMax has passed.
//
// A failed probe keeps what the last successful probe of the same target found, or else records
// VMCPComponentOAuthUnknown, which counts as not required. Results for components or targets no longer probed are
// dropped. No URL is recorded. At most componentOAuthProbeConcurrency probes run per reconcile; the vMCP is requeued
// for those left over, or else for the next one that is due.
func (h *Handler) ProbeComponentOAuth(req router.Request, resp router.Response) error {
	vmcp := req.Object.(*v1.VMCP)
	if !vmcp.DeletionTimestamp.IsZero() {
		return nil
	}
	desired := componentOAuthTargets(*vmcp)

	now := h.clock().Truncate(time.Second)
	var (
		next   = map[string]v1.VMCPComponentOAuth{}
		dueIDs []string
	)
	for _, componentID := range slices.Sorted(maps.Keys(desired)) {
		want := desired[componentID]
		record := v1.VMCPComponentOAuth{TargetHash: want.targetHash, Required: v1.VMCPComponentOAuthUnknown}
		if previous, ok := vmcp.Status.ComponentOAuth[componentID]; ok && previous.TargetHash == want.targetHash {
			record = previous
		}
		if record.CheckedAt.IsZero() || !now.Before(nextComponentOAuthProbe(record)) {
			dueIDs = append(dueIDs, componentID)
		}
		next[componentID] = record
	}

	// Only the URLs of the components that are due are resolved, which can read the vMCP's fixed configuration: the
	// target hash already tells whether a component's URL may have changed. A component whose URL lacks a value that
	// nothing fixes, or is refused, is not probed and keeps no record: no preconfigured OAuth can be bound to it, and
	// configuration readiness reports it to agents. They are left out before the probes are limited, so that they never
	// take the places of components that can be probed.
	var due []componentOAuthProbeJob
	for _, componentID := range dueIDs {
		want := desired[componentID]
		target, refused, err := vmcpconfig.ResolveComponentTarget(req.Ctx, h.componentOAuth, *vmcp, want.component)
		if err != nil {
			return fmt.Errorf("resolve the upstream URL of component %q of vMCP %q: %w", componentID, vmcp.Name, err)
		}
		if refused != nil || target.URL == "" {
			delete(next, componentID)
			continue
		}
		due = append(due, componentOAuthProbeJob{componentID: componentID, url: target.URL, tunnel: want.tunnelName})
	}
	var deferred bool
	if len(due) > componentOAuthProbeConcurrency {
		// The rest keep their records, so they are still due in the next reconcile.
		due, deferred = due[:componentOAuthProbeConcurrency], true
	}
	h.runComponentOAuthProbes(req.Ctx, due)
	for _, job := range due {
		record := next[job.componentID]
		record.CheckedAt = metav1.NewTime(now)
		if job.err != nil {
			record.Failures++
			next[job.componentID] = record
			// The error may hold the URL, which may come from the vMCP's fixed configuration.
			slog.Warn("Failed to learn whether a vMCP component asks for OAuth; it counts as not requiring OAuth until a probe succeeds", "vmcp", vmcp.Name, "component", job.componentID,
				"failures", record.Failures, "nextProbe", nextComponentOAuthProbe(record), "error", vmcpconfig.RedactURL(job.err.Error(), job.url))
			continue
		}
		required := v1.VMCPComponentOAuthNotRequired
		if job.required {
			required = v1.VMCPComponentOAuthRequired
		}
		if record.Required != required {
			slog.Info("Probed whether a vMCP component asks for OAuth", "vmcp", vmcp.Name, "component", job.componentID, "required", required)
		}
		record.Required, record.Failures = required, 0
		next[job.componentID] = record
	}

	var wait time.Duration
	for _, record := range next {
		if until := nextComponentOAuthProbe(record).Sub(now); wait == 0 || until < wait {
			wait = until
		}
	}
	if deferred {
		resp.RetryAfter(componentOAuthDeferredProbeDelay)
	} else if wait > 0 {
		resp.RetryAfter(wait)
	}

	if len(next) == 0 {
		next = nil
	}
	if equality.Semantic.DeepEqual(next, vmcp.Status.ComponentOAuth) {
		return nil
	}
	return h.saveComponentOAuth(req, vmcp, next)
}

// saveComponentOAuth records next as vmcp's probes. A conflict, from a change made while the probes ran, is retried on
// the vMCP as it is now, with the probes of components that are gone or whose target changed left out; the save starts
// the next run, which probes them.
func (h *Handler) saveComponentOAuth(req router.Request, vmcp *v1.VMCP, next map[string]v1.VMCPComponentOAuth) error {
	first := true
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		if !first {
			if err := req.Client.Get(req.Ctx, kclient.ObjectKeyFromObject(vmcp), vmcp); err != nil {
				return err
			}
		}
		first = false
		current := map[string]string{}
		for _, component := range vmcpconfig.ComponentsForInstance(*vmcp, v1.VMCPInstance{}) {
			current[component.ID] = vmcpconfig.ComponentOAuthTargetHash(*vmcp, component)
		}
		kept := maps.Clone(next)
		maps.DeleteFunc(kept, func(componentID string, record v1.VMCPComponentOAuth) bool {
			return current[componentID] != record.TargetHash
		})
		if len(kept) == 0 {
			kept = nil
		}
		vmcp.Status.ComponentOAuth = kept
		return req.Client.Status().Update(req.Ctx, vmcp)
	})
}

// runComponentOAuthProbes probes the URL of each job at once, each bounded by componentOAuthProbeTimeout, and records
// the result in the job. ProbeComponentOAuth passes at most componentOAuthProbeConcurrency jobs.
func (h *Handler) runComponentOAuthProbes(ctx context.Context, jobs []componentOAuthProbeJob) {
	var wg sync.WaitGroup
	for i := range jobs {
		job := &jobs[i]
		wg.Go(func() {
			probeCtx, cancel := context.WithTimeout(ctx, componentOAuthProbeTimeout)
			defer cancel()
			job.required, job.err = h.componentOAuth.ProbeOAuthRequirement(probeCtx, job.url, job.tunnel)
		})
	}
	wg.Wait()
}

// componentOAuthTargets returns, by component ID, the components of vmcp to probe (ProbeComponentOAuth): every remote
// component of a shared vMCP (vmcpconfig.PreconfigurableComponents) that is probed at all. A personal vMCP has none:
// its owner authorizes their own connection. Their URLs are resolved only when they are due.
func componentOAuthTargets(vmcp v1.VMCP) map[string]componentOAuthTarget {
	result := map[string]componentOAuthTarget{}
	for _, component := range vmcpconfig.PreconfigurableComponents(vmcp) {
		remote := component.CatalogEntry.Manifest.RemoteConfig
		if component.ID == "" || remote == nil || !vmcpconfig.ComponentOAuthProbed(component) {
			continue
		}
		// Probing would contact the URL directly, without the required tunnel.
		if types.ValidateRequiredTunnel(remote.TunnelRequired, remote.TunnelName) != nil {
			continue
		}
		result[component.ID] = componentOAuthTarget{
			targetHash: vmcpconfig.ComponentOAuthTargetHash(vmcp, component),
			tunnelName: remote.TunnelName,
			component:  component,
		}
	}
	return result
}

// nextComponentOAuthProbe is when the component that probe is for is probed next: componentOAuthRecheckInterval after a
// probe that succeeded, and sooner after one that failed, the more failures in a row the later.
func nextComponentOAuthProbe(probe v1.VMCPComponentOAuth) time.Time {
	if probe.Failures == 0 {
		return probe.CheckedAt.Add(componentOAuthRecheck(probe))
	}
	// The shift is capped so it cannot overflow; 2^6 minutes is already past componentOAuthRetryMax.
	return probe.CheckedAt.Add(min(componentOAuthRetryBase<<min(probe.Failures-1, 6), componentOAuthRetryMax))
}

// componentOAuthRecheck is how long a successful probe of the component stands: componentOAuthRecheckInterval, give or
// take a tenth of it. The share comes from the probe's target hash, so it is the same in every reconcile of the same
// target but differs between components, and components probed together, such as those of a new vMCP, do not all come
// due again at once.
func componentOAuthRecheck(probe v1.VMCPComponentOAuth) time.Duration {
	jitter := componentOAuthRecheckInterval / 10
	sum := fnv.New32a()
	_, _ = sum.Write([]byte(probe.TargetHash))
	return componentOAuthRecheckInterval - jitter + time.Duration(sum.Sum32()%uint32(2*jitter/time.Second))*time.Second
}

func (h *Handler) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}
