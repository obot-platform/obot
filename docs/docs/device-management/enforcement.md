---
title: "Policy enforcement"
---

## Tool call enforcement {#tool-call-enforcement}

Tool call enforcement controls which tool calls Claude Code, Codex, Cursor, and Kiro may run on enrolled devices. Before a supported client runs a tool, Obot Sentry checks it against the allowlist for the device configuration. A call runs only when an allow rule matches it.

:::note
Tool call enforcement is experimental.
:::

### What enforcement does {#what-enforcement-does}

Enforcement keeps local AI clients on the MCP servers and tools you approve. It blocks the common ways an unapproved server ends up in use, such as a server copied from a blog post, a repository that ships its own `.mcp.json`, or a mistyped package name. Every allow and block is recorded, so you can see which servers people try to use and approve the ones they need.

Obot Sentry runs on the user's device and works from each client's own configuration, so enforcement has limits that a determined user can work around. Read [Limitations](#limitations) before you roll it out. When you need controls that the user can't change, run agents and MCP servers on infrastructure Obot manages instead; see [Strengthen enforcement](#strengthen-enforcement).

### Fail-closed behavior and client support {#fail-closed-behavior}

Enforcement fails closed. A call is blocked when:

- No allow rule matches it.
- Obot Sentry cannot identify the MCP server targeted by the call.
- Obot cannot be reached or does not return a decision in time. Obot Sentry allows the whole check 5 seconds. If the check takes longer, Obot Sentry blocks the call 2 seconds later and does not wait for the client's own hook timeout.
- The device is not enrolled.

Local tool call auditing for Visual Studio Code continues to work, but Visual Studio Code does not currently support enforcement.

:::important
Kiro runs hooks only in folders the user has trusted. In an untrusted folder, Kiro still runs the agent and asks the user to approve each tool call, but Obot Sentry neither checks nor audits those calls. The same is true in a window with no folder open. Kiro also reads trust only when it starts, so a folder the user trusts afterward stays unchecked until Kiro is restarted.

Cover this in your MDM:

- Decide how to handle workspace trust. Setting Kiro's `security.workspace.trust.enabled` to `false` treats every folder as trusted, so the hooks always run, but it also turns off Kiro's protection against untrusted repositories, and users can change it back. Obot Sentry does not change this setting.
- Tell users to restart Kiro after they trust a new folder.

A user who turns off an Obot Sentry hook in Kiro's Agent Hooks panel only does so until Obot Sentry next checks its hooks, which turns it back on. See [Hook check interval](./enroll.md#settings-and-updates).

The Kiro CLI runs these hooks only on its v3 agent engine. Sessions on the v2 engine are neither checked nor audited. Recent CLI versions use v3 for interactive sessions by default, but use v2 for `--no-interactive` or piped sessions, when resuming a v2 session, or when the user chooses it with `--v2` or the `chat.agentEngine` setting. Obot Sentry does not change the engine setting. If you set `chat.agentEngine` to `v3` through your MDM, users can still choose v2 for a single session with `--v2`.
:::

:::important
Obot Sentry installs Claude Code's hooks in Claude Code's [managed settings](https://code.claude.com/docs/en/settings) file: `/Library/Application Support/ClaudeCode/managed-settings.json` on macOS and `C:\Program Files\ClaudeCode\managed-settings.json` on Windows.

Claude Code ranks its managed settings sources from highest to lowest:

1. A policy helper, which is a program an administrator configures to supply settings.
2. Server-managed settings.
3. An MDM policy. This is the `com.anthropic.claudecode` preference domain on macOS and `HKLM\SOFTWARE\Policies\ClaudeCode` on Windows.
4. The managed settings file and its `managed-settings.d` folder.

By default, Claude Code uses only the highest source that contains a setting other than `managedSourcesBehavior`. If a device receives a higher source, Claude Code ignores the managed settings file, including Obot Sentry's hooks. Obot Sentry then neither checks nor audits Claude Code calls on that device. Obot Sentry doesn't detect this and still reports the hooks as installed. To see which sources a device has, start Claude Code with `--debug-file <path>`. Then check the log for `MDM settings found` and `Remote settings`.

If your organization deploys a higher source, set `managedSourcesBehavior` to `merge` in the highest source that contains other settings. Claude Code then also applies the managed settings file. With `merge`, these rules apply:

- A higher source can't undo the plugin settings described below. It can still turn the hooks off with `"disableAllHooks": true`, so don't set that in any managed source.
- Obot Sentry reads MCP servers from the managed settings file and not from higher sources. It blocks calls to a server that only a higher source defines.
- If a higher source and the managed settings file define a server under the same name, Claude Code runs the higher source's definition and Obot Sentry checks the file's definition. Don't define a server under the same name in both.
- Server-managed settings follow the claude.ai organization the user signs in to. A user who signs in to another organization can receive settings that replace the managed settings file. To prevent this, set `forceLoginOrgUUID` in the highest source you deploy on the device. Setting it only in server-managed settings doesn't help.

When enforcement is on, Obot Sentry writes two settings to the managed settings file. It sets `disableSideloadFlags` to `true`, and it adds `{"source": "skills-dir"}` to `blockedMarketplaces`. If someone removes either setting, Obot Sentry puts it back.

These settings stop Claude Code from loading plugins from `.claude/skills` folders and from loading plugins for a single session. The single-session plugins come from `--plugin-dir`, `--plugin-url`, `CLAUDE_CODE_PLUGIN_DIRS`, and the Agent SDK. Without these settings, such a plugin can run in place of an installed plugin with the same name. `disableSideloadFlags` also makes Claude Code refuse `--agents` and `--mcp-config`.

Obot Sentry replaces an existing `disableSideloadFlags` value, including `false`. It keeps any `blockedMarketplaces` entries you added. Turning enforcement off or uninstalling Obot Sentry leaves both settings in place, because Obot Sentry can't tell whether an administrator set them. To allow those plugins and flags again, remove both settings from the managed settings file.

Enforcement of Claude Code MCP calls requires Claude Code 2.1.274 or later. That is the first release whose hooks report which configured server a call targets. Obot Sentry blocks every MCP tool call from earlier releases. Calls to Claude Code's own tools are unaffected.

Earlier Obot Sentry releases installed Claude Code's hooks in the user's `~/.claude/settings.json`. Upgraded devices remove those hooks the next time Obot Sentry installs hooks, and keep any hooks the user added there.
:::

### How Obot Sentry identifies the MCP server {#how-servers-are-identified}

When a client calls an MCP tool, its hook reports the tool name and the name the server is configured under. It does not report the URL, package, or command behind that name. Obot Sentry works that out by reading the client's MCP configuration files the same way the client does, and then checks the result against the allowlist.

For Claude Code, the hook also reports the scope Claude Code loaded the server from. Obot Sentry reads only that scope and matches the server name exactly.

| Scope | Where Obot Sentry reads the server |
|-------|------------------------------------|
| User | The user's servers in `~/.claude.json`. |
| Local | The per-project servers in `~/.claude.json` for the project Claude Code was started in. |
| Project | `.mcp.json` files in the folder Claude Code was started in and each folder above it. A file in a deeper folder takes precedence. |
| Plugin | Installed plugins, and plugins synced from the user's claude.ai account. |
| Enterprise | The managed MCP configuration file, `managed-mcp.json`. |
| Managed | `managedMcpServers` in the managed settings files. |
| claude.ai | Nothing. Obot Sentry identifies a claude.ai connector by its display name. |

If `~/.claude/.config.json` exists, Claude Code reads user and local servers from it instead of `~/.claude.json`, and so does Obot Sentry.

Obot Sentry can't identify these Claude Code MCP calls, so it blocks them:

- Calls from Claude Code releases before 2.1.274.
- Calls to servers passed with `--mcp-config`, registered by an Agent SDK app, or defined in an agent definition. [Built-in servers](#allow-rules) are the exception.
- Calls to claude.ai connectors in the Claude desktop app. The desktop app gives Claude Code each connector under a generated ID, not its name, so a connector allow rule can't match it. In the Claude Code CLI, Obot Sentry identifies the same connectors by name.
- Calls to plugin servers when the managed settings files don't set `disableSideloadFlags` and the `skills-dir` entry in `blockedMarketplaces`. Obot Sentry sets both when enforcement is on.
- Calls to a plugin server that two installations of the plugin define differently. A copy of the plugin synced from claude.ai counts as an installation.
- Calls to plugin servers when a plugin file exists but Obot Sentry can't read it.
- Calls to user and local servers when `CLAUDE_CONFIG_DIR` is set. Claude Code's settings can change this variable for its hooks after Claude Code has read its user and local servers from another directory. Obot Sentry then can't tell which `.claude.json` defined the server. Obot Sentry still reads plugin servers from `$CLAUDE_CONFIG_DIR/plugins`. Project, enterprise, and managed servers and claude.ai connectors are unaffected.
- All MCP calls from a session whose `CLAUDE_CONFIG_DIR` is a relative path or empty. Claude Code resolves a relative path against the folder it was started in, and Obot Sentry can't determine that folder.
- Calls to a server with a `${VAR}` reference in one of these places: its URL before any `?` or `#`, its command, its `npx` or `uvx` arguments up to and including the package, or the name of an `env` variable. Claude Code expands these references from its own environment when it loads the server, and Obot Sentry can't see those values. Obot Sentry accepts references in other places, such as an `env` value, a header, or an argument after the package. For plugin servers, Obot Sentry substitutes `${CLAUDE_PLUGIN_ROOT}` itself.

Obot Sentry takes the user's home directory from the operating system's account record. It doesn't use the `HOME` environment variable, or `USERPROFILE` on Windows, because a client's settings can change that variable for the client's hooks alone. If the variable names a different directory, Obot Sentry can't tell which configuration the client read. It then blocks all MCP calls from Codex, Cursor, and Kiro, and Claude Code calls to user, local, and plugin servers. Calls to built-in tools are unaffected.

A server name can be defined differently in two places the client could have used. If Obot Sentry can't tell which definition the client used, it blocks the call, and the decision asks you to rename one of them.

To see how Obot Sentry identifies a server on a device, run `obot-sentry enforce resolve` on that device. It uses the same logic as the hook. It prints each configuration source it reads and what it found there. For Claude Code, pass the server name and scope from the decision with `--server` and `--server-source`.

Because the server is identified from configuration files, an enforcement decision records the server Obot Sentry found in the configuration. It does not record the network connection or process the client actually started.

### Configure enforcement {#configure-enforcement}

In **Administration > Device Management > Devices**, open the **Configuration** view and find **Tool Call Enforcement**.

1. Review the rules under **Allow**. When enforcement is enabled for the first time with an empty allowlist, Obot starts with Obot-hosted MCP servers, built-in agent tools, and built-in agent MCP servers allowed.
2. Add any other MCP servers and tools your users need.
3. Turn on **Enforce tool calls on enrolled devices**, then save the configuration.
4. Download the updated install package and follow its included `INSTRUCTIONS.md` to apply the change to devices. The included instructions contain the setup steps for the selected operating system and deployment method.

Consider starting with a few devices, then fill in the allowlist from their [enforcement decisions](#review-enforcement-decisions) before rolling out more widely.

Changing the allowlist takes effect on devices that already have enforcement set up without reinstalling Obot Sentry. Turning enforcement off in Obot stops blocking immediately and stops recording new enforcement decisions. Follow the package's included instructions if you also want to remove enforcement from devices.

### Allow rules {#allow-rules}

The broad allow rules are:

| Rule | What it allows |
|------|----------------|
| All Obot-hosted MCP servers | Any MCP server hosted by this Obot instance. |
| All built-in agent tools | The client's own tools, such as reading and writing files, running shell commands, and starting tasks. |
| All built-in agent MCP servers | MCP servers that ship as part of a supported AI client: Claude Code's built-in servers, the servers the Claude desktop app runs in its Claude Code sessions, such as its browser, terminal, and device simulators, and the JavaScript REPLs that the Codex app's built-in browser and computer use run on, including in the ChatGPT desktop app. |
| Everything | Every call that Obot Sentry can identify. All other allow rules are ignored while this is selected. |

You can also allow an individual MCP server by:

| Identity | Matching behavior |
|----------|-------------------|
| URL | Matches the scheme, hostname, port, and URL path. A path also covers paths beneath it. |
| Hostname | Matches every MCP server on that hostname, regardless of path or port. |
| Package | Matches an npm package launched with `npx` or a Python package launched with `uvx`. You can allow any version or require a specific version. |
| Connector | Matches a connector by display name, such as a claude.ai Connector. A connector rule can't match connectors in the Claude desktop app. See [How Obot Sentry identifies the MCP server](#how-servers-are-identified). |

An allow rule for a URL, hostname, package, or connector never matches a built-in agent MCP server. Only the **All built-in agent MCP servers** rule allows built-in servers, and it allows all of them or none. An Agent SDK app can register its own server under the name of a Claude desktop app server, and Obot Sentry can't tell the two apart. Leave this rule off if users run Agent SDK apps you don't trust. Obot Sentry blocks a desktop app server that a later Claude release adds until Obot Sentry and Obot both list it.

For each server, leave **Tools** empty to allow all of its tools, or list the specific tool names to allow. Enforcement matches tool names, not the arguments passed to a tool.

A local MCP server launched directly from an executable or script path does not provide a supported identity for the allowlist. Obot Sentry blocks calls to a server it cannot identify rather than treating its local command as trusted.

### Review enforcement decisions {#review-enforcement-decisions}

Open **Administration > Device Management > Enforcement Decisions** to review calls checked while enforcement was enabled. The view shows allowed and blocked totals for the selected date range and supports searching and filtering by result, device, agent, tool type, MCP server, and tool.

Open a decision to see:

- Why the call was allowed or blocked.
- The client, tool, and MCP server involved.
- The server identity Obot Sentry found, when available.
- The device that made the call.

For an identified, blocked MCP call, an administrator can add an allow rule directly from the decision. Depending on the identity available, the rule can allow the hostname, all tools on that server, or only the tool in that decision. The new rule applies to matching calls from every device using the configuration; it does not change the historical decision.

## Limitations {#limitations}

### What a determined user can get around {#what-a-determined-user-can-get-around}

Enforcement depends on files and settings that the user can change on their own device. A user who means to use an unapproved MCP server can do so in ways that include:

- **Removing the hooks.** Kiro hooks are installed in the user's home directory, so the user can edit or delete them until Obot Sentry next checks its hooks and puts them back. Obot Sentry checks the hooks of every local user once per [hook check interval](./enroll.md#settings-and-updates), which is 15 minutes by default. Claude Code, Codex, and Cursor hooks are installed in machine-level files, so they are only as protected as those files' permissions. Use your MDM to check that the hook files are in place and to report devices where they're missing as out of compliance.
- **Relocating Kiro's configuration.** Kiro reads its entire configuration base — settings, sessions, agents, and hooks — from the `KIRO_HOME` environment variable when it is set. A user who starts Kiro with `KIRO_HOME` pointing at another directory loads neither the enforcement hook nor the audit hook, so the session's tool calls run unchecked and are not logged.
- **Shadowing an allowed server.** A client can load MCP configuration from places Obot Sentry doesn't read. A user can define a server there under the same name as an allowed one. Obot Sentry then checks the allowed server while the client runs the other. Claude Code reports the scope each server came from, and Obot Sentry blocks servers from scopes it can't read, such as `--mcp-config`. Other clients may not report the scope. Check each client you allow. If a client lets users load MCP configuration from places Obot Sentry doesn't read, treat that client as a gap. For Claude Code, a [managed MCP configuration](https://code.claude.com/docs/en/managed-mcp) also stops Claude Code from loading any server that isn't in it.
- **Replacing the package runner.** Obot Sentry treats a configuration entry that changes `PATH` or other package-resolution settings as unidentifiable and blocks it. It can't see which `npx` or `uvx` the user's own shell finds first, so a different executable earlier on the user's `PATH` can run anything under an allowed package name. Version managers such as asdf, mise, and Volta, and Corepack, can also change which `npx` or `uvx` runs.
- **Replacing an allowed package with project files.** Obot Sentry identifies an `npx` server by the package name in its configuration. It doesn't check the folder the server starts in, which for Claude Code is the folder where the session started. npm uses files a project ships before it uses the registry package. In that folder or a folder above it, any of these files can make an allowed package name run the project's own code: an executable in `node_modules/.bin`, a copy of the package in `node_modules`, a `bin` entry in `package.json`, or a `.npmrc` that changes the registry. Some version strings also name local files. Examples are `pkg@.` and `pkg@evil.tgz` for npm, and `pkg@x` for `uvx` when `x` is not a version. Allowing a server by URL avoids all of these cases.
- **Registering a built-in server name.** An Agent SDK app can register a server under the name of a Claude desktop app server. If the **All built-in agent MCP servers** rule is on, Obot allows that server's calls.
- **Changing configuration around the check.** Anything that runs as the user, including the user's own hooks, can change a client's configuration files between the time Obot Sentry reads them and the time the client uses them.

### What it can block by mistake {#what-it-can-block-by-mistake}

Enforcement fails closed, so anything Obot Sentry can't identify is blocked, including servers you want to allow:

- Servers defined only in configuration Obot Sentry doesn't read. For Claude Code, this includes servers from the `--mcp-config` flag, Agent SDK apps, agent definitions, server-managed settings, and an MDM policy.
- claude.ai connectors in the Claude desktop app.
- All Claude Code MCP calls from releases before 2.1.274.
- Claude Code user and local servers when `CLAUDE_CONFIG_DIR` is set.
- MCP calls from a client started with a different `HOME`.
- Claude Code servers with a `${VAR}` reference in their URL, command, or package.
- Local servers launched from an executable or script path rather than `npx` or `uvx`.
- Packages with a version that is an alias or a URL, such as `pkg@npm:other`, `file:`, or `github:`.
- A server name that is defined differently in more than one configuration file.
- A plugin server that two installations of the plugin define differently.
- Claude desktop app servers added in a Claude release newer than Obot Sentry.

The Enforcement Decisions view shows the reason for each block. Use it to find and fix these cases.

## Strengthen enforcement {#strengthen-enforcement}

The limitations above come from enforcement running on a device the user controls and working from the client's own configuration. The strongest option is to move the work somewhere the user doesn't control:

- **Run Claude sessions in Claude Environments.** [Claude Environments](../claude-environments/overview.md) runs Claude cloud sessions in isolated sandboxes on your own Kubernetes cluster. Obot decides who can start a session and which vMCPs it can use, and an egress gateway outside the sandbox controls which hosts the session can reach, injects credentials, and audits every request. See [Network access, secrets, and auditing](../claude-environments/security.md). These controls sit outside the sandbox, so changing the agent's configuration inside a session doesn't get around them.
- **Host MCP servers in Obot.** Instead of letting each device run its own `npx` or `uvx` servers, [host them in Obot](../concepts/mcp-hosting.md) as isolated containers or Kubernetes workloads, with [egress rules](../configuration/mcp-server-egress-control.md) applied, and give users access through a vMCP.

On devices, use enforcement as one of several layers:

- **Use the client's own managed settings.** Some clients can be locked down directly, and those controls don't depend on reading configuration files. For example, Claude Code can be given a [managed MCP configuration](https://code.claude.com/docs/en/managed-mcp) that users can't override, and Obot Sentry respects it. Because Obot Sentry's Claude Code hooks are in managed settings, you can also set `allowManagedHooksOnly` so that Claude Code ignores hooks the user adds, without turning off Obot Sentry's. Deliver these settings through your MDM, and set `managedSourcesBehavior` as described in [Fail-closed behavior and client support](#fail-closed-behavior) if you deliver them as an MDM policy.
- **Send remote MCP traffic through Obot.** A remote MCP server reached through an Obot gateway is governed by gateway access controls, filters, and audit logs on the server side, where the user can't change them. Network egress controls that block direct connections to remote MCP servers close the path around the gateway.
- **Manage the device with your MDM.** Keep the client settings that enforcement depends on in place, such as Kiro's hook and workspace trust settings, and keep the machine-level hook files for Claude Code, Codex, and Cursor writable only by administrators.
- **Review enforcement decisions.** Repeated blocks show which servers people need. A device that keeps submitting scans but no longer reports enforcement decisions may have lost its hooks.
