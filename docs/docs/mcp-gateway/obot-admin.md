---
title: "Obot Admin MCP server"
description: Add the built-in Obot Admin server to a vMCP so a coding agent can look up catalog entries, users, groups, and vMCPs in your Obot instance.
---

Obot Admin is an MCP server built into Obot. Add it to a vMCP, and a coding agent connected to that vMCP can read your Obot instance's catalog entries, users, groups, and vMCPs. For example, an agent can find the IDs it needs to write a [Git catalog](../configuration/mcp-server-gitops.md) vMCP without you copying them from the UI. See [Author Git catalogs with an agent](../configuration/gitops-agent-workflow.md).

Obot Admin is read-only. It can't change anything in Obot.

## Who can use it {#access}

Obot Admin appears in **MCP Servers** like any other catalog entry. A default access control rule makes it available to Admins and Owners. You can edit that rule like any other, and deleting it revokes access to the entry.

To use Obot Admin, a user needs both of these:

- **A vMCP grant.** A profile of the vMCP must grant the user the Obot Admin component, as for any component. See [Control MCP access](./access.md).
- **An administrative role.** The user's role must be Owner, Admin, Read-Only Admin, or Auditor. Obot checks the user's current role on every request, so a user whose role is lowered loses access right away, even while connected.

An [API key](../functionality/api-keys.md) can use Obot Admin when it may connect to the vMCP. The key's scopes neither raise nor lower the role check: the key's owner must still have one of the roles above.

Obot records every request in the MCP audit log, as it does for any vMCP.

## Connect an agent {#connect}

1. Open **vMCPs** and select **Create vMCP**.
2. Drag **Obot Admin** from the **MCP Servers** panel onto the vMCP. You can add it to a vMCP that has other components.
3. Enter a name and description, then select **Create**.
4. Open **Profiles** and grant the vMCP only to the administrators who should use it.
5. Copy the vMCP's connection URL and add it to your coding agent's MCP settings. On first connection, sign in to Obot. See [Connect AI clients](./connect-clients.md).

To check the setup, ask the agent to list the vMCPs in Obot. The results should include the vMCP you just created.

## What an agent can do {#capabilities}

An agent connected to Obot Admin can search and read:

- **MCP catalog entries** in the default catalog, including each entry's configuration fields and tools.
- **Users**, including their roles and whether they're disabled.
- **Groups** from the configured authentication provider.
- **vMCPs**, including personal ones, with their components, configuration policies, and profiles.

Results include the IDs and references that a [Git catalog](../configuration/mcp-server-gitops.md) vMCP uses, such as a catalog entry's `sourceID::entryKey` or `obot::<id>` reference and the user and group IDs for profile subjects. An agent can therefore write a new vMCP definition, or copy a vMCP built in the UI into Git, without you looking anything up. See [Author Git catalogs with an agent](../configuration/gitops-agent-workflow.md).

An entry synced from a Git source with an `entryKey` is referenced as `sourceID::entryKey`, and any other entry, such as one created in the UI or API, as `obot::<id>`. Entries in Power User workspaces and entries removed from Git that Obot keeps only for running servers have no reference, because a Git vMCP can't use them.

## What an agent can't see {#omitted}

Obot Admin never returns secrets or configuration values:

- **Catalog entries** come with sensitive configuration values blanked.
- **vMCPs** show each configuration field's policy and any Kubernetes secret binding, but never a value. When you copy a vMCP into Git, supply its fixed values again, for example with a secret binding.

## Group search limits {#group-limits}

A group search returns at most 500 groups, so ask for more specific names when you have many groups. If Obot can't list groups from the authentication provider, it falls back to the groups it saw when users signed in, and a group that no user has signed in with is missing. The agent is told when either happens.
