# 2026-12-08: Per-caller component connections and self-refreshing composite catalogs

- **Status:** Accepted
- **Date:** 2026-12-08
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [obot-platform/obot#8687](https://github.com/obot-platform/obot/issues/8687): composite vMCP tool calls take seconds, stall, and fail with 500s.

## Context

A vMCP request from a client that speaks MCP 2026-07-28 is stateless. MMMCP had no session to hang component connections on, so it opened, handshook and closed a component connection for every tool call, prompt and resource read: two component requests for a 2026-07-28 component and five for an older one. Every one of those requests enters Obot's gateway again.

MMMCP also cached compiled catalogs in one process-wide registry with no expiry. A catalog stayed until something invalidated it explicitly. Nothing told a stateless client that a component's tools had changed, and catalogs orphaned by configuration or credential changes were never freed.

## Decision

**Caller identity.** The gateway attaches a caller key to each composite request: a digest of the composite loopback token's claims, without the token's issue and expiry times, prefixed by the token kind (`loopback:` or `delegated:`). That is exactly the identity a component connection opened with the token authenticates as. Requests without a composite loopback token get no key.

**Shared connections.** MMMCP keeps one component connection per caller, client, configuration and component, and shares it across that caller's stateless requests. Without a caller key, each request still opens its own connection. A connection is opened apart from the request that needed it first, so that request's cancellation doesn't fail the others waiting for it.

**Catalog freshness.** The registry is bounded and keeps itself current:

- A catalog nobody uses for 30 minutes is evicted.
- Each component in a catalog has its own freshness:
  - Without a watch, the component's `ttlMs`, floored at 1 minute.
  - With a working watch, the component's `ttlMs`, also floored at 1 minute, or 1 hour when it gives none. Watching never shortens freshness.
  - Never longer than 1 hour, as a backstop for missed notifications.
- When a component expires, the next request recompiles the catalog and rediscovers only the expired components.
- One failing component still fails the whole catalog. There are no partial catalogs.

**Watches.**

- MMMCP keeps one list-changed stream open per caller and component, shared by all of that caller's catalogs.
- 2026-07-28 components are watched with `subscriptions/listen`. Older ones are watched with the standalone SSE stream.
- A dropped stream is reopened with full-jitter backoff (1 s to 5 min). A component gets only unwatched freshness (its `ttlMs`, at least 1 min) while its stream is down, and when it was discovered or reused across a stream's acknowledgement. A change made while no stream was open is found by rediscovery within that. Listeners are not told of such a change.
- A component that refuses to be watched, or answers 401 or 403, is not retried by that watch, and its catalogs fall back to TTL freshness. A watch refused with 401 or 403 is dropped, so the next catalog compiled with the component watches it again with that request's credentials, which may since have been renewed. A watch the component doesn't support is kept until its catalogs go idle: support doesn't depend on credentials, so a new watch would fail the same way on every rebuild.
- A change invalidates only the affected caller's catalogs for the changed family. Listening clients are sent `list_changed`.
- A change that arrives while a catalog compiles has no catalog to invalidate yet, whether the compile already discovered the component or reuses its old features. The compile discovers that component once more before releasing its waiters, who may be relisting because of an earlier change, and so does a waiter's authorization retry. That second pass also discovers again components whose streams were acknowledged since the compile started. If it changes again even then, the catalog is installed with that component expired, and its listeners are sent `list_changed`. Features kept from a compile that needed authorization count changes from when they were discovered. The components such a compile reused from an expired catalog are not kept, since their age is unknown there.
- A catalog with a notification refresh pending or running is not expired until the refresh installs, so its replacement never reuses features from before the change. A refresh makes the components it discovered fresh again.

**Watches never wake idle servers.**

- Watch requests carry `X-Obot-Composite-Watch`. The gateway trusts that header only from the composite's own connections and strips it before forwarding. A `subscriptions/listen` request is a watch whoever sends it.
- A watch doesn't count as activity for idle shutdown.
- A watch of an idle hosted server gets `503` instead of launching the server. That holds from the moment idle shutdown begins: the server is marked before it is stopped, because stopping it breaks its watch streams, which reconnect at once. A shutdown that fails leaves the mark, and the next pass stops the server again. The next real request launches it as before, and the watch reopens with backoff.
- Remote servers have nothing to launch and are watched whether or not they are idle.

## Rationale

The token's claims are the identity a component sees, so keying connections by them shares a connection only among requests that the component would authenticate the same way. Keying by user would share connections across tokens with different claims. Keying by token would share nothing, because tokens are re-minted.

Watches give fast change propagation, and TTLs bound staleness when a component can't be watched. We rejected expiring on TTL alone: it either rediscovers every component often or serves stale tools for long periods. We rejected one watch per component shared by all callers, because a component's catalog can differ by caller. Rejecting the watch at the gateway for idle servers keeps idle shutdown working without MMMCP needing to know about Obot's server lifecycle.

## Consequences

- A tool call from a stateless client costs one component request instead of two to five, after the first call for each caller.
- Obot holds one long-lived connection per caller and watched component. In a large deployment this is many open streams to components and through the gateway.
- Catalogs of components that can't be watched are rediscovered at least once an hour for each caller and family, and as often as once a minute when the component gives no `ttlMs`.
- A hosted component's changes are not seen while it is idle. They are seen on the first real request after it starts.
- The caller key and the watch header are internal contracts between the gateway and MMMCP. Changing what a composite loopback token carries, or how composite requests authenticate, must keep the caller key equal to the identity a component connection authenticates as.
- Composite state is still process-local, and remains routed to one replica per composite (see the referenced ADR).

## References

- [ADR: Route each composite MCP server through one Obot replica](2026-08-27-route-composite-mcp-to-one-replica.md)
- [ADR: Virtual MCPs](2026-09-01-virtual-mcps.md)
- `pkg/api/handlers/mcpgateway/composite_auth.go` (`compositeCallerKey`), `handler.go` (`Proxy`, `ensureServerIsDeployed`)
- MMMCP: `catalog/freshness.go`, `component/http/listen.go`, `component/shared_pool.go`
