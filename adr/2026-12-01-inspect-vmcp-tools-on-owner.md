# 2026-12-01: Inspect vMCP tool calls on their owner replica

- **Status:** Accepted
- **Date:** 2026-12-01
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [obot-platform/obot#8623](https://github.com/obot-platform/obot/issues/8623)

## Context

The composite owner serves `search_tools` and executes tool calls, but ingress previously inspected generic calls against its own process-local catalog for policies and auditing. Different catalog snapshots could make ingress reject a revision the owner had just issued. Searching again returned the same owner revision without repairing ingress's catalog.

## Decision

Extend existing owner affinity to public requests for vMCPs with tool search enabled, before gateway inspection. Preserve the public connect path and caller credentials so the owner runs normal authentication, authorization, tool-specific hooks, guardrails, and auditing. MMMCP still validates the original tool reference before downstream execution. With tool search disabled, the public gateway runs on ingress and internal execution still routes to the owner.

Ingress applies the request's rate limit once. The owner skips a second charge only after verifying the private forwarding capability. The gateway validates and strips private control headers before configuration lookup and rejects an owner-forwarded request that resolves to a non-vMCP runtime. Owner routing failures return `503`; requests do not fall back to executing against ingress's catalog.

## Rationale

Reusing owner routing keeps inspection and execution in the same catalog domain without distributing snapshots or adding an owner-resolution API. Refreshing ingress after a mismatch cannot guarantee that it discovers the owner's definition. An owner-resolution API would keep policies on ingress but require another internal protocol and request exchange.

We considered executing tool calls directly on the owner after inspection to eliminate the internal execution roundtrip. That would require consolidating the gateway and execution paths while preserving scoped authentication, session handling, and streaming. We deferred that refactor to keep this fix focused on catalog consistency.

## Consequences

- Public requests for tool search vMCPs gain an owner-forwarding hop, including when ingress is the owner.
- Gateway processing for a resolved tool search vMCP instance runs on its owner. Different instances can have different owners, keyed by the resolved `MCPServerName`.
- Stale owner references remain rejected. Owner failure can return `503` and require clients to initialize a new session.
- Rate limits remain per replica at ingress; this does not introduce a cluster-wide quota.

## References

- [ADR: Route each composite MCP server through one Obot replica](2026-08-27-route-composite-mcp-to-one-replica.md)
- [Implementation: obot-platform/obot#8628](https://github.com/obot-platform/obot/pull/8628)
