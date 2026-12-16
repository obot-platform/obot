# 2026-12-02: Initial Obot Admin MCP server

- **Status:** Accepted
- **Date:** 2026-12-02
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [#98 · Initial built-in server](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/98)
- [#88 · Obot Admin MCP epic](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/88)
- [#89 · GitOps authoring follow-up](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/89)
- [#81 · Git vMCPs referencing UI/API-created entries](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/81)

## Context

The first release needs to show that a coding agent can connect to Obot and
read catalog metadata through the existing vMCP flow. It also needs to let an
admin's coding agent author a GitOps vMCP definition, with profiles for named
users and groups, without copying IDs from the UI.

## Decision

Run Obot Admin in Obot's process as a built-in vMCP component. A user with
catalog access to it adds it to a vMCP in the Obot UI and gives the vMCP URL to
a coding agent. The agent connects using the existing browser OAuth flow.

The vMCP profile controls access to the component and its tools. The first
release exposes six read-only tools: `search_mcp_catalog_entries`,
`get_mcp_catalog_entry`, `search_users`, `search_groups`, `search_vmcps`, and
`get_vmcp`. Each search takes an optional case-insensitive `query`. Calling any
tool requires both a vMCP grant for the tool and a current role of Admin,
Owner, Read-Only Admin, or auditor. The role is read from the user's stored
role on every call, so an API key's scopes can neither raise nor lower it; as
for any vMCP component, a key reaches the tools when it may connect to the
vMCP. Obot records each call in the existing MCP audit log.

The tools return what an agent needs to write GitOps definitions, and no secret
material:

- Catalog entries use the catalog API's admin view. `get_mcp_catalog_entry`
  returns the manifest as the REST single-entry view does and blanks sensitive
  configuration values. Both catalog tools return a `catalogReference`, the
  `sourceID::entryKey` value a Git vMCP component uses, built as catalog sync
  matches it; an entry without an entry key, or no longer synced from Git
  (such as one detached and kept only for running servers), has none.
- `get_vmcp` returns the full definition without component catalog-entry
  snapshots or any configured value. Each component's `catalogReference` is the
  one catalog sync stored or, for a vMCP built in the UI or API, the reference
  of its catalog entry. It marks fixed policies without a
  `secretBinding` as `valueSuppliedOutOfBand`, because those values must be
  supplied again when the vMCP is copied into Git.
- `search_users` returns each user's role names, which match `obotGroup`
  subject IDs.
- `search_groups` searches the configured auth provider, resolved from server
  state with its group-ID prefix rather than from the caller, whose provider
  details may not survive the vMCP hop. It returns at most 500 groups and
  reports `truncated` when the result may be incomplete and `degraded` when the
  provider could not be listed and only groups seen at past sign-ins are
  included.

### Catalog discovery and storage

After setting up the default MCP catalog, the elected controller ensures that
one Obot-owned `MCPServerCatalogEntry` exists in it under a reserved, stable ID.
Startup creates the entry when it is missing and otherwise updates its manifest
to match the running release. The entry is non-editable and has no source URL,
so catalog sync leaves it alone and no admin changes are lost.

An access control rule governs the entry like any other catalog entry. The
controller also creates a default rule in the default catalog that grants the
entry to the Obot Admin group, which includes Admins and Owners. Admins can edit
the rule like any other. Startup creates it only with a new entry, so deleting
the rule revokes access.

The vMCP designer discovers the entry through its existing catalog API for
users the rules grant it to. Adding it uses the existing vMCP component
snapshot and drift detection paths, and the existing access pruner removes it
from personal vMCPs whose owner loses access.

### Gateway dispatch

Each Obot process constructs one Admin MCP handler when its MCP gateway starts.
The gateway dispatches to it directly on the existing component route after
checking the signed vMCP loopback and component membership. It passes the
authenticated caller to the handler so each tool can enforce its own access
policy. Clients connect to the vMCP's existing URL.

The built-in handler uses stateless Streamable HTTP with JSON responses. The
tools reuse REST code where it exists, shared through `pkg/api/operations`: the
catalog query and entry visibility, the admin user view, and the catalog-entry
manifest normalization. Reads only the tools need live in `pkg/adminmcp`. The
enclosing vMCP owns the coding agent's MCP session and event streams.

## Rationale

Reusing vMCPs preserves the existing access and audit model. A separate public
endpoint would duplicate those controls, and a separate deployment would add
infrastructure and credential handling. The catalog operation's independent
role check prevents a broad vMCP grant from conferring administrative access.

A default access control rule keeps one access model for every catalog entry.
Users who can read an entry can add it to a vMCP they manage, and admins adjust
access through the existing rules UI instead of a role check unique to this
entry.

A stored entry lets the designer, snapshot loader, and drift detector resolve
the same catalog record through their existing lookups.

## Consequences

Obot Admin exposes tools for administering the Obot instance. When Obot
introduces tools for users to work with their own resources, expose them through
a separate built-in catalog entry named Obot. The two entries can share the
in-process MCP implementation while each declares which tools it advertises.
This gives vMCP builders a clear choice of tool sets and lets them add both
components when they need both. Each tool checks the authenticated caller's
permissions for its operation.

The component shares Obot's process and privileges. Administrators choose
which vMCPs contain it. Automatic vMCP provisioning, additional authentication
modes, write tools, and Git references to catalog entries created through the
UI or API are outside this release. #8712 adds `obot::<entry-id>` references
for those entries; once both changes ship, the catalog tools and `get_vmcp`
return that form for them.

## References

- [vMCP architecture](2026-09-01-virtual-mcps.md)
- [Draft implementation reference · #8580](https://github.com/obot-platform/obot/pull/8580)
