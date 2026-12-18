---
title: "Author Git catalogs with an agent"
description: Use a coding agent connected to Obot Admin to write, validate, and publish vMCP definitions in a Git catalog source.
---

A [Git catalog](./mcp-server-gitops.md) vMCP refers to catalog entries, users, and groups by ID. A coding agent connected to the built-in [Obot Admin](../mcp-gateway/obot-admin.md) server can look up those IDs itself, so you can describe the vMCP you want and have the agent write the YAML.

This page walks through creating a vMCP definition and copying an existing vMCP into Git.

## Before you begin

- **Use an administrative account.** Obot Admin's tools require the Owner, Admin, Read-Only Admin, or Auditor role. See [Who can use it](../mcp-gateway/obot-admin.md#access).
- **Connect your coding agent to a vMCP with Obot Admin.** See [Connect an agent](../mcp-gateway/obot-admin.md#connect).
- **Have a checkout of your catalog repository.** Its URL must already be a catalog source in Obot. See [Adding a Git Source URL](./mcp-server-gitops.md#adding-a-git-source-url).
- **Install the Obot CLI** to validate the result with `obot mcp validate-catalog`.

## Write a new vMCP {#new-vmcp}

1. **Describe the vMCP.** In the catalog repository, ask the agent for what you want. For example:

   > Add a vMCP named Engineering Tools to this catalog with the GitHub and Sentry servers. Give the Platform Engineering group all tools and give alice@example.com only the read-only GitHub tools.

2. **Let the agent look up IDs.** The agent searches Obot for the catalog entries, users, and groups you named, and fills in:

   - each component's `mcpServerCatalogEntryKey`, with the entry's `sourceID::entryKey` reference, or `obot::<id>` for an entry created in the UI or API;
   - each profile's allowed tools, from the tools the entry provides;
   - each profile's `subjects`, with user and group IDs, or role names as `obotGroup` subjects.

   An `obot::` reference can name any entry in Obot without an access check, so anyone who can push to the catalog source can expose that entry's configuration and OAuth credentials to the vMCP's users. Review these references before you commit them. See [vMCP definitions](./mcp-server-gitops.md#vmcp-definitions). Entries in Power User workspaces, and entries removed from Git that Obot keeps only for running servers, can't be referenced. The agent tells you when it finds one.

   The result looks like this:

   ```yaml
   type: vmcp
   entryKey: engineering-tools
   displayName: Engineering Tools
   components:
     - id: github
       name: GitHub
       mcpServerCatalogEntryKey: github.com/example/catalog::github
     - id: sentry
       name: Sentry
       mcpServerCatalogEntryKey: obot::default-sentry-f0fce749
   profiles:
     - id: platform-engineering
       name: Platform Engineering
       subjects:
         - type: group
           id: "<Platform Engineering group ID>"
       vmcpPermissions:
         allowedComponents:
           github:
             allowedTools: null
           sentry:
             allowedTools: null
     - id: alice
       name: Alice
       subjects:
         - type: user
           id: "<alice@example.com user ID>"
       vmcpPermissions:
         allowedComponents:
           github:
             allowedTools: [get_issue, list_pull_requests]
   ```

3. **Review the definition.** Check that each subject is the user or group you meant. Names aren't unique, so ask the agent which email address or group name each ID belongs to. A group that no user has signed in with may be missing when Obot can't reach the authentication provider. See [Group search limits](../mcp-gateway/obot-admin.md#group-limits).

4. **Validate it.**

   ```bash
   obot mcp validate-catalog .
   ```

5. **Commit and push**, then let Obot sync the source. To sync right away, select **Sync** on **Admin → MCP Servers**.

6. **Confirm the result.** Ask the agent to find the new vMCP in Obot. It should be reported as managed from Git.

## Copy a vMCP from the UI into Git {#copy-vmcp}

To manage a vMCP that was built in the UI from Git instead, ask the agent to copy it:

> Copy the Support Tools vMCP into this catalog as a Git vMCP.

The agent reads the vMCP's components, configuration policies, and profiles from Obot and writes them in the form a Git vMCP uses.

Before you commit the copy:

- **Supply configuration values again.** Obot Admin never returns configuration values, so a field with a fixed value stored in Obot has no value in the copy. The agent can list these fields for you. Give each a `value` or, for a sensitive value on the Kubernetes backend, a `secretBinding`; a remote server supports bindings only for headers. See [vMCP definitions](./mcp-server-gitops.md#vmcp-definitions).
- **Check component references.** Components whose entries were created in the UI or API are copied as `obot::<id>` references. Review them as for a [new vMCP](#new-vmcp).
- **Decide what happens to the original.** Sync creates the Git vMCP as a new vMCP, with its own connection URL. The vMCP built in the UI keeps working until you delete it, and users must reconnect to the new one.

Validate, commit, and sync as for a [new vMCP](#new-vmcp).
