# 2026-10-11: Authorization filters

- **Status:** Proposed
- **Date:** 2026-10-11
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- None filed yet in obot-platform/obot.
- [MCP ext-auth #14](https://github.com/modelcontextprotocol/ext-auth/issues/14) (AuthZEN for MCP) and [#15](https://github.com/modelcontextprotocol/ext-auth/issues/15) (COAZ parameter mapping) informed the request shape. Obot doesn't depend on either.

## Context

Customers want their own systems, such as a policy engine, an entitlement database or a usage counter, to decide whether a given caller may make a given MCP request. Content filters can't do that: they see the raw MCP message without a trusted identity or a resolved target, and they run on every message in both directions. The gateway knows both identity and target when it routes a request.

Filters are already Obot's plug-in point. An admin deploys a webhook, through the `http-webhook-mcp-converter` system server, or an MCP server, attaches it with resources and selectors, and Obot calls one tool on it. Authorization should be another way to plug in there, not a second integration mechanism.

[AuthZEN](https://openid.net/specs/authorization-api-1_0.html) is the OpenID Foundation's standard for asking a policy decision point whether a subject may perform an action on a resource. Speaking it lets customers use existing policy services.

## Decision

**An authorization filter is a filter at the authorization stage.** `MCPWebhookValidationManifest` gains `stage`: empty or `content` is the existing content stage, and `authorization` makes the filter decide once per request. Everything else is shared with content filters: the backing (webhook `url` and `secret`, `mcpServerManifest`, or `systemMCPServerCatalogEntryID`, plus `toolName`), deployment by the filter controller as a system MCP server, compute accounting, credentials, resources and selectors, enablement, and the MCP audit log.

- **One stage per filter.** A filter is content or authorization, never both. The stage is fixed at creation, and an update that changes it is rejected. `allowedToMutate` and `guardrail` don't apply at the authorization stage. A service that does both is two filters, each with its own deployment.
- **Placement and order.** For each client JSON-RPC request with an ID, the gateway calls each matching authorization filter's tool once, in filter ID order (the order content filters already use), before any content filter or guardrail. The first deny stops the request. Responses, notifications and server-originated messages are never authorized. A vMCP's filters run at the vMCP; component servers get no filters, so the internal hop isn't authorized again.
- **Request.** The tool receives an AuthZEN access evaluation request as its `message`. It validates against the AuthZEN working group's published request schema. Obot's details go where AuthZEN allows them:
  - `subject`: `{type: user, id}`, with `username`, `email`, auth-provider `groups`, Obot `roles` and `authProvider` in `properties` when known.
  - `action`: the exact MCP method, with only operation selectors in `properties` (tool, prompt, URI, or completion ref and argument name).
  - `resource`: `{type: mcp-server, id}`. For a vMCP, the id is the parent `vmcp…` ID, and the user's `vmcpi…` connection, runtime and catalog IDs go in `properties`.
  - `context`: `version` (1), `evaluationId`, `authority`, and the MCP `request` as Obot parsed it, tool arguments included. For vMCP tool search, it is the call the search resolved to.
- **Decision.** The tool answers with an AuthZEN access evaluation response, `{decision, context?}`. `decision: false` returns HTTP 403 with the context's `reason_user`. The reason may be a string or a language-tagged object; it is made plain text and capped at 512 bytes. `reason_admin`, capped at 2 KiB, is for admins. A tool error, a missing boolean `decision`, an unreachable server, no runner, or no answer within 5 seconds returns 503: authorization fails closed. All the authorization filters for one request share 15 seconds. A filter whose server isn't ready is still used, so its requests are refused rather than allowed.
- **Webhooks.** A webhook authorization filter uses the existing converter unchanged. Obot's request is POSTed as the signed body; a 2xx allows and anything else denies. The converter answers with its own `{accept, reason}`, not AuthZEN, and can't tell a deny from an outage, so for webhooks every non-2xx is a 403, the caller gets no reason, and the converter's reason is recorded as the admin reason. An AuthZEN endpoint, which denies with a 200, can't be a webhook URL until the converter has an opt-in mode that reads AuthZEN responses. That change is in mcp-images, and Obot would enable it only for authorization filters' containers.
- **Selectors stay fixed.** While an authorization filter is attached, a content filter can't change the method or operation selectors of a request one evaluated. It also can't rewrite a request into one an authorization filter would evaluate, or into one whose selectors are unreadable or differ only by case. Such a request is refused with 403. Obot already refuses a client request that names a protocol or selector field in another case (such as `name` and `Name`) with 400; this now includes a completion's `ref` and `argument`.
- **Audit.** Each authorization adds a `webhookStatuses` entry of type `authorization`: the filter name and ID, `allow`, `deny` or `error`, the evaluation ID, the duration, and `reason_user` as `message`. The request Obot sent, the `reason_admin` and the whole `context` go in a new column, `authorization_contexts`, encoded like the body columns (compressed, and encrypted when encryption is configured). The request includes the MCP request, so it is returned only to readers who may see request bodies. `reason_admin` and `context` are returned to admins and Auditors, but not to read-only admins, whose audit access is limited to metadata.

### Contract examples

The request a filter's tool receives as `message`, for a user calling `get_customer` through a vMCP:

```json
{
  "subject": {
    "type": "user",
    "id": "42",
    "properties": {
      "username": "alice",
      "email": "alice@example.com",
      "groups": ["github/engineering"],
      "roles": ["basic"],
      "authProvider": "github-auth-provider"
    }
  },
  "action": {
    "name": "tools/call",
    "properties": {"tool": "get_customer"}
  },
  "resource": {
    "type": "mcp-server",
    "id": "vmcp1crm",
    "properties": {"runtime": "vmcp", "connectionId": "vmcpi1alice"}
  },
  "context": {
    "version": 1,
    "evaluationId": "24d04ccf-7825-4a26-ae7b-169b309b1643",
    "authority": "https://obot.example.com",
    "request": {
      "jsonrpc": "2.0",
      "id": 7,
      "method": "tools/call",
      "params": {"name": "get_customer", "arguments": {"id": "42"}}
    }
  }
}
```

An MCP tool allows with `{"decision": true}`, and denies with an AuthZEN response whose context explains it:

```json
{
  "decision": false,
  "context": {
    "reason_user": {"en-403": "Accounts in the EU region can only be read by the EU sales team."},
    "reason_admin": "rule crm/eu-data-residency matched user 42",
    "rule": "crm/eu-data-residency"
  }
}
```

The caller then gets HTTP 403, with the request's ID and only `reason_user`:

```json
{
  "jsonrpc": "2.0",
  "id": 7,
  "error": {
    "code": -32001,
    "message": "Request denied by authorization policy: Accounts in the EU region can only be read by the EU sales team."
  }
}
```

The audit entry's `webhookStatuses` gets `{"type": "authorization", "name": "CRM policy", "filterID": "mwv1…", "status": "deny", "message": "Accounts in the EU region…", "evaluationID": "24d04ccf-…", "durationMs": 12, "contextStored": true}`. The request, `reason_admin` and the whole context are stored encrypted beside it.

A webhook filter receives the same request as its POST body, signed in `X-Obot-Signature-256` when the filter has a secret. Any 2xx allows. A 403, or any other non-2xx, denies with the generic message `Request denied by authorization policy`, and the converter's `Webhook returned error: 403 <body>` is recorded as the admin reason.

A tool error, a response without a boolean `decision`, or no answer gives HTTP 503 and `Authorization evaluation unavailable`.

## Rationale

- **The filter model is the contract.** Customers already know how to build, deploy and attach filters, and the controller, credentials, compute accounting and audit log already exist. Calling AuthZEN endpoints from the gateway directly would need its own HTTP client, egress policy, signing, secret storage and per-request credential reads, and couldn't host an MCP tool. The hook runner needs none of that, and it matches the original proposal's "webhook URL or MCP server" transports.
- **AuthZEN in both directions, through the filter model.** Obot doesn't call policy decision points directly. Its request is a valid AuthZEN request, and the tool answers with an AuthZEN response, so a tool wrapping an AuthZEN service passes both through unchanged. Everything else Obot knows goes in `properties` and `context`, so a filter has what it needs without asking Obot again. Authorization filters therefore answer in AuthZEN's shape rather than content filters' `{accept, mutated, message, reason}`: the two stages do different jobs, and a standard is worth more here than one shape for both.
- **Sending tool arguments.** A filter is admin-deployed and trusted with the same messages content filters already receive. Leaving arguments out would push argument-based policies into content filters, which run too late and on every message.
- **Keeping the decision context.** Once an allowed call turns out wrong, explaining it shouldn't depend on the policy service still having its log. Obot stores what it asked and what the filter explained, encrypted, so the audit log can be read without the external system.
- **One stage per filter.** It keeps a filter's audit entries, configuration and UI unambiguous. Two filters on one service cost a second deployment, which is acceptable.

## Consequences

- **Latency.** Every matching request waits on one tool call per authorization filter. Failing closed favors safety over availability.
- **Webhook filters are limited.** They can't give the caller a reason, return a context, be told apart from an outage (both are 403), or point straight at an AuthZEN endpoint. Doing better needs the converter change described above; MCP-server filters have the full contract today.
- **Some AuthZEN implementations still need an adapter.** Keycloak's experimental endpoint needs a bearer token and rejects `action.properties`, which the spec allows.
- **The request is a versioned contract** (`context.version`). Changing a field's meaning needs a new version.
- **Usage counters count admission attempts.** A filter that counts calls also counts requests later rejected by content filters or the upstream server.
- **Callers see `reason_user` without review**, and so does the model of an agent making the call.
- **The subject is always a user.** When agent-owned API keys land, those callers must be `{type: agent}`, which is a new request version.
- **Storage.** Each authorization stores its request, so a request checked by N authorization filters is stored N more times beside the request body. Compression only removes repeats that are close together, so a large, incompressible request costs its size per filter. The decision context has no size limit.
- **Coverage.** Filters only see MCP traffic through the gateway. The Obot API's own endpoints that read a server's prompts and resources directly, such as the UI previews, don't run content or authorization filters.
- **Parsing.** The gateway now parses filtered messages with an exact-case JSON decoder, `github.com/segmentio/encoding/json`, which reads a large request's selectors without copying it. This applies to content-filtered traffic too; the content-filter contract is unchanged.
- **Downgrade.** An Obot version without `stage` would run an authorization filter as a content filter. Delete or disable authorization filters before downgrading.
- **Compatibility.** All API and storage changes are additive: an optional `stage` field, optional `webhookStatuses` fields, and a nullable audit column. Existing filters and audit entries are unchanged.

## References

- Gateway: [`proxy_authorization.go`](../pkg/api/handlers/mcpgateway/proxy_authorization.go), [`proxy_hooks.go`](../pkg/api/handlers/mcpgateway/proxy_hooks.go), [`proxy_audit.go`](../pkg/api/handlers/mcpgateway/proxy_audit.go)
- Hook mapping and runner: [`hooks.go`](../pkg/mcp/hooks.go), [`hookrunner.go`](../pkg/mcp/hookrunner.go), [`backend.go`](../pkg/mcp/backend.go), [`webhookhelper.go`](../pkg/mcp/webhookhelper.go)
- API: [`mcpwebhookvalidation.go`](../apiclient/types/mcpwebhookvalidation.go), [`mcpwebhookvalidation.go`](../pkg/api/handlers/mcpwebhookvalidation.go)
- Audit storage and access: [`mcpauditlog.go`](../pkg/gateway/client/mcpauditlog.go), [`presenter.go`](../pkg/auditlog/presenter.go)
- [Filter documentation: authorization filters](../docs/docs/functionality/filters.md#authorization-filters)
- [MCP audit log body storage ADR](2026-11-12-mcp-audit-log-body-storage.md)
- [Read-Only Admin ADR](2026-11-20-read-only-admin-role.md)
- [AuthZEN Authorization API 1.0](https://openid.net/specs/authorization-api-1_0.html)
- The original design proposal, [AuthZEN authorization hook for MCP requests](https://github.com/obot-platform/obot-design-proposals/pull/23), in the retired proposals repository (never merged)
