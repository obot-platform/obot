# CLAUDE.md

This file provides guidance to AI agents when working with code in this repository.

## Project Overview

Obot is an open source AI governance platform with the following features:

- MCP registry
- MCP server hosting and management
- LLM gateway and audit logs
- Agent Skills registry
- Device Management for scanning, auditing, and enforcing policies on local AI agents

## Tech Stack

- **Backend**: Go with PostgreSQL (pgx), MCP protocol (`github.com/modelcontextprotocol/go-sdk`), Kubernetes client libraries
- **Frontend**: SvelteKit 5 with Vite, Tailwind CSS 4, TypeScript, CodeMirror 6, Milkdown (markdown editor)
- **Documentation**: Docusaurus 3 (in `/docs`)

## Bifrost Dependency Updates

Gateway configuration persists Bifrost-shaped JSON. When updating or reviewing any
`github.com/maximhq/bifrost/*` dependency, including Dependabot PRs, follow the
[storage compatibility guidance](adr/2026-11-03-resource-backed-llm-configuration.md#bifrost-upgrade-compatibility).
Record the compatibility assessment and any required migration in the PR;
passing compilation and existing tests alone does not establish compatibility
with previously stored configuration.

## Common Commands

### Development
```bash
make dev              # Run full dev environment (Go server + SvelteKit UI) with hot reload
make dev-open         # Same as above, but opens browser automatically
```

### Building
```bash
make build            # Build Go binary to bin/obot
make ui               # Build user UI (both browser and Node targets)
make all              # Build UI + Go binary
```

### Testing
```bash
make test             # Run all Go tests (excludes integration tests)
make test-integration # Run integration tests
```

### Linting & Formatting
```bash
make lint             # Run Go linters (golangci-lint)
make tidy             # Tidy Go modules
make validate-go-code # Run tidy, generate, lint, and check for uncommitted changes
```

### UI Development (in ui/user/)
```bash
pnpm install          # Install dependencies
pnpm run dev          # Start dev server
pnpm run check        # TypeScript type checking
pnpm run lint         # ESLint + Prettier check
pnpm run format       # Auto-format code
pnpm run ci           # Run format, lint, and check
pnpm run test         # Run UI integration tests
```

### UI Internationalization (in ui/user/)
The UI uses Paraglide JS. Each feature area has a catalog in `messages/<area>/{en,ja,ko,zh-CN}.json` (the shell uses `messages/{locale}.json`), and keys are prefixed with the area name. Add new user-facing strings to `en.json` and every other locale file of the area, then render them with `import { m } from '$lib/i18n'` and `m.some_key()`. Messages compile into `src/lib/paraglide` (generated, git-ignored). Run `pnpm run i18n:compile` to regenerate them outside the dev server.

### Documentation (in docs/)
```bash
make serve-docs       # Start local docs server
```
When reviewing changes under docs/, read and follow docs/REVIEW.md. These rules apply only to documentation changes.

## Design and Architecture Decisions

Follow [`adr/README.md`](adr/README.md). Do not open new proposals in the retired `obot-design-proposals` repository.

- Design significant or architecturally important changes first: open a pull request that adds only an ADR with status `Proposed`. A merged `Proposed` ADR is the signal that implementation may proceed. The implementation pull request sets it to `Accepted` and updates it to match what shipped.
- If implementation must differ materially from a merged `Proposed` ADR, stop and revise that ADR in its own pull request for review rather than documenting the change only in the implementation pull request.
- Smaller decisions worth recording do not need a separate design review. Agree on the decision with the developer during implementation and include the ADR, with status `Accepted`, in the implementation pull request.

## Pull Requests and Issues

- Never push a branch to `obot-platform/obot` or open a pull request from a branch there. Push the branch to the author's own fork (for example, `github.com/<user>/obot`) and open the pull request from it (`gh pr create --repo obot-platform/obot --head <user>:<branch>`).
- When a pull request addresses an issue, reference the issue in the PR description (for example, "Addresses #123").
- Never use a GitHub closing keyword (`close`, `closes`, `closed`, `fix`, `fixes`, `fixed`, `resolve`, `resolves`, `resolved`) followed by an issue reference in PR descriptions or commit messages. Issues are not closed on merge: they move to the Testing column of the project board, and QA verifies them before they are closed.

## Architecture

### Entry Points

- `main.go` - Application entry, delegates to CLI
- `pkg/cli/server.go` - Server command, initializes services and starts HTTP server
- `pkg/server/server.go` - HTTP server setup, CORS, middleware

### Directory Structure

- `/pkg` - Core Go packages
  - `api/` - REST API implementation with handlers in `api/handlers/`
  - `controller/` - Kubernetes-style controllers and data handlers
  - `mcp/` - MCP protocol implementation (Docker and Kubernetes runners)
  - `storage/` - CRD-style storage layer with resource types in `apis/obot.obot.ai/v1/`
  - `gateway/` - APIs whose primary responsibility is to access or store types directly in the database with GORM
  - `services/` - Dependency injection container (`config.go` has all service dependencies)
  - `cli/` - CLI command implementations
  - `auth/`, `oauth/`, `jwt/` - Authentication/authorization
- `/ui/user` - SvelteKit user-facing application
  - `src/lib/components/` - Reusable Svelte components organized by feature
  - `src/lib/services/` - HTTP client and API interaction logic
  - `src/routes/` - SvelteKit file-based routing
  - `src/tests/` - Mock data and helpers for testing via vitest-browser-svelte
- `/apiclient` - Go module for API client code
- `/logger` - Go module for logging utilities
- `/tools` - Development scripts (`dev.sh`, `devmode-kubeconfig`)
- `/chart` - Helm chart for Kubernetes deployment

### MCP Server Types and Runtimes

External user connections must go through a virtual MCP server (vMCP). Direct user connections to individual MCP servers are not supported. Internal vMCP-to-component connections are implementation details, not a standalone user connection or login flow.

**Server Types:**
- **Single-user**: No multitenancy - Obot deploys an instance per user. Stored as `MCPServerCatalogEntry` with runtime `npx`, `uvx`, or `containerized`
- **Multi-user**: Supports multitenancy - one instance for all users. Stored as `MCPServer`
- **Remote**: Runs outside Obot. Stored as `MCPServerCatalogEntry` with runtime `remote`
- **Composite**: Points to tools from multiple other servers. Stored as `MCPServerCatalogEntry` with runtime `composite`

**Runtimes:**
- `npx`: NPM package (STDIO transport only)
- `uvx`: PyPI package (STDIO transport only)
- `containerized`: Docker container image (HTTP transport)
- `remote`: Hosted MCP server elsewhere (HTTP transport)
- `composite`: Pointer to tools from multiple servers

**Key Concepts:**
- `MCPServerCatalogEntry` - Server template/configuration that can be instantiated
- `MCPServer` - Fully configured and running server
- `MCPServerInstance` - Individual user's connection to a multi-user server (for auditing)
- All admin-configured servers belong to the `default` MCPCatalog

### MCP Registry API

Obot serves the MCP Registry API (open standard) at `/v0.1` routes.

### Obot Chat

Users create Projects (configurations of MCP servers) and can add any MCPServers/MCPServerCatalogEntries they have access to. Each project supports multiple chat threads.

### Power User Workspaces

Users with Power User role (or higher) have their own PowerUserWorkspace for creating/managing personal MCP servers. Power User Plus can also grant access to others via AccessControlRules.

### API Structure

REST API handlers are in `/pkg/api/handlers/`. Each handler file corresponds to a resource type (agents, assistants, threads, credentials, etc.). The API server runs on port 8080 by default.

## Generated Go Code

Do not edit generated Go files by hand, such as `zz_generated.*.go` and `pkg/storage/openapi/generated/openapi_generated.go`. After changing the types they are generated from (for example, in `pkg/storage/apis/obot.obot.ai/v1/` or `apiclient/types/`), run `go generate` from the repository root (or `make generate`) to regenerate them.

## Go Testing Conventions

- In table-driven tests, initialize struct fields using field names (not positional literals), with each field on its own line.

## Go Linting Configuration

Uses golangci-lint (version pinned by `GOLANGCI_LINT_VERSION` in the Makefile) with these linters enabled: errcheck, govet, ineffassign, revive, staticcheck, thelper, unused, whitespace. Formatters: goimports.

## Module Structure

Main module with local sub-modules:
- `github.com/obot-platform/obot` (main)
- `github.com/obot-platform/obot/apiclient` → `./apiclient`
- `github.com/obot-platform/obot/logger` → `./logger`
