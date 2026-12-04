# 2026-12-03: Run public vMCP requests on the owner

- **Status:** Accepted
- **Date:** 2026-12-03
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [obot-platform/obot#8623](https://github.com/obot-platform/obot/issues/8623)

## Context

Ingress and the vMCP owner cache tool catalogs independently. Ingress could
reject a fresh revision from the owner's search against an older catalog
before the call reached the owner. Repeating search could return the same
revision.

## Decision

Forward public vMCP requests from `/mcp-connect/{id}` through the existing
owner tunnel to `/mcp-connect-composite/{id}`, with or without tool search.
Keep affinity keyed by the resolved live instance for local and remote owners.
Canonical URLs select a connection using the authenticated caller. Instance
URLs and migrated aliases can select a specific connection. Preserve routing
and authorization for other MCP connections.

Ingress verifies the caller's credential, checks connection access, charges
quota once, and checks license entitlements before creating a first connection
or claiming an owner. Charging at ingress also limits requests that never
reach the owner. Ingress checks required administrator OAuth setup before
creating a connection. Terminating resources are ineligible. The owner
verifies the distinct, authenticated public handoff and binds it to the
selected instance and original request. It uses the admitted caller and
attribution from ingress and rechecks access. Ingress writes session-cookie
updates from the single authentication. Direct requests to the internal route
require a valid public handoff or existing scoped composite authorization.

Restore the public path, host, origin, and client metadata for middleware and
OAuth challenges. Preserve browser credentials, MCP session and protocol
headers, streaming, cancellation, and responses. Ingress handles preflight
without claiming an owner and supplies the single CORS allowed-origin value.

The owner resolves component configuration and runs inspection, hooks,
guardrails, and audit. A capability-checked loopback executes in local MMMCP
without re-entering the public pipeline or the affinity tunnel. Component
calls keep their scoped authorization and configured upstream credentials.
Strip tunnel metadata before dispatch and caller credentials before component
egress.

Owner forwarding failures return `503`. Ingress records a transport audit
event when it knows the owner never received the request. The owner records
normal audit events. If delivery is uncertain, use the application log and
avoid replay or fallback execution.

## Rationale

One replica's catalog supplies the tool identity for both policy and
execution. Reusing instance affinity keeps aliases and sessions together.
A separate catalog lookup would still leave policy and execution on different
replicas. The trusted handoff lets ingress route by caller identity and the
owner enforce policy without a second credential lookup or session refresh.

## Consequences

- Owner loss can require MCP session reinitialization.
- Concurrent first requests can create duplicate instances. The request
  that selects the noncanonical instance can return `503`; a retry uses the
  canonical instance.
- Public handoffs use their own owner key, so replicas that predate the
  handoff, which cannot verify it, never own a connection that newer replicas
  forward. Both kinds of traffic share the existing peer address. Scoped composite traffic keeps the original key, so an
  older replica's loopback reaches one owner whichever replica receives it.
  During a rolling upgrade a connection can have both a public and a scoped
  owner. A client that moves between them starts a new MCP session, as it
  does when an old owner terminates.
- The two-replica regression covers catalog divergence, forged handoffs,
  failure audit, and browser credentials, CORS, cookies, sessions, and quota.

## References

- [ADR: Route each composite MCP server through one Obot replica][adr-1]
- [ADR: Transparently proxy MCP traffic through the gateway][adr-2]
- [ADR: Expose MCP servers through virtual MCPs](2026-09-01-virtual-mcps.md)
- [ADR: Opt-in MCP caller attribution headers][adr-3]

[adr-1]: 2026-08-27-route-composite-mcp-to-one-replica.md
[adr-2]: 2026-08-17-transparently-proxy-mcp-traffic.md
[adr-3]: 2026-10-27-mcp-attribution-headers.md
