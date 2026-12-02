# 2026-12-02: Initial Obot Admin MCP server

- **Status:** Proposed
- **Date:** 2026-12-02
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [#98 · Initial built-in server](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/98)
- [#88 · Obot Admin MCP epic](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/88)
- [#89 · GitOps authoring follow-up](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/89)

## Context

The first release needs to show that a coding agent can connect to Obot and
read catalog metadata through the existing vMCP flow.

## Decision

Run Obot Admin in Obot's process as a built-in vMCP component. An Admin or Owner
adds it to a vMCP in the Obot UI and gives the vMCP URL to a coding agent. The
agent connects using the existing browser OAuth flow.

The component requires the caller's current Admin or Owner role independently
of the vMCP's profile grants. It exposes one read-only tool that lists MCP
catalog entries. Obot records the tool call in the existing vMCP MCP audit log.

### Catalog discovery and storage

After setting up the default MCP catalog, the elected controller ensures that
one Obot-owned `MCPServerCatalogEntry` exists in it under a reserved, stable ID.
Startup creates the entry only when it is missing. The entry is non-editable and
has no source URL, so catalog sync leaves it alone.

The vMCP designer discovers the entry through its existing catalog API for
Admins and Owners. Adding it uses the existing vMCP component snapshot and
drift detection paths.

### Gateway dispatch

Each Obot process constructs one Admin MCP handler when its MCP gateway starts.
The gateway dispatches to it directly on the existing component route after
checking the signed vMCP loopback, component membership, and the caller's
current Admin or Owner role. The outer vMCP applies its tool grants and records
the call in the MCP audit log. Clients connect to the vMCP's existing URL.

The built-in handler uses stateless Streamable HTTP with JSON responses. Each
tool call reads current catalog metadata from shared Obot storage. The enclosing
vMCP owns the coding agent's MCP session and event streams.

## Rationale

Reusing vMCPs preserves the existing access and audit model. A separate public
endpoint would duplicate those controls, and a separate deployment would add
infrastructure and credential handling. The independent role check prevents
a broad vMCP grant from conferring administrative access.

A stored entry lets the designer, snapshot loader, and drift detector resolve
the same catalog record through their existing lookups.

## Consequences

The component shares Obot's process and privileges. Administrators choose
which vMCPs contain it. Changes to the seeded metadata in a future release
require an explicit update to the stored entry. Automatic vMCP provisioning,
additional authentication modes, and GitOps authoring are outside this release.

## References

- [vMCP architecture](2026-09-01-virtual-mcps.md)
- [Draft implementation reference · #8580](https://github.com/obot-platform/obot/pull/8580)
