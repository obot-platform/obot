# 2026-12-04: OAuth debugger runs against temporary instances

- **Status:** Accepted
- **Date:** 2026-12-04
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [Obot #8267](https://github.com/obot-platform/obot/issues/8267)

## Context

Admins troubleshoot a remote catalog entry's OAuth flow from the entry's Troubleshooting tab. The OAuth debugger walks through metadata discovery, client registration, the authorization URL and the token exchange. Today it runs against a deployment that the admin picks from a list of existing deployments. When that deployment is a shared vMCP component that another user created, the debugger can only reach it through the admin's *own* connection to the vMCP. Client registration then fails with `400 connect to vMCP … to use its shared component …` until the admin connects. More generally, the debugger depends on some user having deployed the entry, and on that deployment's configuration.

The direction on the issue: do not tie the OAuth debugger to a deployed instance. As with tool previews, the admin supplies the configuration and the debugger runs against a temporary instance built from it. Review of this ADR added a preference: nothing should be created in the database if a stateless design works, because expiry and cleanup are only needed for something that is stored.

## Decision

**Decisions that matter most:**

1. **The debugger is stateless, like tool previews.** The temporary instance exists only for the length of each request. Every debugger call for a catalog entry carries the admin's `{config, url}`, and Obot rebuilds the temporary server from it with the tool-preview helper. No new storage type is created, and nothing needs to expire, be cleaned up or be deleted.
2. **The only thing written is the debugger's existing pending OAuth state.** It holds the client registration and PKCE verifier between "register client" and "exchange token". It is encrypted, bound to the user, to a name derived from (user, entry), and to the resolved URL. As today, a background cleanup that runs every 30 minutes deletes states older than 30 minutes; reading the state does not check its age, so a state can stay usable for up to about an hour. 30 minutes is not a hard expiry. The upstream token the debugger obtains is shown only partially and is **never stored** for these requests.
3. **Static OAuth client secrets are no longer returned**, on every debugger route. Today the client-registration step echoes the entry's static client secret back to the browser. With deployment-free debugging, any admin could simply read it for any remote entry. (Entries that let the user choose the host can still steer static credentials to an admin-chosen token endpoint. That exposure already exists in the normal connect flow and is not widened here.)

**The routes.** Under `/api/mcp-catalogs/{catalog_id}/entries/{entry_id}/oauth-debugger/` and `/api/workspaces/{workspace_id}/entries/{entry_id}/oauth-debugger/`:

- `POST …/metadata` takes `{config, url}` and returns the discovered OAuth metadata.
- `POST …/client` takes `{config, url}` and registers a client (static, CIMD or dynamic). It returns `{state, client}`, as the server route does today.
- `POST …/authorization-url` takes `{config, url, state}`.
- `POST …/token` takes `{config, url, state, code}`.

Each call validates `{config, url}` with the tool-preview logic (required fields, hostname constraint, tunnel references). Discovery runs in the metadata step and again in the client step, through the tunnel or egress-checked client and without the configured headers, using the same "assume OAuth is required" rule as server metadata sync for entries that need a static client. The client step uses its own discovery result, never metadata sent by the browser. If the admin changes the configuration so the URL changes, a state issued before the change is rejected at the token step. As today, a state is deleted after a successful token exchange, and a failed exchange can be retried. The entry token step logs which entry, user and token-endpoint host it used (no secrets), since nothing else records it. If the server does not use OAuth, the debugger says so, with the same message as for servers. Header values are never sent upstream and never stored, so the form says a placeholder is enough. Unlike tool previews, an entry does not need to be editable to be debugged.

**Shared step logic.** The existing server-scoped debugger routes and the new entry-scoped routes share one implementation of the steps (metadata checks, static-client lookup from the catalog entry, CIMD or dynamic registration, pending state, token exchange). Server routes keep working unchanged, including storing the token for real servers. On every route, client registration returns a static client's ID but not its secret; a secret just issued by dynamic registration is still shown. An authorization endpoint that is not `https`/`http` is rejected.

**Who can use it.** The routes are all `POST` and sit under the existing admin-only `/api/mcp-catalogs/` and `/api/workspaces/` rules, the same as the current debugger routes. Read-only admins, auditors and power users have no write grants there, so they cannot use them. A catalog route only serves entries of that catalog, and a workspace route only serves entries of that workspace.

**UI.** For a catalog entry, the Troubleshooting tab no longer lists deployments. "Start OAuth debugging" opens the same configuration form tool previews use (or starts directly when the entry has nothing to configure). The tab keeps the values in memory for the steps, and shows the debugger plus a "Change configuration" button. Reloading the page starts over. Debugging a real server from its own page is unchanged.

## Rationale

For a remote server there is nothing to run, so a temporary instance is only a resolved configuration plus discovered metadata. Both can be rebuilt on every request from what the browser already holds, as tool previews do. The one piece of state the OAuth flow cannot avoid, the pending authorization, already has a store with encryption and expiry. Not adding storage means there is nothing to expire, clean up, hide from server lists or migrate.

## Alternatives

- **A persisted temporary instance** (a dedicated `MCPOAuthDebuggerInstance` type with a one-hour expiry, a cleanup controller and a delete button). This was the first version of this ADR. It keeps the configuration and metadata across reloads and runs discovery once, but it adds a storage type, generated code, a controller, upsert races and stored resolved URLs, only to support expiry and cleanup that stateless debugging does not need. Review preferred stateless. If a persisted type is needed later, it should be a generic `TemporaryMCP`-style type that other features can reuse, not a debugger-specific one.
- **A hidden `MCPServer` with a "temporary" flag** (like `Template`). Every list, controller, connection and audit path would need a filter, and a missed one exposes it as a server.
- **Let admins reach shared vMCP components without a connection.** This keeps the debugger tied to another user's deployment and widens a path that deliberately requires a connection. It also does nothing when no one has deployed the entry.
- **Hide deployments the admin cannot debug** (the issue's fallback). This is smaller, but the admin still cannot troubleshoot the reported case.

## Consequences

- Admins can troubleshoot any remote catalog entry's OAuth flow without connecting to it and without anyone having deployed it.
- No new storage, controller or cleanup. The pending OAuth state is the only database write, as it is for the existing debugger.
- The browser re-sends the configuration on every step, over the same authenticated admin API, as tool previews do. Discovery runs twice (the metadata step and the client step), and upstream metadata could in principle change between them. The client step's result is the one that counts.
- Reloading the page loses the flow, and the admin re-enters the configuration.
- The debugger tests the catalog entry's current definition. A vMCP component's snapshot that differs from the entry is not what gets debugged; debugging a specific deployment stays available from that server's own page.
- The server-scoped debugger's client-registration response no longer includes a static client's secret. This is a deliberate behavior change.
- Admins must still fill in required header fields to pass the tool-preview validation, even though those values are never sent; the form tells them a placeholder is enough. Relaxing that is possible follow-up.
- Each request that discovers metadata waits on the upstream server, bounded by per-request timeouts, as tool previews do.
- Follow-up, if wanted: bind static OAuth clients to their issuer, so static credentials cannot be sent to a token endpoint chosen through a user-supplied host. Open the debugger to power users for their own workspace entries (it stays admin-only).

## References

- Debugger handlers: `pkg/api/handlers/mcp_oauth_debugger.go`
- Tool-preview temporary server: `tempServerAndConfig` in `pkg/api/handlers/mcpcatalogs.go`
- OAuth metadata discovery: `SessionManager.GetOAuthMetadata` in `pkg/mcp/oauth.go`
- Pending OAuth state and its expiry: `pkg/gateway/client/mcpoauthtoken.go`
