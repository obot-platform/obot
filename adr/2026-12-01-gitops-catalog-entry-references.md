# 2026-12-01: Compose GitOps vMCPs from Obot-managed catalog entries

- **Status:** Accepted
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

## Decision

Allow GitOps vMCPs to compose Obot-managed and Git-sourced entries.

Any MCP server catalog entry in an Obot catalog is eligible to be referenced.
Entries in Power User workspaces are not, because a catalog source's
committers would otherwise be able to expose a Power User's personal servers.
Detached entries, which were removed from their Git source and are kept only
for running servers, are not eligible either.

Follow latest: adopt configuration updates on successful synchronization and
validation even without a Git change. This extends current GitOps update
behavior.
Catalog-synced vMCPs adopt entry configuration only through synchronization,
which checks what Git must provide, such as newly required configuration. The
manual update action only releases outdated snapshots that migrated connections
retain.

Use `mcpServerCatalogEntryKey` with the existing `sourceID::entryKey` syntax.
Reserve `obot` as the source ID for references to Obot-managed entries. The
value after `obot::` is the generated `v1.MCPServerCatalogEntry.ObjectMeta.Name`,
exposed by the API as `types.MCPServerCatalogEntry.Metadata.ID`. Other source
IDs continue to resolve by the Git entry's `entryKey`. The intended agentic and
automated workflows can discover the generated IDs in each environment.

The example uses `entryKey: research` to identify the vMCP definition and
`obot::default-internal-search-k7q9m` to identify its component's catalog entry.

```yaml
type: vmcp
entryKey: research
displayName: Research
components:
  - id: internal-search
    mcpServerCatalogEntryKey: obot::default-internal-search-k7q9m
```

The catalog entry details page has a copy icon for the full `obot::<id>`
reference. The ID is also the path segment after `/mcp-servers/c/` in the
details URL and is available from the API.

Failed synchronization is handled as it already is for GitOps vMCPs: a failed
automatic update, including one caused by a referenced entry that fails to
resolve or validate, leaves the vMCP as last deployed, including its access,
until a sync succeeds, and reports the failure; new vMCPs remain undeployed.
As before, definitions and entries removed from Git are deleted only by a sync
without errors.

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
in Git, as proposed in the original draft. It prevents UI changes to a catalog
entry from affecting a Git-synced vMCP, but also prevents intentional changes
from reaching referencing vMCPs as an administrator might expect. Following
latest propagates those changes automatically on successful synchronization,
matching current expectations in Obot. Pinning was not deemed valuable enough
for the initial implementation: revision management adds complexity and can
leave deployed entries outdated. Optional revision pinning may be considered
separately as a follow-up.

Applying parts of a failed sync was considered: keeping a failing component on
its deployed snapshot while the rest of the Git definition applies, applying
access reductions in Git to the deployed vMCP, and deleting definitions removed
from Git while other parts of the sync fail. These proved too complex to keep
correct across validation failures, version skips, incomplete source reads, and
compute-limit refusals, so failed syncs keep the existing all-or-nothing
behavior.

## Consequences

Catalog edits can change deployments without a Git change. Entry deletion
interrupts all referencing vMCPs. Environment promotion requires local
references; reverting Git alone does not restore earlier catalog configuration.
Values fixed in Git get the same URL template host check as a user's values for
`obot::` components. When the entry's template pins a domain, catalog source
committers cannot send its static configuration or OAuth credential to a host
the entry does not allow. A template whose whole host is a variable, such as
`https://${HOST}/mcp` or `${BASE_URL}/mcp`, lets users choose the host, so it
also lets committers send those secrets to any host. Committers can still expose
the entry to the vMCP's users and set its other configuration.
Because a failed update applies nothing, an access reduction in Git, such as
removing a user from a profile, waits until the whole update succeeds. An entry
edit that breaks validation therefore also holds back unrelated access changes
to every vMCP that references it, and any sync error in the catalog holds back
deleting vMCPs and entries removed from Git.

## References

- [Original draft](https://github.com/obot-platform/obot/pull/8585)
- [vMCP architecture](2026-09-01-virtual-mcps.md)
- [Current GitOps documentation](../docs/docs/configuration/mcp-server-gitops.md#vmcp-definitions)
- [Current snapshot resolution](../pkg/controller/handlers/mcpcatalog/vmcp.go)
