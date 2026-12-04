---
title: "Claude Code reference deployment"
---

This guide shows how to deploy Claude Code on managed devices so that it uses only the MCP servers you approve. It combines three layers:

1. **Your MDM** installs configuration on the device, keeps it in place, and reports devices that drift.
2. **Claude Code's managed settings** decide which MCP servers Claude Code loads. Claude Code applies them itself, and users can't override them.
3. **Obot Sentry** checks each tool call against your Obot allowlist and records the decision. See [Policy enforcement](./enforcement.md).

Managed settings close several of the gaps in [Limitations](./enforcement.md#limitations), because Claude Code refuses to load a server before Obot Sentry ever has to identify it.

We tested this guide with Claude Code 2.1.334 to 2.1.336 and Obot Sentry v0.1.16, on macOS and on Windows 11. The setting names come from Anthropic's [managed MCP](https://code.claude.com/docs/en/managed-mcp) and [settings](https://code.claude.com/docs/en/settings) documentation. Check those pages against the Claude Code version you deploy.

## How the layers fit together {#how-the-layers-fit-together}

When enforcement is on, Obot Sentry writes its hooks and two [plugin settings](./enforcement.md#claude-code-plugin-settings) to Claude Code's managed settings file, `managed-settings.json`. One of those settings, `disableSideloadFlags`, makes Claude Code refuse `--mcp-config`, `--plugin-dir`, `--plugin-url`, and `--agents`. You don't need to set it yourself.

Put your own managed settings in a file in the `managed-settings.d` folder next to `managed-settings.json`, such as `managed-settings.d/50-obot.json`. Claude Code merges every file in that folder with `managed-settings.json`, and Obot Sentry doesn't change the folder.

Managed settings decide which servers Claude Code loads. They don't replace the Obot allowlist. Obot Sentry still checks every call to a server that Claude Code loads, including servers you list in managed settings. The [**All Obot-hosted MCP servers**](./enforcement.md#allow-rules) rule allows calls to every vMCP on your Obot instance. Any other server you list needs its own allow rule.

## File locations {#file-locations}

| File | macOS | Windows |
|------|-------|---------|
| Managed settings | `/Library/Application Support/ClaudeCode/managed-settings.json` | `C:\Program Files\ClaudeCode\managed-settings.json` |
| Your managed settings | `/Library/Application Support/ClaudeCode/managed-settings.d/*.json` | `C:\Program Files\ClaudeCode\managed-settings.d\*.json` |
| Fixed server list | `/Library/Application Support/ClaudeCode/managed-mcp.json` | `C:\Program Files\ClaudeCode\managed-mcp.json` |

- Only administrators should be able to write these files and their folders. On macOS, root owns them. On Windows, SYSTEM and Administrators have full control, and Users can only read.
- Claude Code doesn't read the older `C:\ProgramData\ClaudeCode\` folder. Files there have no effect.
- Any user on the device can read these files, so don't put secrets in them.
- Claude Code applies changes to these files in sessions that are already running.

## Choose an approach {#choose-an-approach}

| Approach | What it does | Use it when |
|----------|--------------|-------------|
| [Fixed server list](#fixed-server-list) (`managed-mcp.json`) | Claude Code loads only the servers in the file. Users can't add servers from any source. | Every user gets the same servers, such as a set of Obot vMCPs. |
| [Allowlist](#allowlist) (`allowedMcpServers`) | Users add their own servers, and Claude Code loads only the ones that match your allowlist. | Users choose their servers from an approved set, such as any vMCP on your Obot instance. |
| [Managed servers](#managed-servers) (`managedMcpServers`) | Claude Code loads the servers you list next to the user's own servers. With an empty, locked allowlist, it loads only yours. | You want a fixed server list in a settings file, or you want to give every user some servers and keep their own. |

You can combine an approach with the allowlist. For example, deliver a fixed server list and also deny one of its servers with `deniedMcpServers`.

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

- Claude Code loads no other MCP servers. User, project, and plugin servers are ignored.
- claude.ai connectors are off, unless a managed settings file sets `"allowAllClaudeAiMcps": true`.
- Claude in Chrome is off. A session started with `--chrome` exits with an error, unless a managed settings file sets `"allowClaudeInChromeWithManagedMcp": true`.
- `--strict-mcp-config` fails with `You cannot use --strict-mcp-config when an enterprise MCP config is present`. `--mcp-config` fails as well. With enforcement on, the user sees the `disableSideloadFlags` message, because Claude Code checks that setting first.
- Servers in the file skip `allowedMcpServers`, but `deniedMcpServers` still removes them.

Obot Sentry reads servers with the `enterprise` scope from this file and checks each call against the Obot allowlist. A vMCP on your Obot instance is allowed by the **All Obot-hosted MCP servers** rule. A server in the file that isn't on your Obot instance is blocked until you add an allow rule for it.

When every server in the file is a remote Obot vMCP, there is no local package runner for a user to replace. Obot's access controls decide which tools each user gets.

## Allowlist {#allowlist}

Put the allowlist in a `managed-settings.d` file:

```json
{
  "allowManagedMcpServersOnly": true,
  "allowedMcpServers": [
    { "serverUrl": "https://obot.example.com/*" }
  ]
}
```

- `allowedMcpServers` lists the servers Claude Code may load. Each entry has one key: `serverUrl` (wildcards allowed), `serverCommand` (an exact command and argument list), or `serverName`. A `serverName` entry matches only the name a user gives a server, so it isn't a security control. Use `serverUrl` or `serverCommand`.
- An empty list allows no servers.
- A `serverUrl` pattern matches only the port it names. `https://obot.example.com/*` matches port 443 only. If your Obot instance uses another port, include it, as in `https://obot.example.com:8443/*`.
- `allowManagedMcpServersOnly` makes Claude Code ignore allowlist entries from user and project settings. Without it, a user can add an entry to `~/.claude/settings.json`, and Claude Code merges it into your allowlist.
- `deniedMcpServers` removes servers from any source, including `managed-mcp.json`. A denylist match wins over the allowlist.

Claude Code applies the allowlist to servers from every source, including user, project, and plugin configuration and claude.ai connectors in the Claude Code CLI. For the Claude desktop app, see [Claude desktop app](#claude-desktop-app).

What a user sees:

- At startup, Claude Code prints `Warning: claude.ai MCP servers blocked by enterprise policy:` followed by the connector names it filtered out.
- `claude mcp list` omits filtered servers and doesn't say why.
- `claude mcp add` for a server outside the allowlist fails with `not allowed by enterprise policy`.

Obot Sentry checks calls to the servers that pass the allowlist. A user's own entry for a vMCP arrives with the `user` scope, and the **All Obot-hosted MCP servers** rule allows it.

## Managed servers {#managed-servers}

`managedMcpServers` delivers servers from a managed settings file. It requires Claude Code 2.1.259 or later.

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
- The servers load next to the user's own servers. To load only yours, also set `"allowManagedMcpServersOnly": true` and `"allowedMcpServers": []` in the same file. This works as a fixed server list without `managed-mcp.json`.
- Calls arrive with the `managed` scope. Obot Sentry reads the server from `managed-settings.json` and the `managed-settings.d` folder, and checks the call against the Obot allowlist.

:::important
Define `managedMcpServers` only in `managed-settings.json` or a `managed-settings.d` file. Obot Sentry blocks calls to a server that only server-managed settings or an MDM policy delivers, and no allow rule can fix that. Don't define a server under the same name in two managed sources either. Claude Code runs the higher source's definition while Obot Sentry checks the file's.
:::

## Don't turn off Obot Sentry's hooks {#dont-turn-off-obot-sentrys-hooks}

Obot Sentry's hooks are in managed settings, so you can lock down hooks without losing them:

| Managed setting | Obot Sentry's hooks | Other effects |
|-----------------|---------------------|---------------|
| `"allowManagedHooksOnly": true` | Keep running | Claude Code ignores hooks from user and project settings. |
| `"strictPluginOnlyCustomization": ["hooks"]` | Keep running | Claude Code ignores hooks from user and project settings. MCP servers are unaffected. |
| `"strictPluginOnlyCustomization": true` | Keep running | Also stops user and project MCP servers from loading. Plugin servers, managed servers, and claude.ai connectors still load. |
| `"disableAllHooks": true` in any managed source | **Stop** | Claude Code runs every tool call with no check and no record. |

`allowManagedHooksOnly` is worth setting, because a user's own hooks run as the user and can change configuration between Obot Sentry's check and the call.

Never set `disableAllHooks` in a managed source, including a `managed-settings.d` file, an MDM policy, or server-managed settings. Obot Sentry doesn't detect it: `obot-sentry hook-install` still reports the hooks as unchanged. The [compliance check](#compliance-check) reports it. A user who sets `disableAllHooks` in their own settings turns off only their own hooks.

## Managed settings sources {#managed-settings-sources}

Claude Code can also receive managed settings from server-managed settings, an MDM policy, or a policy helper. These rank above `managed-settings.json`. By default, Claude Code applies only the highest-ranked source, so a device that receives one of them ignores Obot Sentry's hooks, `disableSideloadFlags`, and your `managed-settings.d` files. [Managed settings sources](./enforcement.md#claude-code-managed-settings-sources) describes the ranking.

:::important
If you deploy server-managed settings, an MDM policy, or a policy helper, set `"managedSourcesBehavior": "merge"` in the highest-ranked source that contains other settings. Without it, enforcement is off on that device and nothing in Obot shows it.
:::

In our tests, a device with server-managed settings and no `merge` accepted `--mcp-config` and ran calls that Obot recorded no decision for. `obot-sentry hook-install` reported the hooks as installed, and `claude doctor` didn't mention the skipped file. The only sign was in `/status`. See [Verify a device](#verify-a-device).

### MDM policy {#mdm-policy}

An MDM policy holds the same JSON keys as a managed settings file:

- **macOS:** a configuration profile with a `com.anthropic.claudecode` payload. macOS writes it to `/Library/Managed Preferences/com.anthropic.claudecode.plist`.
- **Windows:** a JSON string in the `Settings` value of `HKLM\SOFTWARE\Policies\ClaudeCode`, as `REG_SZ` or `REG_EXPAND_SZ`. The 32-bit and 64-bit registry views share this key.

On Windows:

- Validate the JSON before you deploy it. If the `Settings` value isn't a JSON object, Claude Code doesn't start. It prints `Managed settings document could not be parsed as a JSON object; none of its settings are in effect.`
- A policy that holds only `managedSourcesBehavior`, or an empty object, doesn't make Claude Code skip the file.
- Claude Code ignores `HKCU\SOFTWARE\Policies\ClaudeCode` while the managed settings file exists, so a user policy can't set `disableAllHooks` or `disableSideloadFlags: false`. A standard user can't write that key by default.

### Server-managed settings {#server-managed-settings}

On a Claude for Teams or Claude for Enterprise plan, an organization Owner can deliver settings from **Organization settings > Claude Code > Managed settings** in Claude. See Anthropic's [server-managed settings documentation](https://code.claude.com/docs/en/server-managed-settings).

- Set `"managedSourcesBehavior": "merge"` in them, as described above.
- A new session fetches changes when it starts.
- Server-managed settings apply only to users signed in to your organization. If a user signs in to another organization, that organization's settings can replace the managed settings file. To limit which organizations users can sign in to, set `forceLoginOrgUUID` as described in [Managed settings sources](./enforcement.md#claude-code-managed-settings-sources). We didn't test `forceLoginOrgUUID`.

## Connect to Obot vMCPs {#connect-to-obot-vmcps}

The first time a user calls a vMCP, Claude Code needs them to sign in to Obot:

1. The user runs `/mcp` in an interactive Claude Code session and chooses to authenticate the vMCP.
2. Claude Code opens a browser to Obot. The user signs in and approves the consent page.
3. `/mcp` shows the vMCP as connected, and its tool calls work.

- The sign-in needs an interactive session.
- On macOS, Claude Code stores the token in the user's keychain. A non-interactive shell, such as an SSH session, can't read it, and `claude mcp list` there reports `Couldn't read the stored credentials`.
- On Windows, Claude Code stores the token in `%USERPROFILE%\.claude\.credentials.json`, and later `claude -p` sessions use it.
- The sign-in fails with `403` until the user is in a group that the vMCP's profile names. Give each vMCP profile the groups of the users who will connect to it.

## Claude desktop app {#claude-desktop-app}

Obot Sentry's hooks run in the local Claude Code sessions of the Claude desktop app, and Obot records their decisions. Managed settings apply only in part:

| Server type | `managed-mcp.json` | Locked `allowedMcpServers` | Obot Sentry |
|-------------|--------------------|----------------------------|-------------|
| User and project servers | Removed | Filtered by URL | Checked against the Obot allowlist |
| The desktop app's own servers, such as `ccd_session` and `Claude Browser` | Stay | Stay | Decided by **All built-in agent MCP servers** |
| claude.ai connectors | Stay | Stay | Always blocked. A connector rule can't match them. |
| `claude-artifacts` and `easel` | Removed | Removed | Always blocked. See [#8657](https://github.com/obot-platform/obot/issues/8657). |

In the Claude Code CLI, managed settings remove claude.ai connectors. A connector allow rule needs the connector's full name, such as `claude.ai Claude Docs`, and works only in the CLI.

## Agent SDK apps {#agent-sdk-apps}

An Agent SDK app runs Claude Code under the same managed settings.

- An app that lists servers in its `mcpServers` option can't start, because the SDK passes them with `--mcp-config` and `disableSideloadFlags` refuses it.
- An app can still add servers after the session starts. `disableSideloadFlags` doesn't stop this. Obot Sentry blocks calls to those servers, because their scope is `dynamic` and it can't read their configuration.
- An app can register an in-process server under the name of a desktop app server, such as `terminal`. Obot Sentry can't tell the two apart, so **All built-in agent MCP servers** allows its calls.

On devices where users can run their own Agent SDK apps, turn off **All built-in agent MCP servers** unless users need the desktop app's servers or Claude in Chrome.

## Deliver and monitor with your MDM {#deliver-and-monitor-with-your-mdm}

1. Turn on enforcement and deploy Obot Sentry by following the `INSTRUCTIONS.md` in your install package. See [Configure enforcement](./enforcement.md#configure-enforcement) and [Enroll devices](./enroll.md).
2. Deploy your `managed-settings.d` file, `managed-mcp.json`, or both to the [file locations](#file-locations) above, writable only by administrators.
3. If you also deploy server-managed settings or an MDM policy, set `managedSourcesBehavior` to `merge` in them.
4. Add the [compliance check](#compliance-check) below to your MDM.
5. [Verify a test device](#verify-a-device) before you roll out more widely.

Obot Sentry restores its hooks and plugin settings in `managed-settings.json` at each [hook check](./enroll.md#hook-maintenance). It doesn't restore your `managed-settings.d` files or `managed-mcp.json`, so use your MDM to keep them in place.

### Compliance check {#compliance-check}

These scripts report a device as out of compliance when:

- `managed-settings.json` is missing, can be written by non-administrators, or lacks Obot Sentry's `PreToolUse` enforcement hook or plugin settings.
- A managed source sets `disableAllHooks` to `true` or `disableSideloadFlags` to `false`.
- Server-managed settings or an MDM policy rank above the file without `managedSourcesBehavior: merge`.
- Optionally, `managed-mcp.json` is missing.

Each script prints one line for each problem and exits with status 1, or prints `Compliant` and exits with status 0. Run it as root on macOS, or as SYSTEM or an administrator on Windows.

Limits:

- The server-managed settings check reads each user's cached `remote-settings.json` in their Claude configuration folder, and the user can edit that file.
- On Windows, the `HKCU` check covers only users whose registry hive is loaded.
- We tested the scripts from a root shell on macOS and from a shell and a SYSTEM scheduled task on Windows. We didn't test them from Jamf Pro or Intune. Adapt the output to your MDM, such as a Jamf Pro extension attribute or an Intune custom compliance policy.

<details>
<summary>macOS: check-claude-code-sentry.sh</summary>

Set `REQUIRE_MANAGED_MCP=1` to also require `managed-mcp.json`. The script uses only `plutil`, which reads JSON as well as plists.

```bash
#!/bin/bash
# Compliance check for Claude Code with Obot Sentry tool call enforcement on macOS.
# Run as root from an MDM. Prints one line per problem and exits 1, or prints
# "Compliant" and exits 0. Set REQUIRE_MANAGED_MCP=1 to also require managed-mcp.json.
#
# The CLAUDE_MANAGED_DIR, CLAUDE_MDM_PLIST and USERS_DIR variables override the
# default paths, for testing the script against fixture files.
#
# Uses only plutil, which reads JSON as well as plists, so it needs no Python or jq.

DIR="${CLAUDE_MANAGED_DIR:-/Library/Application Support/ClaudeCode}"
FILE="$DIR/managed-settings.json"
DROPINS="$DIR/managed-settings.d"
MDM_PLIST="${CLAUDE_MDM_PLIST:-/Library/Managed Preferences/com.anthropic.claudecode.plist}"
USERS_DIR="${USERS_DIR:-/Users}"
problems=()

# value <file> <key path>: prints the raw value, or nothing if the key is absent.
value() { plutil -extract "$2" raw -o - "$1" 2>/dev/null; }
# has_policy_keys <file>: true if the file sets anything other than the control keys.
has_policy_keys() {
  plutil -convert json -o - "$1" 2>/dev/null | tr ',{' '\n\n' |
    grep -o '^ *"[A-Za-z]*" *:' | grep -v -E '"(managedSourcesBehavior|wslInheritsWindowsSettings)"' | grep -q .
}

# 1. The managed settings file exists and only root can write it.
if [ ! -f "$FILE" ]; then
  problems+=("managed-settings.json is missing")
else
  [ "$(stat -f %Su "$FILE")" = "root" ] || problems+=("managed-settings.json is not owned by root")
  case "$(stat -f %Sp "$FILE")" in ?????w????|????????w?) problems+=("managed-settings.json is writable by non-root users") ;; esac

  # 2. Obot Sentry's enforcement hook is installed.
  plutil -extract hooks.PreToolUse json -o - "$FILE" 2>/dev/null | grep -q 'obot-sentry enforce' ||
    problems+=("Obot Sentry's PreToolUse enforcement hook is missing from managed-settings.json")

  # 3. The plugin settings that Obot Sentry writes are in place.
  [ "$(value "$FILE" disableSideloadFlags)" = "true" ] || problems+=("disableSideloadFlags is not true in managed-settings.json")
  plutil -extract blockedMarketplaces json -o - "$FILE" 2>/dev/null | grep -q '"skills-dir"' ||
    problems+=("blockedMarketplaces has no skills-dir entry in managed-settings.json")
fi

# 4. No managed source turns hooks off or re-enables sideload flags.
for f in "$FILE" "$DROPINS"/*.json "$MDM_PLIST"; do
  [ -f "$f" ] || continue
  [ "$(value "$f" disableAllHooks)" = "true" ] && problems+=("disableAllHooks is true in $f")
  [ "$f" != "$FILE" ] && [ "$(value "$f" disableSideloadFlags)" = "false" ] && problems+=("disableSideloadFlags is false in $f")
done

# 5. A source ranked above the file must set managedSourcesBehavior to merge,
#    or Claude Code ignores the file and Obot Sentry's hooks with it.
#    Server-managed settings rank first, then the MDM policy, then the file.
remote_found=0
for home in "$USERS_DIR"/*; do
  cache="$home/.claude/remote-settings.json"
  [ -f "$cache" ] && has_policy_keys "$cache" || continue
  remote_found=1
  [ "$(value "$cache" managedSourcesBehavior)" = "merge" ] ||
    problems+=("server-managed settings for $(basename "$home") do not set managedSourcesBehavior to merge")
done
if [ "$remote_found" = 0 ] && [ -f "$MDM_PLIST" ] && has_policy_keys "$MDM_PLIST"; then
  [ "$(value "$MDM_PLIST" managedSourcesBehavior)" = "merge" ] ||
    problems+=("the com.anthropic.claudecode MDM policy does not set managedSourcesBehavior to merge")
fi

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

The script runs in Windows PowerShell 5.1, 32-bit or 64-bit. Pass `-RequireManagedMcp` to also require `managed-mcp.json`. Pass `-IntuneJson` to print one JSON object with the keys `ClaudeCodeSentryCompliant` and `ClaudeCodeSentryProblems`, for an Intune custom compliance discovery script.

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

# 1. The managed settings file exists and only administrators can write it.
$settings = $null
if (-not (Test-Path -LiteralPath $file -PathType Leaf)) {
  $problems.Add('managed-settings.json is missing')
} else {
  foreach ($p in @($ManagedDir, $file)) {
    $w = @(Get-NonAdminWriters $p)
    if ($w.Count -gt 0) { $problems.Add("$p is writable by non-administrators: " + ($w -join ', ')) }
  }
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
    $o = Read-Json (Get-Content -LiteralPath $f.FullName -Raw)
    if ($null -eq $o) { $problems.Add("$($f.FullName) is not a JSON object"); continue }
    $w = @(Get-NonAdminWriters $f.FullName)
    if ($w.Count -gt 0) { $problems.Add("$($f.FullName) is writable by non-administrators: " + ($w -join ', ')) }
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

# 5. A source ranked above the file must set managedSourcesBehavior to merge, or Claude Code
#    ignores the file and Obot Sentry's hooks with it. Server-managed settings rank first,
#    then the HKLM policy, then the file.
$remoteFound = $false
if (Test-Path -LiteralPath $UsersDir -PathType Container) {
  foreach ($userDir in Get-ChildItem -LiteralPath $UsersDir -Directory -Force -ErrorAction SilentlyContinue) {
    $cache = Join-Path $userDir.FullName '.claude\remote-settings.json'
    if (-not (Test-Path -LiteralPath $cache -PathType Leaf)) { continue }
    $o = Read-Json (Get-Content -LiteralPath $cache -Raw -ErrorAction SilentlyContinue)
    if (-not (Test-PolicyKeys $o)) { continue }
    $remoteFound = $true
    if ((Get-Key $o 'managedSourcesBehavior') -cne 'merge') { $problems.Add("server-managed settings for $($userDir.Name) do not set managedSourcesBehavior to merge") }
  }
}
if (-not $remoteFound -and (Test-PolicyKeys $hklm)) {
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

1. Start Claude Code and run `/status`. Under **Setting sources**, the managed settings line must include `file`. If the device has another managed source, the line must also end in `merged`, such as `Enterprise managed settings (remote + file, merged)` or `Enterprise managed settings (remote + HKLM + file, merged)`. A `Skipped sources` line that names `Enterprise managed settings (file)` means Claude Code is ignoring Obot Sentry's hooks.
2. Run `claude --mcp-config '{}'`. It must fail with `--mcp-config is disabled by your organization's managed settings (disableSideloadFlags)`.
3. Run `claude mcp list` and check that it lists only the servers you expect.
4. Call a tool on an approved server and a tool on a server you haven't approved. Both calls must appear in [Enforcement Decisions](./enforcement.md#review-enforcement-decisions), one allowed and one blocked.

If a call is blocked that you expected to be allowed, use [`obot-sentry enforce resolve`](./enforcement.md#check-server-identification) to see how Obot Sentry identified the server.

## Not yet verified {#not-yet-verified}

We didn't test these parts of the deployment:

- Delivering an MDM policy or the compliance check from Jamf Pro, Intune, or Group Policy. A configuration profile installed by hand on macOS and a registry policy written by hand on Windows both worked.
- `forceLoginOrgUUID`.
- An MDM policy as the highest-ranked source without `merge` in a signed-in session. Claude Code skipped the managed settings file in a session with no account, and server-managed settings without `merge` turned off Obot Sentry's hooks in a signed-in session.
