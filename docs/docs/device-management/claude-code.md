---
title: "Claude Code reference deployment"
---

This guide shows how to deploy Claude Code on managed devices so that it uses only the MCP servers you approve. The deployment has three parts:

1. Your MDM installs configuration on the device, keeps it in place, and reports devices where it is missing or changed.
2. Claude Code's managed settings decide which MCP servers Claude Code loads. Claude Code applies them itself, and users can't override them.
3. Obot Sentry checks each tool call against your Obot allowlist and records the decision. See [Policy enforcement](./enforcement.md).

Managed settings prevent several of the bypasses in [Limitations](./enforcement.md#limitations). Claude Code refuses to load most servers that managed settings don't allow, so Obot Sentry doesn't have to identify them.

The setting names come from Anthropic's [managed MCP](https://code.claude.com/docs/en/managed-mcp) and [settings](https://code.claude.com/docs/en/settings) documentation. Check those pages against the Claude Code version you deploy.

## How managed settings and Obot Sentry work together {#how-managed-settings-and-obot-sentry-work-together}

When enforcement is on, Obot Sentry writes its hooks and two [plugin settings](./enforcement.md#claude-code-plugin-settings) to Claude Code's managed settings file, `managed-settings.json`. One of those settings, `disableSideloadFlags`, makes Claude Code refuse `--mcp-config`, `--plugin-dir`, `--plugin-url`, and `--agents`. You don't need to set it yourself.

Put your own managed settings in a file in the `managed-settings.d` folder next to `managed-settings.json`, such as `managed-settings.d/50-obot.json`. Claude Code merges every file in that folder with `managed-settings.json`. Obot Sentry doesn't change the folder.

Claude Code reads `managed-settings.json` first and then the drop-in files in alphabetical order. When two files set the same single value, the later file wins, so a drop-in file can override a setting that Obot Sentry writes. Obot Sentry's hook checks don't correct that. Don't set `disableSideloadFlags` or `disableAllHooks` in a drop-in file.

:::important
Validate the JSON in each managed source before you deploy it. If `managed-settings.json`, a `managed-settings.d` file, the MDM policy, or the Windows registry policy isn't a JSON object, Claude Code doesn't start on that device, even when the other sources are valid. Claude Code prints an error that names the source and says `Managed settings document could not be parsed as a JSON object; none of its settings are in effect.`
:::

Managed settings decide which servers Claude Code loads. The Obot allowlist decides which tool calls run. Obot Sentry checks every call to a server that Claude Code loads, including servers you list in managed settings. The [**All Obot-hosted MCP servers**](./enforcement.md#allow-rules) rule allows calls to every vMCP on your Obot instance. Any other server you list needs its own allow rule.

## File locations {#file-locations}

| File | macOS | Windows |
|------|-------|---------|
| `managed-settings.json` | `/Library/Application Support/ClaudeCode/managed-settings.json` | `C:\Program Files\ClaudeCode\managed-settings.json` |
| `managed-settings.d` | `/Library/Application Support/ClaudeCode/managed-settings.d/*.json` | `C:\Program Files\ClaudeCode\managed-settings.d\*.json` |
| `managed-mcp.json` | `/Library/Application Support/ClaudeCode/managed-mcp.json` | `C:\Program Files\ClaudeCode\managed-mcp.json` |

- Make these files and their folders writable only by administrators. On macOS, root owns them. On Windows, SYSTEM and Administrators have full control, and Users can only read.
- On macOS, make sure users can't write to `/usr/local/bin`, where Obot Sentry installs `obot-sentry`. On Intel Macs, Homebrew gives the user who installed it write access to that folder. A user who can write to it can replace `obot-sentry` with their own program. Claude Code then runs that program as Obot Sentry's hook, and macOS runs it as root at the next hook check.
- Claude Code doesn't read the older `C:\ProgramData\ClaudeCode\` folder. Files there have no effect.
- Any user on the device can read these files, so don't put secrets in them.
- Claude Code applies a change to these files in sessions that are already running. Users don't need to restart.

## Choose an approach {#choose-an-approach}

| Approach | What it does | Use it when |
|----------|--------------|-------------|
| [Fixed server list](#fixed-server-list), in `managed-mcp.json` | Claude Code loads the servers in the file and ignores the servers users configure. A few other servers still load. | Every user gets the same servers, such as a set of Obot vMCPs. |
| [Allowlist](#allowlist), in `allowedMcpServers` | Users add their own servers. Claude Code loads only the ones that match your allowlist. | Users choose their servers from an approved set, such as any vMCP on your Obot instance. |
| [Managed servers](#managed-servers), in `managedMcpServers` | Claude Code loads the servers you list next to the user's own servers. With an empty, locked allowlist, it loads only yours. | You want a fixed server list in `managed-settings.d`, or you want to add servers for every user and let users keep their own. |

You can combine an approach with `deniedMcpServers`. For example, deliver a fixed server list and deny one of its servers.

## Fixed server list {#fixed-server-list}

`managed-mcp.json` uses the same format as a project `.mcp.json` file. List the vMCP connection URLs you copy from Obot:

```json
{
  "mcpServers": {
    "obot-engineering": {
      "type": "http",
      "url": "https://obot.example.com/mcp-connect/<vmcp-id>"
    },
    "obot-support": {
      "type": "http",
      "url": "https://obot.example.com/mcp-connect/<vmcp-id>"
    }
  }
}
```

When this file exists:

- Claude Code ignores user, project, and plugin servers. These servers still load:
  - Servers you deliver with [`managedMcpServers`](#managed-servers).
  - Servers that the app running Claude Code registers in-process. These include the Claude desktop app's own servers and connectors, described in [Claude desktop app](#claude-desktop-app), and the servers an Agent SDK app registers, described in [Agent SDK apps](#agent-sdk-apps).
  - Tools that a Claude Code mod adds. To block them, [stop user-installed mods from loading](https://code.claude.com/docs/en/plugins/mods/admin#stop-user-installed-mods-from-loading).
  - Claude in Chrome, if you allow it as described below.
- Claude Code turns off claude.ai connectors. To keep them, set `"allowAllClaudeAiMcps": true` in a `managed-settings.d` file.
- Claude Code turns off Claude in Chrome, and a session started with `--chrome` exits with an error. To keep it, set `"allowClaudeInChromeWithManagedMcp": true` in a `managed-settings.d` file.
- `--strict-mcp-config` fails with `You cannot use --strict-mcp-config when an enterprise MCP config is present`.
- `--mcp-config` fails. With enforcement on, the user sees the `disableSideloadFlags` message, because Claude Code checks that setting first.
- Claude Code doesn't check servers in the file against `allowedMcpServers`. It does remove a server that matches `deniedMcpServers`.

Obot Sentry checks each call to a server in this file against the Obot allowlist. The **All Obot-hosted MCP servers** rule allows a vMCP on your Obot instance. Obot Sentry blocks any other server in the file until you add an allow rule for it.

## Allowlist {#allowlist}

Put the allowlist in a `managed-settings.d` file:

```json
{
  "allowManagedMcpServersOnly": true,
  "allowedMcpServers": [
    { "serverUrl": "https://obot.example.com/mcp-connect/*" }
  ]
}
```

- `allowedMcpServers` lists the servers Claude Code may load. Each entry has one of these keys:
  - `serverUrl` matches a URL pattern, and `*` is a wildcard.
  - `serverCommand` matches an exact command and argument list.
  - `serverName` matches the name of a server.

  Use `serverUrl` entries for vMCPs. `https://obot.example.com/mcp-connect/*` matches every vMCP on your Obot instance and nothing else on that host.
- Don't add `serverName` entries. A user chooses each server's name, so a `serverName` entry isn't a security control. If the allowlist has no `serverCommand` entries, a `serverName` entry also lets any local server with that name load.
- A `serverCommand` entry doesn't compare the server's `env` block. A user can change what an allowed command runs with variables such as `NODE_OPTIONS`.
- Don't approve local servers, such as servers started with `npx` or `uvx`. No setting makes them secure. Even a server you define in `managed-mcp.json` starts in the folder where the user starts the session, and files there can replace the approved package. See [What a determined user can get around](./enforcement.md#what-a-determined-user-can-get-around). Host the server in Obot instead, and approve its vMCP.
- An empty list allows no servers, apart from the servers that skip the allowlist. These include your `managed-mcp.json` and `managedMcpServers` servers, servers that the app running Claude Code registers in-process, and some built-in servers, such as Claude in Chrome and the `ide` server Claude Code connects to in VS Code or JetBrains.
- A `serverUrl` pattern matches only the port it names. `https://obot.example.com/mcp-connect/*` matches port 443 only. If your Obot instance uses another port, include it, as in `https://obot.example.com:8443/mcp-connect/*`.
- `allowManagedMcpServersOnly` makes Claude Code ignore allowlist entries from user and project settings. Without it, a user can add an entry to `~/.claude/settings.json`. Claude Code then merges that entry into your allowlist.
- `deniedMcpServers` removes servers from any source, including `managed-mcp.json`. When a server matches both lists, Claude Code removes it.

Claude Code applies the allowlist to user, project, and plugin servers. In the Claude Code CLI, it also applies the allowlist to claude.ai connectors. For the Claude desktop app, see [Claude desktop app](#claude-desktop-app).

What a user sees:

- At startup, Claude Code prints `Warning: claude.ai MCP servers blocked by enterprise policy:` followed by the connector names it filtered out.
- `claude mcp list` omits filtered servers and doesn't say why.
- `claude mcp add` for a server outside the allowlist fails with `not allowed by enterprise policy`.

Obot Sentry checks each call to a server that passes the allowlist. The **All Obot-hosted MCP servers** rule allows calls to a vMCP that a user adds.

## Managed servers {#managed-servers}

`managedMcpServers` delivers servers from `managed-settings.json` or a `managed-settings.d` file. It requires Claude Code 2.1.259 or later.

```json
{
  "managedMcpServers": {
    "obot-engineering": {
      "type": "http",
      "url": "https://obot.example.com/mcp-connect/<vmcp-id>"
    }
  }
}
```

- Each URL must use `https://`. Claude Code ignores an `http://` entry and prints `Managed MCP server was ignored: url: managed settings servers must use a valid https:// url`.
- The servers load next to the user's own servers. To load only yours, also set `"allowManagedMcpServersOnly": true` and `"allowedMcpServers": []` in the same file. This works as a fixed server list without `managed-mcp.json`. The servers that skip the allowlist, described in [Allowlist](#allowlist), still load.
- Obot Sentry reads these servers from `managed-settings.json` and the `managed-settings.d` folder, and checks the call against the Obot allowlist.

:::important
Define `managedMcpServers` only in `managed-settings.json` or a `managed-settings.d` file. Obot Sentry blocks calls to a server that only server-managed settings or an MDM policy delivers, and no allow rule can fix that. Don't define a server under the same name in two managed sources. Claude Code runs the definition from the higher-ranked source, and Obot Sentry checks the definition in the file.
:::

## Don't turn off Obot Sentry's hooks {#dont-turn-off-obot-sentrys-hooks}

Obot Sentry's hooks are in managed settings. Settings that restrict hooks to managed settings leave them running:

| Managed setting | Obot Sentry's hooks | Other effects |
|-----------------|---------------------|---------------|
| `"allowManagedHooksOnly": true` | Keep running | Claude Code ignores hooks from user and project settings. |
| `"strictPluginOnlyCustomization": ["hooks"]` | Keep running | Claude Code ignores hooks from user and project settings. MCP servers are unaffected. |
| `"strictPluginOnlyCustomization": true` | Keep running | Also stops user and project MCP servers from loading. Plugin servers, managed servers, and claude.ai connectors still load. |
| `"disableAllHooks": true` in any managed source | Stop | Claude Code runs every tool call with no check and no record. |

Set `allowManagedHooksOnly`. A user's own hooks can change configuration files after Obot Sentry checks a call and before Claude Code runs it. The setting removes that option, but any other program the user runs can still change those files. Servers you define in `managed-mcp.json` or `managedMcpServers` aren't affected, because only administrators can change those files.

Never set `disableAllHooks` in a managed source, including a `managed-settings.d` file, an MDM policy, or server-managed settings. Obot Sentry doesn't detect it, and `obot-sentry hook-install` still reports the hooks as unchanged. The [compliance check](#compliance-check) reports it in `managed-settings.json`, a `managed-settings.d` file, the MDM policy, or a user's cached server-managed settings. A user who sets `disableAllHooks` in their own settings turns off only their own hooks.

## Managed settings sources {#managed-settings-sources}

Claude Code can also receive managed settings from server-managed settings or an MDM policy. These sources rank above `managed-settings.json`. By default, Claude Code applies only the highest-ranked source. On a device that receives one of these sources, Claude Code ignores Obot Sentry's hooks, `disableSideloadFlags`, and your `managed-settings.d` files. [Managed settings sources](./enforcement.md#claude-code-managed-settings-sources) describes the ranking.

:::important
If you deploy server-managed settings or an MDM policy, set `"managedSourcesBehavior": "merge"` in each of them. Without it, enforcement is off on that device, and Obot shows no error.

Claude Code uses the highest-ranked source that sets anything other than `managedSourcesBehavior`, and that source can differ between users of the same device. For example, a user who isn't signed in to your organization doesn't receive your server-managed settings, so the MDM policy ranks highest for that user.
:::

:::important
Don't configure a `policyHelper`. A policy helper is a program that computes managed settings when Claude Code starts. When the helper runs, its output replaces the MDM policy and `managed-settings.json`, so Claude Code ignores Obot Sentry's hooks and plugin settings. `managedSourcesBehavior` doesn't change this.
:::

### MDM policy {#mdm-policy}

An MDM policy holds the same JSON keys as `managed-settings.json`:

- On macOS, deliver a configuration profile with a `com.anthropic.claudecode` payload. macOS writes a device-level profile to `/Library/Managed Preferences/com.anthropic.claudecode.plist` and a user-level profile to `/Library/Managed Preferences/<username>/com.anthropic.claudecode.plist`. Claude Code checks the user's file before the device-level file, so set `managedSourcesBehavior` to `merge` in both.
- On Windows, write a JSON string to the `Settings` value of `HKLM\SOFTWARE\Policies\ClaudeCode`, as `REG_SZ` or `REG_EXPAND_SZ`. The 32-bit and 64-bit registry views share this key.

On Windows:

- A policy that holds only `managedSourcesBehavior`, or an empty object, doesn't make Claude Code skip `managed-settings.json`.
- Claude Code ignores `HKCU\SOFTWARE\Policies\ClaudeCode` while `managed-settings.json` exists, so a user policy can't set `disableAllHooks` or `disableSideloadFlags: false`. A standard user can't write that key by default.

### Server-managed settings {#server-managed-settings}

On a Claude for Teams or Claude for Enterprise plan, an organization Owner can deliver settings from **Organization settings > Claude Code > Managed settings** in Claude. See Anthropic's [server-managed settings documentation](https://code.claude.com/docs/en/server-managed-settings).

- Set `"managedSourcesBehavior": "merge"` in them, as described in [Managed settings sources](#managed-settings-sources).
- A new session fetches changes when it starts.
- Server-managed settings apply only to users signed in to your organization. If a user signs in to another organization, Claude Code can apply that organization's settings and ignore `managed-settings.json`. To limit which organizations users can sign in to, set `forceLoginOrgUUID` as described in [Managed settings sources](./enforcement.md#claude-code-managed-settings-sources).

## Claude desktop app {#claude-desktop-app}

Obot Sentry's hooks run in the local Claude Code sessions of the Claude desktop app, and Obot records their decisions. Managed settings don't remove every server in these sessions:

| Server type | `managed-mcp.json` | Locked `allowedMcpServers` | Obot Sentry |
|-------------|--------------------|----------------------------|-------------|
| User and project servers | Removed | Filtered by URL | Checked against the Obot allowlist |
| The desktop app's own servers, such as `ccd_session` and `Claude Browser` | Stay | Stay | Decided by **All built-in agent MCP servers** |
| claude.ai connectors | Stay | Stay | Always blocked. A connector rule can't match them. |
| `claude-artifacts` and `easel` | Removed | Removed | Always blocked. See [#8657](https://github.com/obot-platform/obot/issues/8657). |

In the Claude Code CLI, managed settings remove claude.ai connectors. A connector allow rule needs the connector's full name, such as `claude.ai Claude Docs`, and works only in the CLI. The rule matches the connector's display name, which any user who can add custom connectors chooses. If you allow connectors, also list their URLs in `allowedMcpServers` with `allowManagedMcpServersOnly`, so Claude Code loads only connectors at those URLs.

## Agent SDK apps {#agent-sdk-apps}

An Agent SDK app runs Claude Code under the same managed settings.

- An app that lists servers in its `mcpServers` option can't start. The SDK passes those servers with `--mcp-config`, and `disableSideloadFlags` refuses that flag.
- An app can still add servers with `setMcpServers()` after the session starts, and `disableSideloadFlags` doesn't stop it. Obot Sentry can't read the configuration of these servers, so it blocks their calls.
- An app can register an in-process server under the name of a desktop app server, such as `terminal`. Obot Sentry can't tell the two apart, so **All built-in agent MCP servers** allows its calls.

On devices where users can run their own Agent SDK apps, turn off **All built-in agent MCP servers** unless users need the desktop app's servers or Claude in Chrome.

## Deliver and monitor with your MDM {#deliver-and-monitor-with-your-mdm}

1. Turn on enforcement and deploy Obot Sentry by following the `INSTRUCTIONS.md` in your install package. See [Configure enforcement](./enforcement.md#configure-enforcement) and [Enroll devices](./enroll.md).
2. Deploy your `managed-settings.d` file, `managed-mcp.json`, or both to the [file locations](#file-locations) above, writable only by administrators.
3. If you also deploy server-managed settings or an MDM policy, set `managedSourcesBehavior` to `merge` in each of them.
4. Add the [compliance check](#compliance-check) below to your MDM.
5. [Verify a test device](#verify-a-device) before you roll out more widely.

Obot Sentry restores its hooks and plugin settings in `managed-settings.json` at each [hook check](./enroll.md#hook-maintenance). It doesn't restore your `managed-settings.d` files or `managed-mcp.json`. Use your MDM to keep those files in place.

### Compliance check {#compliance-check}

These scripts report a device as out of compliance when:

- `managed-settings.json` is missing, or lacks Obot Sentry's `PreToolUse` enforcement hook or plugin settings.
- A managed source isn't valid JSON. Both scripts check `managed-settings.json` and each `managed-settings.d` file. The Windows script also checks the `HKLM` policy. The macOS script reports an MDM policy that it can't convert to JSON.
- Users other than administrators can change the `ClaudeCode` folder, the `managed-settings.d` folder or a file in it, `managed-settings.json`, or `managed-mcp.json`.
- On macOS, `obot-sentry` is missing, isn't an executable file, or is a link, or users other than root can change it or the `/usr/local/bin` folder. On an Intel Mac, the user who installed Homebrew usually owns that folder, so the script reports the device.
- `managed-settings.json`, a `managed-settings.d` file, the MDM policy, or a user's cached server-managed settings set `disableAllHooks` to `true`.
- A `managed-settings.d` file or the MDM policy sets `disableSideloadFlags` to `false`. The macOS script also checks each user's cached server-managed settings, and reports a value that isn't `true` or `false`.
- Server-managed settings or the MDM policy contain other settings but don't set `managedSourcesBehavior` to `merge`. On macOS, the script checks the device-level policy and each user-level policy.
- On macOS, any of these sources sets a `policyHelper`.
- On Windows, a user's `HKCU` policy sets `disableAllHooks` to `true` or `disableSideloadFlags` to `false`. Claude Code ignores these, but Obot Sentry never sets them, so the script reports them.
- Optionally, `managed-mcp.json` is missing.

Each script prints one line for each problem and exits with status 1, or prints `Compliant` and exits with status 0. Run it as root on macOS, or as SYSTEM or an administrator on Windows.

Limits:

- The server-managed settings check reads each user's cached `remote-settings.json` in their Claude configuration folder. The user can edit that file.
- The scripts report a cached `remote-settings.json` that is a link or is larger than 1 MB, and don't read it. The Windows script also reports a `.claude` folder that is a link, and skips profile folders that are junctions, such as `All Users`. The macOS script follows a `.claude` folder that is a link, because some users link it to another folder.
- On Windows, the `HKCU` check covers only users whose registry hive is loaded.
- We tested the scripts from a root shell on macOS and from a shell and a SYSTEM scheduled task on Windows. We didn't test them from Jamf Pro or Intune. Adapt the output to your MDM, for example to a Jamf Pro extension attribute or an Intune custom compliance policy.

<details>
<summary>macOS: check-claude-code-sentry.sh</summary>

Set `REQUIRE_MANAGED_MCP=1` to also require `managed-mcp.json`. The script uses only tools that ship with macOS, so it needs no Python or jq. It exits with an error if it doesn't run as root.

```bash
#!/bin/bash
# Compliance check for Claude Code with Obot Sentry tool call enforcement on macOS.
# Run as root from an MDM. Prints one line per problem and exits 1, or prints
# "Compliant" and exits 0. Set REQUIRE_MANAGED_MCP=1 to also require managed-mcp.json.
#
# The CLAUDE_MANAGED_DIR, CLAUDE_MDM_DIR, USERS_DIR and OBOT_SENTRY_BIN variables
# override the default paths, for testing the script against fixture files.
#
# Uses only tools that ship with macOS, so it needs no Python or jq. plutil reads
# values from JSON files as well as plists. osascript checks that a file is strict JSON.

DIR="${CLAUDE_MANAGED_DIR:-/Library/Application Support/ClaudeCode}"
FILE="$DIR/managed-settings.json"
DROPINS="$DIR/managed-settings.d"
MDM_DIR="${CLAUDE_MDM_DIR:-/Library/Managed Preferences}"
MDM_NAME="com.anthropic.claudecode.plist"
USERS_DIR="${USERS_DIR:-/Users}"
SENTRY_BIN="${OBOT_SENTRY_BIN:-/usr/local/bin/obot-sentry}"
problems=()

if [ "$(id -u)" -ne 0 ]; then
  echo "This script must run as root"
  exit 1
fi

# value <file> <key path>: prints the raw value, or nothing if the key is absent.
value() { plutil -extract "$2" raw -o - "$1" 2>/dev/null; }
# bool <file> <key path>: prints true or false, or nothing if the value is not a boolean.
bool() { plutil -extract "$2" raw -expect bool -o - "$1" 2>/dev/null; }
# has_key <file> <key path>: true if the key is present, whatever its type.
has_key() { plutil -extract "$2" raw -o - "$1" >/dev/null 2>&1; }
# has_policy_keys <file>: true if the file sets anything that makes Claude Code rank it
# above managed-settings.json. Any top-level key counts, apart from the two control keys
# and keys whose value is an empty object. The function empties the control keys, removes
# every top-level empty object, and checks whether anything is left.
has_policy_keys() {
  local json
  json="$(plutil -convert json -o - "$1" 2>/dev/null |
    plutil -replace managedSourcesBehavior -json '{}' -o - - 2>/dev/null |
    plutil -replace wslInheritsWindowsSettings -json '{}' -o - - 2>/dev/null |
    sed 's/"[^"\\]*":{},\{0,1\}//g')"
  case "$json" in "" | "{}") return 1 ;; "{"*) return 0 ;; *) return 1 ;; esac
}
# is_json_object <file>: true if Claude Code can load the file, which means it is empty
# or a strict JSON object. plutil also accepts comments, trailing commas and plists,
# so osascript parses the file. If osascript can't run, the check falls back to plutil.
is_json_object() {
  local out
  out="$(/usr/bin/osascript -l JavaScript -e 'function run(a) {
    ObjC.import("Foundation");
    var s = $.NSString.stringWithContentsOfFileEncodingError(a[0], $.NSUTF8StringEncoding, null);
    if (s.isNil()) return "bad";
    var t = s.js;
    if (t.charCodeAt(0) === 0xFEFF) t = t.slice(1);
    if (t.trim() === "") return "ok";
    try {
      var o = JSON.parse(t);
      return o !== null && typeof o === "object" && !Array.isArray(o) ? "ok" : "bad";
    } catch (e) { return "bad"; }
  }' "$1" 2>/dev/null)"
  case "$out" in
    ok) return 0 ;;
    bad) return 1 ;;
    *) [ ! -s "$1" ] || plutil -convert json -o /dev/null "$1" >/dev/null 2>&1 ;;
  esac
}

# check_writers <path>: reports the path if it exists and anyone other than root can change it.
check_writers() {
  [ -e "$1" ] || [ -L "$1" ] || return 0
  if [ -L "$1" ]; then problems+=("$1 is a symbolic link"); return 0; fi
  [ "$(stat -f %Su "$1")" = "root" ] || problems+=("$1 is not owned by root")
  case "$(stat -f %Sp "$1")" in ?????w????|????????w?) problems+=("$1 is writable by non-root users") ;; esac
  ls -led "$1" 2>/dev/null |
    grep -q -E '^ *[0-9]+: .* allow .*(write|append|delete|add_file|add_subdirectory|writeattr|writeextattr|writesecurity|chown)' &&
    problems+=("$1 has an ACL entry that lets other users change it")
  return 0
}

# check_keys <file> <label> [main]: reports settings that turn enforcement off.
# Obot Sentry writes disableSideloadFlags to managed-settings.json, so step 3 checks it there.
check_keys() {
  [ "$(bool "$1" disableAllHooks)" = "true" ] && problems+=("disableAllHooks is true in $2")
  if [ "$3" != "main" ] && has_key "$1" disableSideloadFlags; then
    case "$(bool "$1" disableSideloadFlags)" in
      true) ;;
      false) problems+=("disableSideloadFlags is false in $2") ;;
      *) problems+=("disableSideloadFlags is not a boolean in $2") ;;
    esac
  fi
  has_key "$1" policyHelper && problems+=("policyHelper is set in $2")
  return 0
}

# 1. Only root can change the managed settings folder, its files, its drop-in folder,
#    the obot-sentry program, and the folder that holds it.
check_writers "$DIR"
check_writers "$DROPINS"
for f in "$FILE" "$DROPINS"/*.json "$DIR/managed-mcp.json"; do check_writers "$f"; done
check_writers "$(dirname "$SENTRY_BIN")"
check_writers "$SENTRY_BIN"
{ [ -f "$SENTRY_BIN" ] && [ -x "$SENTRY_BIN" ]; } || problems+=("$SENTRY_BIN is missing or is not an executable file")

if [ ! -f "$FILE" ]; then
  problems+=("managed-settings.json is missing")
elif ! is_json_object "$FILE"; then
  problems+=("managed-settings.json is not a JSON object, so Claude Code will not start")
else

  # 2. Obot Sentry's enforcement hook is installed: a command hook that runs
  #    "obot-sentry enforce", in a PreToolUse group that matches every tool.
  hook=0
  i=0
  while has_key "$FILE" "hooks.PreToolUse.$i"; do
    matcher="$(value "$FILE" "hooks.PreToolUse.$i.matcher")"
    if [ -z "$matcher" ] || [ "$matcher" = "*" ]; then
      j=0
      while has_key "$FILE" "hooks.PreToolUse.$i.hooks.$j"; do
        if [ "$(value "$FILE" "hooks.PreToolUse.$i.hooks.$j.type")" = "command" ]; then
          case "$(value "$FILE" "hooks.PreToolUse.$i.hooks.$j.command")" in "$SENTRY_BIN enforce "*) hook=1 ;; esac
        fi
        j=$((j + 1))
      done
    fi
    i=$((i + 1))
  done
  [ "$hook" = 1 ] || problems+=("Obot Sentry's PreToolUse enforcement hook is missing from managed-settings.json")

  # 3. The plugin settings that Obot Sentry writes are in place.
  [ "$(bool "$FILE" disableSideloadFlags)" = "true" ] || problems+=("disableSideloadFlags is not true in managed-settings.json")
  skills=0
  i=0
  while has_key "$FILE" "blockedMarketplaces.$i"; do
    [ "$(value "$FILE" "blockedMarketplaces.$i.source")" = "skills-dir" ] && skills=1
    i=$((i + 1))
  done
  [ "$skills" = 1 ] || problems+=("blockedMarketplaces has no skills-dir entry in managed-settings.json")

  check_keys "$FILE" "$FILE" main
fi

# 4. No drop-in file is invalid, turns hooks off, re-enables sideload flags, or sets a policy helper.
for f in "$DROPINS"/*.json; do
  [ -f "$f" ] || continue
  if ! is_json_object "$f"; then problems+=("$f is not a JSON object, so Claude Code will not start"); continue; fi
  check_keys "$f" "$f"
done

# 5. Every source ranked above the file must set managedSourcesBehavior to merge,
#    or Claude Code ignores the file and Obot Sentry's hooks with it.
#    Server-managed settings rank first, then the MDM policy, then the file.
#    Server-managed settings differ per user, so the MDM policy needs merge as well.
#    macOS stores a device-level policy in the Managed Preferences folder and a
#    user-level policy in a subfolder named after the user. Claude Code reads both.
for f in "$MDM_DIR/$MDM_NAME" "$MDM_DIR"/*/"$MDM_NAME"; do
  [ -f "$f" ] || continue
  if ! plutil -convert json -o /dev/null "$f" >/dev/null 2>&1; then
    problems+=("$f can't be converted to JSON, so it was not checked")
    continue
  fi
  check_keys "$f" "$f"
  has_policy_keys "$f" || continue
  [ "$(value "$f" managedSourcesBehavior)" = "merge" ] ||
    problems+=("the MDM policy in $f does not set managedSourcesBehavior to merge")
done
#    The cache of server-managed settings is in the user's home folder, so the check
#    doesn't follow a symbolic link there or read a file larger than 1 MB. It reports
#    either instead. It skips the Shared folder and checks a home folder once, even
#    if another name links to it.
seen=""
for home in "$USERS_DIR"/* "$USERS_DIR"/.[!.]*; do
  [ "$(basename "$home")" = "Shared" ] && continue
  real="$(cd "$home" 2>/dev/null && pwd -P)" || continue
  case "$seen" in *"|$real|"*) continue ;; esac
  seen="$seen|$real|"
  cache="$home/.claude/remote-settings.json"
  if [ -L "$cache" ]; then problems+=("$cache is a symbolic link, so it was not checked"); continue; fi
  [ -f "$cache" ] || continue
  if [ "$(stat -f %z "$cache")" -gt 1048576 ]; then problems+=("$cache is larger than 1 MB, so it was not checked"); continue; fi
  check_keys "$cache" "the cached server-managed settings of $(basename "$home")"
  has_policy_keys "$cache" || continue
  [ "$(value "$cache" managedSourcesBehavior)" = "merge" ] ||
    problems+=("the cached server-managed settings of $(basename "$home") do not set managedSourcesBehavior to merge")
done

# 6. Optional: the fixed server list is deployed.
if [ "${REQUIRE_MANAGED_MCP:-0}" = 1 ] && [ ! -f "$DIR/managed-mcp.json" ]; then
  problems+=("managed-mcp.json is missing")
fi

if [ ${#problems[@]} -eq 0 ]; then
  echo "Compliant"
  exit 0
fi
printf '%s\n' "${problems[@]}"
exit 1
```

</details>

<details>
<summary>Windows: Check-ClaudeCodeSentry.ps1</summary>

The script runs in Windows PowerShell 5.1, 32-bit or 64-bit. Pass `-RequireManagedMcp` to also require `managed-mcp.json`. Pass `-IntuneJson` to print one JSON object with the keys `ClaudeCodeSentryCompliant` and `ClaudeCodeSentryProblems`, for an Intune custom compliance discovery script. Intune can't pass parameters to a discovery script, so for Intune, change the defaults in the `param` block instead, as in `[switch]$IntuneJson = $true`.

```powershell
<#
Compliance check for Claude Code with Obot Sentry tool call enforcement on Windows.
Run as SYSTEM or an administrator from an MDM. Prints one line per problem and exits 1,
or prints "Compliant" and exits 0. Works in Windows PowerShell 5.1, 32-bit or 64-bit.

  -RequireManagedMcp   also require managed-mcp.json
  -IntuneJson          print one compressed JSON object instead of text (for an Intune
                       custom compliance discovery script) and always exit 0

The -ManagedDir, -UsersDir and -PolicySubKey parameters override the default locations,
for testing the script against fixtures.
#>
[CmdletBinding()]
param(
  [string]$ManagedDir = 'C:\Program Files\ClaudeCode',
  [string]$UsersDir = 'C:\Users',
  [string]$PolicySubKey = 'SOFTWARE\Policies\ClaudeCode',
  [switch]$RequireManagedMcp,
  [switch]$IntuneJson
)
$ErrorActionPreference = 'Stop'
$problems = New-Object System.Collections.Generic.List[string]
$file = Join-Path $ManagedDir 'managed-settings.json'
$dropins = Join-Path $ManagedDir 'managed-settings.d'
# Keys that do not count as "other settings" when Claude Code ranks managed sources.
$controlKeys = @('managedSourcesBehavior', 'wslInheritsWindowsSettings')

# Read-Json <text>: the parsed object, or $null when the text is not a JSON object.
function Read-Json([string]$Text) {
  if ([string]::IsNullOrWhiteSpace($Text)) { return $null }
  try { $o = $Text.TrimStart([char]0xFEFF) | ConvertFrom-Json } catch { return $null }
  if ($o -is [System.Management.Automation.PSCustomObject]) { return $o }
  return $null
}
# Get-Key <object> <name>: the value of an exactly-cased key, or $null. Claude Code's keys are case-sensitive.
function Get-Key($Object, [string]$Name) {
  if ($null -eq $Object) { return $null }
  foreach ($p in $Object.PSObject.Properties) { if ($p.Name -ceq $Name) { return $p.Value } }
  return $null
}
function Test-PolicyKeys($Object) {
  if ($null -eq $Object) { return $false }
  foreach ($p in $Object.PSObject.Properties) { if ($controlKeys -cnotcontains $p.Name) { return $true } }
  return $false
}
# Read-Policy <hive> <view> [<prefix>]: the Settings value of the Claude Code policy key, or $null.
function Read-Policy([Microsoft.Win32.RegistryHive]$Hive, [Microsoft.Win32.RegistryView]$View, [string]$Prefix = '') {
  try {
    $base = [Microsoft.Win32.RegistryKey]::OpenBaseKey($Hive, $View)
    $key = $base.OpenSubKey($Prefix + $PolicySubKey)
    if ($null -eq $key) { return $null }
    $v = $key.GetValue('Settings', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $key.Close(); $base.Close()
    if ($null -eq $v) { return $null }
    return [string]$v
  } catch { return $null }
}
# Get-NonAdminWriters <path>: names of non-administrator principals that may change the item.
function Get-NonAdminWriters([string]$Path) {
  $trusted = @('S-1-5-18', 'S-1-5-32-544', 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464', 'S-1-3-0')
  $write = [System.Security.AccessControl.FileSystemRights]'WriteData, AppendData, WriteExtendedAttributes, WriteAttributes, Delete, DeleteSubdirectoriesAndFiles, ChangePermissions, TakeOwnership'
  $acl = Get-Acl -LiteralPath $Path
  $out = @()
  foreach ($r in $acl.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier])) {
    if ($r.AccessControlType -ne 'Allow') { continue }
    if ($trusted -contains $r.IdentityReference.Value) { continue }
    $rights = [int64]$r.FileSystemRights
    # GENERIC_ALL 0x10000000, GENERIC_WRITE 0x40000000 appear as raw bits on inherit-only rules.
    if (($r.FileSystemRights -band $write) -or ($rights -band 0x10000000) -or ($rights -band 0x40000000)) {
      try { $out += $r.IdentityReference.Translate([System.Security.Principal.NTAccount]).Value } catch { $out += $r.IdentityReference.Value }
    }
  }
  $owner = $acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value
  if ($trusted -notcontains $owner) { $out += "owner $owner" }
  return ($out | Select-Object -Unique)
}

# 1. Only administrators can change the managed settings folder, its drop-in folder,
#    managed-settings.json, and managed-mcp.json. Drop-in files are checked in step 4.
foreach ($p in @($ManagedDir, $dropins, $file, (Join-Path $ManagedDir 'managed-mcp.json'))) {
  if (-not (Test-Path -LiteralPath $p)) { continue }
  $w = @(Get-NonAdminWriters $p)
  if ($w.Count -gt 0) { $problems.Add("$p is writable by non-administrators: " + ($w -join ', ')) }
}
$settings = $null
if (-not (Test-Path -LiteralPath $file -PathType Leaf)) {
  $problems.Add('managed-settings.json is missing')
} else {
  $settings = Read-Json (Get-Content -LiteralPath $file -Raw)
  if ($null -eq $settings) {
    $problems.Add('managed-settings.json is not a JSON object')
  } else {
    # 2. Obot Sentry's enforcement hook is installed.
    $found = $false
    foreach ($group in @(Get-Key (Get-Key $settings 'hooks') 'PreToolUse')) {
      foreach ($h in @(Get-Key $group 'hooks')) {
        $cmd = [string](Get-Key $h 'command')
        if ($cmd -match 'obot-sentry' -and $cmd -match '\senforce\s') { $found = $true }
      }
    }
    if (-not $found) { $problems.Add("Obot Sentry's PreToolUse enforcement hook is missing from managed-settings.json") }

    # 3. The plugin settings that Obot Sentry writes are in place.
    if ((Get-Key $settings 'disableSideloadFlags') -ne $true) { $problems.Add('disableSideloadFlags is not true in managed-settings.json') }
    $skills = $false
    foreach ($m in @(Get-Key $settings 'blockedMarketplaces')) { if ((Get-Key $m 'source') -ceq 'skills-dir') { $skills = $true } }
    if (-not $skills) { $problems.Add('blockedMarketplaces has no skills-dir entry in managed-settings.json') }
  }
}

# 4. No managed source turns hooks off or re-enables sideload flags.
$sources = New-Object System.Collections.Generic.List[object]
if ($null -ne $settings) { $sources.Add(@{ Name = $file; Object = $settings; IsFile = $true }) }
if (Test-Path -LiteralPath $dropins -PathType Container) {
  foreach ($f in Get-ChildItem -LiteralPath $dropins -Filter '*.json' -File | Sort-Object Name) {
    $w = @(Get-NonAdminWriters $f.FullName)
    if ($w.Count -gt 0) { $problems.Add("$($f.FullName) is writable by non-administrators: " + ($w -join ', ')) }
    $o = Read-Json (Get-Content -LiteralPath $f.FullName -Raw)
    if ($null -eq $o) { $problems.Add("$($f.FullName) is not a JSON object"); continue }
    $sources.Add(@{ Name = $f.FullName; Object = $o; IsFile = $false })
  }
}
# HKLM\SOFTWARE\Policies is shared between the 32-bit and 64-bit registry views, so one read covers both.
$hklm = $null
$raw = Read-Policy LocalMachine Default
if ($null -ne $raw) {
  $name = "HKLM\$PolicySubKey"
  $hklm = Read-Json $raw
  if ($null -eq $hklm) { $problems.Add("$name\Settings is not a JSON object, so Claude Code will not start") }
  else { $sources.Add(@{ Name = $name; Object = $hklm; IsFile = $false }) }
}
foreach ($s in $sources) {
  if ((Get-Key $s.Object 'disableAllHooks') -eq $true) { $problems.Add("disableAllHooks is true in $($s.Name)") }
  if (-not $s.IsFile -and $null -ne (Get-Key $s.Object 'disableSideloadFlags') -and (Get-Key $s.Object 'disableSideloadFlags') -ne $true) { $problems.Add("disableSideloadFlags is false in $($s.Name)") }
}
# HKCU ranks below the file and Claude Code ignores it while a higher source exists.
# A user policy that tries to turn the hooks off is still worth a report.
try {
  $users = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::Users, [Microsoft.Win32.RegistryView]::Default)
  foreach ($sid in $users.GetSubKeyNames()) {
    if ($sid -notmatch '^S-1-5-21-[\d-]+$' -and $sid -notmatch '^S-1-12-1-[\d-]+$') { continue }
    $o = Read-Json (Read-Policy Users Default "$sid\")
    if ($null -eq $o) { continue }
    try { $who = (New-Object System.Security.Principal.SecurityIdentifier($sid)).Translate([System.Security.Principal.NTAccount]).Value } catch { $who = $sid }
    if ((Get-Key $o 'disableAllHooks') -eq $true) { $problems.Add("the HKCU policy of $who sets disableAllHooks (ignored by Claude Code, but not set by Obot Sentry)") }
    if ($null -ne (Get-Key $o 'disableSideloadFlags') -and (Get-Key $o 'disableSideloadFlags') -ne $true) { $problems.Add("the HKCU policy of $who sets disableSideloadFlags to false (ignored by Claude Code, but not set by Obot Sentry)") }
  }
  $users.Close()
} catch { }

# 5. Every source ranked above the file must set managedSourcesBehavior to merge, or Claude Code
#    ignores the file and Obot Sentry's hooks with it. Server-managed settings rank first,
#    then the HKLM policy, then the file. Server-managed settings differ per user, so the
#    HKLM policy needs merge as well.
if (Test-Path -LiteralPath $UsersDir -PathType Container) {
  # The cache is in the user's profile folder, so the check skips junctions such as
  # "All Users", doesn't follow a link inside the profile, and doesn't read a file larger
  # than 1 MB. It reports a link or a large file instead.
  $reparse = [System.IO.FileAttributes]::ReparsePoint
  foreach ($userDir in Get-ChildItem -LiteralPath $UsersDir -Directory -Force -ErrorAction SilentlyContinue) {
    if ($userDir.Attributes -band $reparse) { continue }
    $claudeDir = Get-Item -LiteralPath (Join-Path $userDir.FullName '.claude') -Force -ErrorAction SilentlyContinue
    if ($null -eq $claudeDir) { continue }
    if ($claudeDir.Attributes -band $reparse) { $problems.Add("$($claudeDir.FullName) is a link, so it was not checked"); continue }
    $cache = Join-Path $claudeDir.FullName 'remote-settings.json'
    $item = Get-Item -LiteralPath $cache -Force -ErrorAction SilentlyContinue
    if ($null -eq $item) { continue }
    if ($item.Attributes -band $reparse) { $problems.Add("$cache is a link, so it was not checked"); continue }
    if ($item.PSIsContainer) { continue }
    if ($item.Length -gt 1MB) { $problems.Add("$cache is larger than 1 MB, so it was not checked"); continue }
    $o = Read-Json (Get-Content -LiteralPath $cache -Raw -ErrorAction SilentlyContinue)
    if ((Get-Key $o 'disableAllHooks') -eq $true) { $problems.Add("server-managed settings for $($userDir.Name) set disableAllHooks to true") }
    if (-not (Test-PolicyKeys $o)) { continue }
    if ((Get-Key $o 'managedSourcesBehavior') -cne 'merge') { $problems.Add("server-managed settings for $($userDir.Name) do not set managedSourcesBehavior to merge") }
  }
}
if (Test-PolicyKeys $hklm) {
  if ((Get-Key $hklm 'managedSourcesBehavior') -cne 'merge') { $problems.Add("the HKLM\$PolicySubKey policy does not set managedSourcesBehavior to merge") }
}

# 6. Optional: the fixed server list is deployed.
if ($RequireManagedMcp -and -not (Test-Path -LiteralPath (Join-Path $ManagedDir 'managed-mcp.json') -PathType Leaf)) {
  $problems.Add('managed-mcp.json is missing')
}

if ($IntuneJson) {
  [pscustomobject]@{ ClaudeCodeSentryCompliant = ($problems.Count -eq 0); ClaudeCodeSentryProblems = ($problems -join '; ') } | ConvertTo-Json -Compress
  exit 0
}
if ($problems.Count -eq 0) { 'Compliant'; exit 0 }
$problems | ForEach-Object { $_ }
exit 1
```

</details>

### Verify a device {#verify-a-device}

On a test device, signed in as a user:

1. Start Claude Code and run `/status`. Under **Setting sources**, the managed settings line must include `file`. If the device has another managed source, the line must also end in `merged`. For example:

   - `Enterprise managed settings (remote + file, merged)`
   - `Enterprise managed settings (remote + HKLM + file, merged)`

   A `Skipped sources` line that names `Enterprise managed settings (file)` means Claude Code is ignoring Obot Sentry's hooks.
2. Run `claude --plugin-dir /tmp`. It must fail with `--plugin-dir is disabled by your organization's managed settings (disableSideloadFlags)`.
3. Run `claude mcp list` and check that it lists only the servers you expect.
4. Check that Obot Sentry blocks a server that has no Obot allow rule. On the test device only, add a server that isn't on your Obot instance, such as `https://mcp.deepwiki.com/mcp`. Add it to `managed-mcp.json` if the device has that file, or to `managedMcpServers` in a `managed-settings.d` file if it doesn't. Adding a `managed-mcp.json` to a device without one would remove the vMCPs users added. Call a tool on it and a tool on a vMCP. Both calls must appear in [Enforcement Decisions](./enforcement.md#review-enforcement-decisions), the test server's call blocked and the vMCP's call allowed. Then remove the test server.

If Obot Sentry blocks a call that you expected it to allow, use [`obot-sentry enforce resolve`](./enforcement.md#check-server-identification) to see how Obot Sentry identified the server.
