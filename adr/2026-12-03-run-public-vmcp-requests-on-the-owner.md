# 2026-12-03: Run public vMCP requests on the owner

- **Status:** Accepted
- **Date:** 2026-12-03
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [obot-platform/obot#8623](https://github.com/obot-platform/obot/issues/8623)

## Context

The public MCP gateway inspects requests on the ingress replica. A scoped HTTP
loopback then routes composite execution to the replica that owns the resolved
connection. Each replica keeps its own tool catalog. If ingress cached an
older schema, it can reject a fresh owner-issued tool revision before the
request reaches the owner. Repeating search on the owner can return the same
revision indefinitely. Tool inspection, including the tool identity used by
filters and audit, needs to run in the same catalog domain as execution.

Existing affinity is keyed by the resolved vMCP instance name. A canonical
vMCP URL can select different instances for different callers. An instance URL
or migrated alias can select a specific connection. The gateway needs the
caller's authenticated identity to route canonical URLs and must check
connection access before allocating an owner or exposing routing failures.

## Decision

Forward every public vMCP exchange from `/mcp-connect/{id}` through the
existing affinity tunnel to `/mcp-connect-composite/{id}` on the owner. Use
the existing resolved instance key for local and remote owners and retain the
caller's original public URL identity independently of the routing key. Apply
this flow with tool search enabled or disabled. Preserve current routing and
policy for other MCP connections.

Ingress verifies the original caller credential and checks public connection
access for routing. Use the existing authentication and authorization rules, a
read-only lookup for live connections, and the existing connection-creation
path only after authorization when a caller needs a first connection. A
terminating vMCP or connection is ineligible for owner allocation. Keep
component configuration, discovery, tool inspection, and execution on the
owner.

Extend the authenticated tunnel protocol with a distinct public-caller
exchange. The owner's public authentication stage verifies trusted,
request-bound evidence of ingress authentication and reconstructs the caller,
including admission state and caller attribution. This delegates original
credential verification for routing and avoids a second credential lookup or
provider session refresh. Bind the evidence to the target instance, original
public request identity, and exchange. Carry any cookie updates from
authentication so the owner can emit them once. The owner rechecks
authorization against the public route and applies the public caller's rate
limit once. Client-controlled headers cannot select this mode, supply an
admitted caller, or assert a different routing identity.

Verify the owner handoff before entering the public route and restore the
public path, host, origin, and effective client metadata for middleware and
MCP challenges. Preserve browser bearer and API-key headers, cookies, MCP
session and protocol headers, streaming, cancellation, and response status.
Handle preflight at the public edge without allocating an owner. Keep ingress
CORS authoritative and send a single `Access-Control-Allow-Origin` value,
preserving applicable preflight, exposure, and `Vary` behavior.

On the owner, run inspection, hooks, guardrails, audit, and the aggregate
handler in one public pipeline. The reverse proxy uses a private,
capability-checked loopback to the same replica to execute in MMMCP. The
scoped loopback retains its own authorization and skips affinity routing and
public governance. Retain scoped credentials and authorization for component
connections. Reject forged forwarding metadata and direct requests to the
internal owner route without the required proof. Remove tunnel metadata before
handler dispatch and credential material before component egress, except for
the existing explicitly scoped or configured upstream credentials.

Use the existing owner-unavailable response if forwarding fails. For failures
known to precede owner acceptance, ingress records a transport failure using
the authorized public request and exchange identity without resolving a tool
against a local catalog. The owner is responsible for normal audit after
acceptance. A connection lost after delivery can leave completion unknown. Do
not replay an exchange or fall back to local execution.

## Rationale

Moving the public pipeline to the owner aligns policy with the catalog that
serves search and executes calls. Reusing the affinity key avoids moving
initialized sessions or separating aliases for the same connection. An extra
catalog lookup across replicas would leave request processing split and
require a separate protocol for binding policy to execution. Distributing live
tool catalogs and sessions would change MMMCP's state model.

Authenticating the raw caller independently on both replicas would repeat
session refresh and provider work. Selecting the owner from the public URL
alone would change affinity for canonical URLs. The trusted handoff lets the
owner authenticate the caller using the result of credential verification
needed for routing, then apply its own public authorization and governance.

## Consequences

- The owner handles public middleware and execution for a vMCP connection. The
  tunnel is on the public request path and owner loss retains the existing
  reinitialization behavior.
- The peer exchange format carries caller authentication evidence. During a
  rolling upgrade, a newer ingress can receive a transport failure if the
  advertised owner predates the public exchange. Scoped exchanges retain their
  existing peer address.
- The gateway regression drives two replicas through the public router with
  independent catalogs. It covers fresh and stale references, tool identity in
  hooks, guardrails and audit, both tool search modes, local and remote
  owners, forged handoffs, and ingress failure audit. Browser requests
  exercise preflight, bearer and API-key headers, origin and fetch metadata,
  cookie rules, session headers, and one caller authentication, refresh and
  quota charge.

## References

- [ADR: Route each composite MCP server through one Obot replica][adr-1]
- [ADR: Transparently proxy MCP traffic through the gateway][adr-2]
- [ADR: Expose MCP servers through virtual MCPs](2026-09-01-virtual-mcps.md)
- [ADR: Opt-in MCP caller attribution headers][adr-3]

[adr-1]: 2026-08-27-route-composite-mcp-to-one-replica.md
[adr-2]: 2026-08-17-transparently-proxy-mcp-traffic.md
[adr-3]: 2026-10-27-mcp-attribution-headers.md
