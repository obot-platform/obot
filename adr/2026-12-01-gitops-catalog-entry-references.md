# 2026-12-01: Compose GitOps vMCPs from Obot-managed catalog entries

- **Status:** Proposed
- **Date:** 2026-12-01
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [#81: Reference UI/API-created entries from GitOps vMCPs](https://github.com/obot-platform/field-issues-CONFIDENTIAL/issues/81)

## Context

GitOps vMCPs currently reference Git-sourced entries by key within the same
catalog. Issue #81 requests reuse of UI/API-created entries, including
Terraform-provisioned entries, without duplicating their definitions in Git.

Current sync rebuilds component snapshots from catalog sources even when the
vMCP definition is unchanged.

The [original draft](https://github.com/obot-platform/obot/pull/8585) informed
this proposal.

## Proposed decision

Allow GitOps vMCPs to compose Obot-managed and Git-sourced entries.

Any MCP server catalog entry in Obot is eligible to be referenced.

Follow latest: adopt configuration updates on successful synchronization and
validation even without a Git change. This extends current GitOps update
behavior.

Reference `v1.MCPServerCatalogEntry.ObjectMeta.Name`, exposed by the API as
`types.MCPServerCatalogEntry.Metadata.ID` and used by
`types.VMCPComponent.MCPServerCatalogEntryID`. This is a generated resource
name, derived from the catalog and entry name for UI/API-created entries, rather
than the manifest's `EntryKey` or display name. Each environment supplies its
own references. Preserve existing key-based references without adding portable
aliases. Non-portable IDs are an acceptable tradeoff because the intended
agentic and automated workflows can discover each environment's references.

Consider a copy-ID button on the catalog entry details page so administrators
can obtain the reference without extracting it from the URL.

Failed automatic updates retain the last working snapshot and report the
failure; new vMCPs remain undeployed. Valid access reductions and confirmed Git
removal of definitions or components still apply despite update failures.
Confirm removals from successful, sufficiently complete source reads; failed or
incomplete reads do not establish deletion.

Confirmed entry deletion makes the entire referencing vMCP unavailable. Retain
configuration for repair and report the missing source through existing status
fields, but reject connections and tool calls.

## Rationale and alternatives

Reuse avoids duplicate definitions and credential ownership. Following latest
matches current GitOps behavior. Moving all entries into Git defeats #81.
Portable aliases add mappings to maintain. Stopping on deletion respects
administrator intent; partial service or orphaned snapshots would obscure that
intent.

Revision pinning was considered to tie deployments to configurations reviewed
in Git, as proposed in the original draft. It was not deemed valuable enough
for the initial implementation: revision management adds complexity and can
leave deployed entries outdated. All references follow latest.

## Consequences

Catalog edits can change deployments without a Git change. Entry deletion
interrupts all referencing vMCPs. Environment promotion requires local
references; reverting Git alone does not restore earlier catalog configuration.

## References

- [Original draft](https://github.com/obot-platform/obot/pull/8585)
- [vMCP architecture](2026-09-01-virtual-mcps.md)
- [Current GitOps documentation](../docs/docs/configuration/mcp-server-gitops.md#vmcp-definitions)
- [Current snapshot resolution](../pkg/controller/handlers/mcpcatalog/vmcp.go)
