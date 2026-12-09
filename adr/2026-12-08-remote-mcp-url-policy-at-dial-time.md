# 2026-12-08: Enforce the remote MCP URL policy at dial time on shared transports

- **Status:** Accepted
- **Date:** 2026-12-08
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [obot-platform/obot#8687](https://github.com/obot-platform/obot/issues/8687): composite vMCP tool calls take seconds, stall, and fail with 500s.

## Context

Each request the gateway proxied to an MCP server built a new HTTP transport, so it opened a new TCP and TLS connection. It also resolved and checked the server's host against the localhost, private and link-local policy up to three times: in a pre-check before launch, in the transport's `RoundTrip`, and at dial. The discarded transports kept their idle connections for 90 seconds. A vMCP makes several of these requests for each client request.

## Decision

- `safehttp.SharedTransport` holds a connection pool and dialer for one address policy. It hands out per-request round trippers that carry their own headers and token source.
- The address policy is enforced when a connection is dialed. A reused connection goes to an address that was checked under the same policy. `RoundTrip` resolves the destination only when the dialer can't check it, which is when the request goes through a proxy.
- `HTTPClientForServer` uses three shared transports:
  - **Internal:** the backend's policy and allow list.
  - **Internal with dial retries:** for hosted Kubernetes services.
  - **Remote:** the global remote MCP URL policy, with no backend exceptions.
- Destinations are remote unless marked internal. Backends mark the endpoints they host, and sessions through Obot's gateway are marked when they are loaded. An unmarked internal destination fails closed.
- The composite loopback doesn't go through `HTTPClientForServer`, so it needs no mark. The gateway sends it over `http.DefaultTransport` to the replica's own bridge listener (`tunnel.Manager.LocalCompositeTarget`). That address is fixed by Obot rather than taken from any configuration, and the hop authenticates with the bridge's capability header, so there is no destination for an address policy to check.
- The gateway launches servers with `LaunchServerForProxy`, which skips the per-request pre-check. A request refused at dial time gets the same JSON-RPC error the pre-check produced, and is audited. `LaunchServer` keeps the pre-check for callers that don't connect afterwards.

## Rationale

The check at dial time is the only one that covers the address actually connected to. The earlier checks resolved the name separately and could disagree with the dial when DNS changed between them. Enforcing the policy once, where the connection is made, removes redundant lookups without weakening the check.

Separate transports per policy keep a connection opened under a looser internal policy from being reused for a remote destination. One transport with per-request policy flags would allow that reuse.

## Consequences

- Repeated requests to the same server reuse connections, and idle connections no longer pile up.
- Every new outbound path for MCP traffic must choose the internal or the remote transport explicitly. An internal destination that isn't marked is refused rather than allowed.
- On Docker, remote URLs no longer get the backend-wide relaxations meant for hosted containers.

## References

- `pkg/safehttp/` (`SharedTransport`), `pkg/mcp/` (`HTTPClientForServer`, `LaunchServerForProxy`)
- [ADR: Transparently proxy MCP traffic through the gateway](2026-08-17-transparently-proxy-mcp-traffic.md)
