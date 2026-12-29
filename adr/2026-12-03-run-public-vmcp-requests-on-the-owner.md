# 2026-12-03: Run public vMCP requests on the owner

- **Status:** Accepted
- **Date:** 2026-12-03
- **Supersedes:** [Route each composite MCP server through one Obot replica](2026-08-27-route-composite-mcp-to-one-replica.md) (what is routed to the owner and the owner marker's role)
- **Superseded by:** None

## Related issues

- [obot-platform/obot#8623](https://github.com/obot-platform/obot/issues/8623)
- [obot-platform/obot#8759](https://github.com/obot-platform/obot/issues/8759)

## Context

Ingress and the vMCP owner cache tool catalogs independently. Ingress could
reject a fresh tool revision from the owner's search against its older
catalog before the call reached the owner.

## Decision

Run every public vMCP request on the replica that owns its connection, so one
catalog serves both policy and execution.

- **Ingress** runs the normal middleware (authentication, quota, cookies,
  entitlements), selects the caller's connection, and forwards the request
  through the owner tunnel. It replaces the client's credentials with a
  handoff token signed like `main`'s composite loopback tokens. The token
  names the caller, is bound to one connection and the public URL, and
  expires after a minute. It carries `GroupVMCPHandoff` and retains
  `GroupClaudeEnvironment` for Claude environment callers. Ingress sends the
  client's address in `X-Obot-MCP-Handoff-Client-Addr`, and the owner
  restores it as `RemoteAddr`, so the owner audits the address one replica
  would.
- **The owner** authenticates the token with the existing token
  authenticators. A handoff token authenticates only on a request its own
  tunnel delivered, and the tunnel delivers nothing else. The owner rechecks
  access, restores the public request, and runs inspection, hooks,
  guardrails, audit, and MMMCP.
- **Scoped composite traffic** (loopback) stays on the replica that received
  it. Only public handoffs cross replicas.
- **Failures** are never replayed. A request the owner certainly never
  received returns `503`, which is safe to retry, and only then does ingress
  audit it. A JSON-RPC call that may have reached the owner returns a
  JSON-RPC error on its `id` saying it may have run, or a `500` when its body
  is too large to read the `id`; calls safe to repeat (`initialize`, `ping`,
  `*/list`) keep the `503`. A response cut after it started aborts the
  connection instead of ending cleanly.

## Rationale

Gatekeeping runs once at ingress; everything that depends on the catalog runs
on the owner. The caller's identity comes only from a signed token, so the
peer tunnel, the peer token, and relayed headers cannot choose it. Reusing the
token authenticators keeps the API server's request flow: the owner
authenticates, authorizes, and rate-limits a handoff through the same
middleware. Only the middleware handles the handoff group: a gate around the
authenticators limits it to the owner tunnel, and the rate limiter exempts it.

## Consequences

- `GroupVMCPHandoff` touches the token authenticators, authorization routes,
  agent allowlists, and rate limiter. Middleware runs again on the owner, so
  a future middleware step with side effects must exempt the group.
- A peer that announces a connection's owner key can receive its forwarded
  requests, including a handoff token usable only through an owner tunnel,
  for one minute, one caller, and one connection. The token does not bind the
  operation, but the owner's policy pipeline runs on whatever it receives.
  `main`'s loopback tokens last ten minutes and skip that pipeline.
- Peer connections are plaintext unless the cluster encrypts them, and any
  authenticated peer can announce an owner key. Both predate this decision.
- Owner loss can require MCP session reinitialization. Concurrent first
  requests can create duplicate connections, each served by its own owner.
- During a rolling upgrade, requests between old and new replicas are refused
  until every replica is upgraded.

## References

- [ADR: Route each composite MCP server through one Obot replica][adr-1]
- [ADR: Transparently proxy MCP traffic through the gateway][adr-2]
- [ADR: Expose MCP servers through virtual MCPs](2026-09-01-virtual-mcps.md)

[adr-1]: 2026-08-27-route-composite-mcp-to-one-replica.md
[adr-2]: 2026-08-17-transparently-proxy-mcp-traffic.md
