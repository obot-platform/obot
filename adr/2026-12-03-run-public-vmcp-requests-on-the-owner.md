# 2026-12-03: Run public vMCP requests on the owner

- **Status:** Accepted
- **Date:** 2026-12-03
- **Supersedes:** [Route each composite MCP server through one Obot replica](2026-08-27-route-composite-mcp-to-one-replica.md) (what is routed to the owner and the owner marker's role)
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
  request through the owner tunnel to `/mcp-connect-composite/{instance}`.
  The client's credentials are replaced by a handoff token that ingress signs
  with the server's token key, as `main` signs composite loopback tokens. The
  token names the admitted caller, is bound to the connection and to the
  public URL the client reached, and expires after a minute. It carries only
  `GroupVMCPHandoff` and names only that connection, whatever else the
  caller's credential reaches. Other MCP connections are unchanged.
- **The owner** authenticates the handoff token with the server's existing
  token authenticators, which verify its signature and, for an agent acting
  on behalf of a user, its delegation. A principal with `GroupVMCPHandoff`
  authenticates only on an exchange the owner's tunnel delivered to the
  composite route; anywhere else the token is refused before authorization.
  `GroupVMCPHandoff` may reach only the composite route and is exempt from
  quota. Normal middleware then rechecks
  access to the connection. `ProxyComposite` accepts the handoff only through
  the owner's tunnel, with the private owner marker and a token bound to this
  connection, and accepts nothing else through the tunnel. It restores the
  public request from the token and removes the group from the caller, then
  resolves configuration and runs inspection, hooks, guardrails, and
  audit. MMMCP executes through a local loopback.
- **Failures** return `503`. Ingress writes a transport audit entry only when
  the owner certainly never received the request, and never replays it.

Internal composite traffic runs only on the owner, through its own loopback.
Unmarked internal requests are refused, and the owner's tunnel delivers only
handoffs for the connection it owns.

## Rationale

Gatekeeping, which does not depend on the catalog, runs once at ingress.
Everything that does depend on the catalog runs on the owner. Admitting the
handoff through the existing token authenticators keeps the API server
middleware and authorization flow unchanged, adding only routes and allowlist
entries for the handoff group, and gives each route its own handler.

The caller's identity comes only from a signed token, as it does for internal
composite traffic on `main`. Neither the peer tunnel, the peer token, nor a
header another replica relays can choose who the caller is.

## Consequences

- `GroupVMCPHandoff` spans the token authenticators, authorization routes,
  agent group allowlists, and the rate limiter.
- A peer that announces a connection's owner key over the peer mesh can
  receive that connection's forwarded requests: their bodies and a handoff
  token. The token is usable only through an owner's tunnel, for a minute,
  for one caller and one connection, and the client's own credentials never
  cross the tunnel. This is narrower than `main`, whose composite loopback
  tokens last ten minutes and also work on public routes.
- The token binds the caller and connection, not the operation. Within its
  minute, a peer holding one could send a different method, query, session,
  or body, or repeat it, through the owner's tunnel. The owner's policy
  pipeline still inspects, guards, and audits whatever it runs, unlike
  `main`, where MMMCP runs a forwarded loopback request without it.
- Peers connect over plaintext WebSockets unless the cluster network
  encrypts them, and any authenticated peer can announce an owner key. Both
  predate this decision.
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
- During a rolling upgrade, a public request forwarded to an owner that
  predates the handoff is refused: an older replica either refuses the
  handoff token's group or finds it grants no composite route. Internal
  composite traffic an old replica forwards to a new owner is refused too.
  Requests succeed again once every replica is upgraded.
- The two-replica regression covers catalog divergence, forged handoffs,
  failure audit, credentials that never reach the owner, CORS, cookies,
  sessions, quota, and agents acting for themselves and on behalf of a user.

## References

- [ADR: Route each composite MCP server through one Obot replica][adr-1]
- [ADR: Transparently proxy MCP traffic through the gateway][adr-2]
- [ADR: Expose MCP servers through virtual MCPs](2026-09-01-virtual-mcps.md)
- [ADR: Opt-in MCP caller attribution headers][adr-3]

[adr-1]: 2026-08-27-route-composite-mcp-to-one-replica.md
[adr-2]: 2026-08-17-transparently-proxy-mcp-traffic.md
[adr-3]: 2026-10-27-mcp-attribution-headers.md
