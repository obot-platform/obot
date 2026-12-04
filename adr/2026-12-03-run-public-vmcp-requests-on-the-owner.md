# 2026-12-03: Run public vMCP requests on the owner

- **Status:** Accepted
- **Date:** 2026-12-03
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [obot-platform/obot#8623](https://github.com/obot-platform/obot/issues/8623)

## Context

Ingress and the vMCP owner cache tool catalogs independently. Ingress could
reject a fresh tool revision from the owner's search against its older
catalog before the call reached the owner.

## Decision

Run every public vMCP request on the replica that owns its connection, so one
catalog serves both policy and execution.

- **Ingress** (`Proxy`) authenticates the caller, charges quota, writes
  refreshed cookies, and checks entitlements through the normal middleware.
  It selects the caller's connection, creating it if needed, and forwards the
  request through the owner tunnel to `/mcp-connect-composite/{instance}`
  with a handoff carrying the admitted caller and the public request's host
  and path. The handoff keeps the public `Host`, so the owner's middleware
  sees the request as ingress did. Other MCP connections are unchanged.
- **The owner** (`ProxyComposite`) accepts the handoff only with the private
  owner marker. The tunnel authenticator admits it as the forwarded caller
  with `GroupVMCPHandoff`, which may reach only the composite route and is
  exempt from quota. Normal middleware then rechecks access to the instance.
  The handler restores the public request and the caller without the group,
  then resolves configuration and runs inspection, hooks, guardrails, and
  audit. MMMCP executes through a local loopback.
- **Failures** return `503`. Ingress writes a transport audit entry only when
  the owner certainly never received the request, and never replays it.

Public handoffs use their own owner key. Replicas that predate the handoff
cannot verify it, so they never own a connection that newer replicas forward
to. Scoped composite traffic keeps the original key.

## Rationale

Gatekeeping, which does not depend on the catalog, runs once at ingress.
Everything that does depend on the catalog runs on the owner. Admitting the
handoff through the existing authenticator keeps the API server middleware
and authorizer unchanged and gives each route its own handler.

## Consequences

- The handoff's trust model spans the tunnel authenticator, authorization
  routes, agent group allowlists, and the rate limiter, not one entry point.
- Middleware runs again on the owner. Admission, cross-origin, and
  password-change checks repeat. A future middleware step that counts or has
  side effects must exempt `GroupVMCPHandoff`.
- Ingress resolves the vMCP again after authorization, as `main` already does
  once per request on one replica.
- The owner authorizes the connection ingress selected, not the client's ID.
  A connection deleted between ingress and the owner fails authorization
  instead of returning `503`.
- Owner loss can require MCP session reinitialization. Concurrent first
  requests can create duplicate connections, each served on its own owner.
- During a rolling upgrade a connection can have both a public and a scoped
  owner. A client moving between them starts a new MCP session.
- The two-replica regression covers catalog divergence, forged handoffs,
  failure audit, browser credentials, CORS, cookies, sessions, and quota.

## References

- [ADR: Route each composite MCP server through one Obot replica][adr-1]
- [ADR: Transparently proxy MCP traffic through the gateway][adr-2]
- [ADR: Expose MCP servers through virtual MCPs](2026-09-01-virtual-mcps.md)
- [ADR: Opt-in MCP caller attribution headers][adr-3]

[adr-1]: 2026-08-27-route-composite-mcp-to-one-replica.md
[adr-2]: 2026-08-17-transparently-proxy-mcp-traffic.md
[adr-3]: 2026-10-27-mcp-attribution-headers.md
