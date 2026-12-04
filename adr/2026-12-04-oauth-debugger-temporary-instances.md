# 2026-12-04: OAuth debugger runs against temporary instances

- **Status:** Accepted
- **Date:** 2026-12-04
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [Obot #8267](https://github.com/obot-platform/obot/issues/8267)

## Context

Admins troubleshoot a remote catalog entry's OAuth flow from the entry's Troubleshooting tab. The OAuth debugger walks through metadata discovery, client registration, the authorization URL and the token exchange. Today it runs against a deployment that the admin picks from a list of existing deployments. When that deployment is a shared vMCP component that another user created, the debugger can only reach it through the admin's *own* connection to the vMCP. Client registration then fails with `400 connect to vMCP … to use its shared component …` until the admin connects. More generally, the debugger depends on some user having deployed the entry, and on that deployment's configuration.

The maintainer's direction on the issue: do not tie the OAuth debugger to a deployed instance. As with tool previews, the admin supplies the configuration, Obot creates a temporary instance for the debugger, the admin can delete it from the UI, and Obot removes it on an hourly interval.

## Decision

**Decisions that matter most:**

1. The temporary instance is a new, dedicated storage type, `MCPOAuthDebuggerInstance`. It is **not** an `MCPServer`, so it cannot appear in server lists, deployments, connections or audit views, and it cannot be connected to.
2. Each user has at most one instance per catalog entry. Only its creator can see, use or delete it. It expires one hour after it is created or re-created.
3. The configuration the admin enters is used once, to render the URL and discover OAuth metadata. Header values are **never stored**. Config values reach storage only where the entry's URL template interpolates them into the resolved URL, as for every server today. That URL is kept so the OAuth steps can be bound to it. The instance API has no URL field, although the discovered metadata and error text can contain it, as they do for deployed servers. The upstream token the debugger obtains for an instance is shown only partially and is **never stored**.
4. The debugger **stops returning static OAuth client secrets**, on every route. Today the client-registration step echoes the entry's static client secret back to the browser. With deployment-free instances, any admin could simply read it for any remote entry. (Entries that let the user choose the host can still steer static credentials to an admin-chosen token endpoint. That exposure already exists in the normal connect flow and is not widened here.)

**The instance.** `MCPOAuthDebuggerInstance` has a name derived from (user, entry). Its spec holds the user, the catalog entry, the resolved URL, the tunnel name, the OAuth metadata discovered at creation (or the discovery error, truncated), and `expiresAt`. It holds no header values, tokens or client secrets. The entry's scope is always read from the entry itself. A controller deletes it at `expiresAt`, the same pattern as `MCPHookCorrelation`. The APIs treat an expired instance as absent even before the controller deletes it.

**Creating it.** `POST /api/mcp-catalogs/{catalog_id}/entries/{entry_id}/oauth-debugger-instance` (and the same path under `/api/workspaces/{workspace_id}/entries/{entry_id}`) takes `{config, url}`, exactly like tool previews. Obot validates them with the tool-preview logic (required fields, hostname constraint, tunnel references), then discovers OAuth metadata once, through the tunnel or egress-checked client and without the configured headers. Discovery is the same one `MCPServer` OAuth metadata sync uses, with the same "assume OAuth is required" rule for entries that need a static client. Header values are therefore never sent, and the form says a placeholder is enough. Posting again replaces the instance and resets its expiry, retrying on concurrent changes so there is only ever one. If discovery fails, the instance is still created, and the error is shown in the debugger's first step. If the server turns out not to use OAuth, the debugger says so, with the same message as for servers. `GET` returns the caller's instance (entry, expiry, metadata, error; no URL field); `DELETE` removes it. Unlike tool previews, an entry does not need to be editable to be debugged.

**Running the debugger.** `POST …/oauth-debugger-instance/{client,authorization-url,token}` run the existing debugger steps against the instance. The step logic (static client lookup from the catalog entry, CIMD or dynamic client registration, pending OAuth state, token exchange) is shared with the server-scoped debugger routes, which keep working unchanged, including storing the token for real servers. The pending OAuth state is bound to the user, the instance and the URL, so a state from one instance or server cannot be used on another, nor survive a re-created instance with a different URL. On every route, client registration returns a static client's ID but not its secret; a secret just issued by dynamic registration is still shown. An authorization endpoint that is not `https`/`http` is rejected.

**Who can use it.** These routes sit under the existing admin-only `/api/mcp-catalogs/` and `/api/workspaces/` rules, the same as the current debugger routes. Read-only admins cannot create, use or delete an instance. Their access to the `GET` route is explicitly denied. Auditors reach the `GET` route through their existing read grants on these prefixes, but they cannot create an instance, so they only ever see 404. A catalog route only serves entries of that catalog, and a workspace route only serves entries of that workspace.

**UI.** For a catalog entry, the Troubleshooting tab no longer lists deployments. It offers "Start temporary instance", which opens the same configuration form tool previews use (or creates the instance directly when the entry has nothing to configure). It then shows the debugger, the instance's expiry, and a "Delete temporary instance" button. Debugging a real server from its own page is unchanged.

## Rationale

For a remote server there is nothing to run, so a "temporary instance" is really a stable identity plus resolved configuration and discovered metadata. That identity has to persist across the debugger's steps and the OAuth redirect. A dedicated type holds exactly that and has no paths through which it could leak.

## Alternatives

- **Let admins reach shared vMCP components without a connection.** This keeps the debugger tied to another user's deployment and widens a path that deliberately requires a connection. It also does nothing when no one has deployed the entry.
- **Hide deployments the admin cannot debug** (the issue's fallback). This is smaller, but the admin still cannot troubleshoot the reported case.
- **A hidden `MCPServer` with a "temporary" flag** (like `Template`). It would reuse existing metadata sync and credential cleanup, but every list, controller, connection and audit path would need a filter, and a missed one exposes the instance as a server. Metadata sync also only runs after real traffic.
- **Stateless, like tool previews** (the browser re-sends the config on every step). There would be no new type, but secrets would be re-sent on every step, metadata could differ between steps, and there would be nothing to delete or expire, which the issue asks for.
- **Store the debugger's token under the instance and delete it on expiry.** Nothing would use that grant. Not storing it removes a cleanup path and a possible cross-user leak.

## Consequences

- Admins can troubleshoot any remote catalog entry's OAuth flow without connecting to it and without anyone having deployed it. Debugging no longer depends on another user's configuration.
- A new storage type, its generated code, and a cleanup controller to maintain.
- The debugger tests the catalog entry's current definition. A vMCP component's snapshot that differs from the entry is not what gets debugged; debugging a specific deployment stays available from that server's own page.
- The discovered metadata is a snapshot from when the instance was created. To pick up upstream changes within the hour, the admin re-creates the instance.
- The server-scoped debugger's client-registration response no longer includes a static client's secret. This is a deliberate behavior change.
- Admins must still fill in required header fields to pass the tool-preview validation, even though those values are never sent; the form tells them a placeholder is enough. Relaxing that is possible follow-up.
- Creating an instance waits on live discovery against the upstream server, bounded by per-request timeouts, as tool previews do.
- Follow-up, if wanted: bind static OAuth clients to their issuer, so static credentials cannot be sent to a token endpoint chosen through a user-supplied host.
- If this change is reverted, leftover instances stay as inert rows with no secrets until an operator deletes them.
- Clients that the debugger registers dynamically with the upstream authorization server cannot be revoked by Obot, the same as today.
- Follow-up, if wanted: open the debugger to power users for their own workspace entries (it is admin-only today, and this change keeps it that way).

## References

- Debugger handlers: `pkg/api/handlers/mcp_oauth_debugger.go`
- Tool-preview temporary server: `tempServerAndConfig` in `pkg/api/handlers/mcpcatalogs.go`
- Expiring-record pattern: `pkg/controller/handlers/mcphookcorrelation`
- OAuth metadata discovery: `SessionManager.GetOAuthMetadata` in `pkg/mcp/oauth.go`
