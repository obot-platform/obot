# 2026-12-10: Obot Admin lookups for GitOps vMCP authoring

- **Status:** Accepted
- **Date:** 2026-12-10
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [#89 · GitOps authoring follow-up](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/89)
- [#88 · Obot Admin MCP epic](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/88)
- [#81 · Git vMCPs referencing UI/API-created entries](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/81)

## Context

A coding agent writing a Git-synced vMCP definition needs to resolve names to
Obot data: catalog entries to reference, and the users and groups to grant
access. The first Obot Admin release could only list catalog entries.

## Decision

Obot Admin exposes six read-only tools: `search_mcp_catalog_entries`,
`get_mcp_catalog_entry`, `search_users`, `search_groups`, `search_vmcps`, and
`get_vmcp`. Each `search_*` tool takes an optional case-insensitive `query`
instead of a separate list tool, and each `get_*` tool returns full details. No
tool exposes pagination. Every tool requires the caller's stored role to have
administrative read access, as in the first release.

- `get_mcp_catalog_entry` blanks sensitive configuration values.
- `get_vmcp` omits the component catalog-entry snapshot and every policy value.
  It marks fixed policies without a `secretBinding` as
  `valueSuppliedOutOfBand`; a Secret-backed fixed policy copies into Git as is.
- `search_users` returns each user's role names, including implied roles, which
  match `obotGroup` subject IDs. The REST admin user view moved to
  `operations.AdminUserView` and both paths share it.
- `search_groups` resolves the single configured auth provider from server
  state, not from the caller, because the caller's auth-provider details may not
  survive the vMCP hop. It pages through the provider internally up to 500
  groups, stops on an empty or repeated page, and reports `truncated` when it
  hits the cap. It attaches the provider's group-ID prefix so live groups pass
  the gateway's validation, reports `degraded` when the gateway fell back to
  groups seen at past sign-ins, and fails if the provider restarts the listing.
  Once the gateway falls back, it stops paging and marks the result truncated,
  so a failing provider costs at most one timeout.

Each tool calls a function in `pkg/api/operations` that performs the admin
check. The admin user view and the catalog-entry manifest normalization
(extracted `${VAR}` config items, OpenAPI schema omitted) are shared with the
REST handlers. The REST group and vMCP handlers keep their own reads; sharing
those is a possible follow-up.

`search_vmcps` cannot return a vMCP's `entryKey`: Git sync hashes it into the
object name and does not store it (`pkg/controller/handlers/mcpcatalog`). The
agent finds it in the repository.

## Rationale

Shared operations keep one set of permission and visibility rules. The
alternatives were a loopback to the REST API, which adds a network hop and a
second credential path, and direct storage reads in `pkg/adminmcp`, which would
duplicate the rules.

Search with an optional query keeps responses small without exposing
pagination to the agent. Withholding secret and policy values means a vMCP
definition read cannot leak credentials into an agent's context.

## Consequences

Git references to entries created in the UI or API wait on #81, which defines
the reference format. The lookups already return each entry's Obot ID. Write
tools, a guided authoring skill, and a validation tool are deferred. A provider
with more than 500 matching groups needs a narrower `query`.

## References

- [Initial Obot Admin MCP server](2026-12-02-obot-admin-mcp.md)
- [vMCP architecture](2026-09-01-virtual-mcps.md)
