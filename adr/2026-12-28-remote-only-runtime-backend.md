# 2026-12-28: Remote-only MCP runtime backend

- **Status:** Accepted
- **Date:** 2026-12-28
- **Supersedes:** None
- **Superseded by:** None

## Related issues

- [#8736](https://github.com/obot-platform/obot/issues/8736)

## Context

Obot always started a Docker or Kubernetes runtime backend, even for installations that only proxy remote MCP servers and vMCPs. The Docker backend needs the Docker socket, which gives a gateway host-level access it does not use.

## Decision

`OBOT_SERVER_MCPRUNTIME_BACKEND=none` selects a runtime backend that runs no workloads and creates no Docker or Kubernetes client.

- Remote, vMCP, and builtin runtimes work as with the other backends. Obot's own URLs, such as vMCP component and filter loopbacks, are rewritten to `http://localhost:<listen port>`, and only that address is allowed past the internal egress policy.
- Hosted runtimes (npx, uvx, containerized, OpenAPI) are rejected with a remote-only error where they enter: catalog entries, vMCP components, system MCP servers, and filters. Disabled system servers and filters are accepted, so an existing installation can turn them off.
- Catalog sync does not add hosted entries, and Git vMCPs that use them are left out, as for version-skipped entries. Hosted entries already stored are kept unchanged, so switching back restores them. The catalog status records the count per source in `skippedHostedEntries`.
- The UI reads the backend from the version endpoint (`engine: "none"`). It hides hosted creation paths and marks stored hosted entries unavailable.

## Rationale

- A backend behind the existing `backend` interface keeps the Docker and Kubernetes paths unchanged, and every new check applies only when the backend is `none`.
- Rejecting hosted runtimes where they enter gives a clear error up front, instead of a deployment failure when a user connects.
- Keeping stored hosted entries during sync, rather than deleting them, makes the switch reversible without losing tunnel assignments or access rules.

## Consequences

- Each new hosted entry point must call `mcp.ErrHostedRuntimeUnavailable`, and each new UI creation path must check `engine === 'none'`.
- Hosted servers and filters from before a switch keep failing to deploy until an administrator disables or deletes them.
- The backend can't run anything itself, so any future feature that needs a workload must be unavailable in this mode.

## References

- [`pkg/mcp/none.go`](../pkg/mcp/none.go)
- [`OBOT_SERVER_MCPRUNTIME_BACKEND`](../docs/docs/configuration/server-configuration.md#obot_server_mcpruntime_backend)
- [Remote-only mode](../docs/docs/installation/docker-deployment.md#remote-only-mode)
