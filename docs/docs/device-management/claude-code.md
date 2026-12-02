---
title: "Claude Code reference deployment"
---

This guide shows how to deploy Claude Code on managed devices so that it uses only the MCP servers you approve. It combines three layers:

1. **Your MDM** installs configuration on the device, keeps it in place, and reports devices that drift.
2. **Claude Code's managed settings** decide which MCP servers Claude Code loads. Claude Code applies them itself, and users can't override them.
3. **Obot Sentry** checks each tool call against your Obot allowlist and records it. See [Policy enforcement](./enforcement.md).

Obot Sentry on its own works from the configuration Claude Code loads, so a user can get around it in the ways described in [Limitations](./enforcement.md#limitations). Managed settings close the gaps that come from Claude Code loading servers from places Obot Sentry doesn't check, because Claude Code refuses to load those servers at all.

We tested everything in this guide on macOS and Windows 11 with Claude Code 2.1.329 and Obot Sentry v0.1.12 (macOS) and v0.1.13 (Windows), with enforcement on. The setting names come from Anthropic's [managed MCP](https://code.claude.com/docs/en/managed-mcp) and [settings](https://code.claude.com/docs/en/settings) documentation. Check those pages against the Claude Code version you deploy.

This guide covers Claude Code only. Codex, Cursor, and Kiro have their own controls, or none, and aren't covered here.

## Requirements {#requirements}

- **Claude Code 2.1.274 or later.** Obot Sentry blocks every MCP tool call from earlier releases. See [Claude Code managed settings](./enforcement.md#claude-code-managed-settings). The `disableSideloadFlags` and `managedSourcesBehavior` settings in this guide need 2.1.242 or later. Earlier releases ignore them.
- **Obot Sentry with enforcement on.** Install it with your MDM as described in [Enroll devices](./enroll.md), and turn on enforcement as described in [Configure enforcement](./enforcement.md#configure-enforcement). Obot Sentry v0.1.12 and later install Claude Code's hooks in the managed settings file, which this guide depends on.
- **An MDM that can deliver files**, and optionally a configuration profile on macOS or a registry value on Windows.

## Choose an approach {#choose-an-approach}

| Approach | What it does | Use it when |
|----------|--------------|-------------|
| [Fixed server list](#fixed-server-list) (`managed-mcp.json`) | Claude Code loads only the servers in this file. Users can't add servers from any other source. | Every user can get the same servers, such as a set of Obot vMCPs. |
| [Allowlist](#allowlist) (`allowedMcpServers` in managed settings) | Users can add servers, but Claude Code loads only the ones that match your allowlist. | Users choose their own servers from an approved set, such as any vMCP on your Obot instance. |

Either way, the **All Obot-hosted MCP servers** [allow rule](./enforcement.md#allow-rules) in Obot allows tool calls to any server on your Obot instance's URL, so Obot vMCPs need no other allow rule. Obot matches the scheme, hostname, and port of its server URL. Add rules for any other servers you approve.

## File locations {#file-locations}

| File | macOS | Windows |
|------|-------|---------|
| Managed settings | `/Library/Application Support/ClaudeCode/managed-settings.json` | `C:\Program Files\ClaudeCode\managed-settings.json` |
| Managed settings drop-ins | `/Library/Application Support/ClaudeCode/managed-settings.d/*.json` | `C:\Program Files\ClaudeCode\managed-settings.d\*.json` |
| Fixed server list | `/Library/Application Support/ClaudeCode/managed-mcp.json` | `C:\Program Files\ClaudeCode\managed-mcp.json` |

Keep these points in mind:

- **Obot Sentry writes to `managed-settings.json`.** It adds its hooks and [plugin settings](./enforcement.md#claude-code-plugin-settings) to the file and keeps any other keys in it. If your MDM replaces the whole file, Obot Sentry's hooks are gone until its next [hook check](./enroll.md#hook-maintenance). Deliver your own settings as a drop-in instead, such as `managed-settings.d/50-obot.json`. Claude Code applies the drop-ins together with `managed-settings.json`, so your settings and Obot Sentry's hooks both apply.
- **Only administrators should be able to write these files.** On macOS, make them owned by root and not writable by others. On Windows, the Obot Sentry installer creates `C:\Program Files\ClaudeCode` with read and execute access for `BUILTIN\Users` and full control for SYSTEM and Administrators.
- **Claude Code doesn't read `C:\ProgramData\ClaudeCode\`.** Settings and a `managed-mcp.json` placed there have no effect.
- **Any user on the device can read these files**, so don't put secrets in them.
- **Validate the JSON before you deliver it.** If a managed settings file isn't a JSON object, Claude Code refuses to start and exits with `Managed settings document could not be parsed as a JSON object; none of its settings are in effect. Fix or remove it.` The same happens with a malformed MDM policy.

Claude Code picks up changes to these files in running sessions, without a restart.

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

- Claude Code loads no other MCP servers. User, project, and plugin servers are ignored, including plugins loaded with `--plugin-dir`.
- `claude mcp add` fails with `Cannot add MCP server: enterprise MCP configuration is active and has exclusive control over MCP servers`.
- Starting Claude Code with `--mcp-config` exits with `You cannot dynamically configure MCP servers when an enterprise MCP config is present`. `--strict-mcp-config` also exits with an error.
- claude.ai connectors are turned off. To turn them back on, set `"allowAllClaudeAiMcps": true` in managed settings. The same key in a user's own settings has no effect.
- If a user's configuration defines a server under the same name as a server in this file, Claude Code and Obot Sentry both use the entry in this file.
- Obot Sentry reads this file first and blocks a call to any server that isn't in it, with the reason `not in Claude Code's managed MCP configuration, which cannot be overridden`.

Because every server in this example is a remote Obot vMCP, there is no local package runner for a user to replace. Users sign in to Obot the first time they connect, and Obot's access controls decide which tools each user gets.

## Allowlist {#allowlist}

Deliver the allowlist as a managed settings drop-in, such as `managed-settings.d/50-obot.json`:

```json
{
  "allowManagedMcpServersOnly": true,
  "allowedMcpServers": [
    { "serverUrl": "https://obot.example.com/*" }
  ],
  "disableSideloadFlags": true
}
```

- `allowedMcpServers` lists the servers Claude Code may load. Each entry has one key: `serverUrl` (wildcards allowed), `serverCommand` (an exact command and argument list), or `serverName`. A `serverName` entry matches only the name a user gives the server, so it isn't a security control. Use `serverUrl` or `serverCommand`. An empty list allows no servers.
- `serverCommand` is an exact string match. On Windows, `C:/tools/server.exe` doesn't match `C:\tools\server.exe`, so write the command exactly as users configure it.
- `deniedMcpServers`, if you add it, blocks servers from any source. A denylist match always wins over the allowlist.
- `allowManagedMcpServersOnly` makes the managed allowlist the only one Claude Code uses. Without it, Claude Code also honors `allowedMcpServers` entries in a user's own settings.
- `disableSideloadFlags` makes Claude Code reject `--mcp-config`, `--plugin-dir`, `--plugin-url`, `--agents`, and the `CLAUDE_CODE_PLUGIN_DIRS` environment variable at startup. Obot Sentry already sets it while enforcement is on. Setting it in your own policy keeps it in place if enforcement is turned off.

With `allowManagedMcpServersOnly` on, Claude Code applies the allowlist to servers from every source: user and project configuration, installed plugins, `--plugin-dir`, `--mcp-config`, and claude.ai connectors. Claude Code shows a warning such as `MCP server blocked by enterprise policy` for each server it skips. `--strict-mcp-config` still starts, but the allowlist applies to its servers too.

The allowlist also stops a user from shadowing an allowed server, which is how a user can otherwise get around Obot Sentry. In our tests:

- When `--mcp-config` redefined an allowed server's name with a blocked URL or command, Claude Code skipped the redefinition and used the allowed entry. Obot Sentry checked the same entry.
- When a project `.mcp.json` redefined an allowed user server's name, Claude Code dropped the name entirely, so nothing could call it.
- Without the allowlist, the redefined server ran while Obot Sentry checked and allowed the original vMCP.

## Hooks {#hooks}

Obot Sentry v0.1.12 and later install Claude Code's hooks in the managed settings file. You can set `allowManagedHooksOnly` so that Claude Code ignores hooks that users add themselves, without turning off Obot Sentry's:

| Managed setting | Obot Sentry's hooks | Hooks in `~/.claude/settings.json` |
|-----------------|---------------------|------------------------------------|
| None | Run | Run |
| `"allowManagedHooksOnly": true` | Run | Ignored |
| `"strictPluginOnlyCustomization": ["hooks"]` | Run | Ignored |
| `"strictPluginOnlyCustomization": true` | Run | Ignored |

`strictPluginOnlyCustomization` set to `true` also locks MCP configuration, so Claude Code ignores every user and project server and turns off plugins installed from local marketplaces. Use `allowManagedHooksOnly` unless you want that.

Obot Sentry v0.1.11 and earlier install their hooks in `~/.claude/settings.json`. On those releases, each of these settings turns off auditing and enforcement. Upgrade Obot Sentry before you set them.

Never set `"disableAllHooks": true` in any managed source. It turns off Obot Sentry's hooks.

## Managed settings sources {#managed-settings-sources}

Claude Code can read managed settings from several sources. By default, it applies only the highest-ranked one, and ignores the managed settings file, including Obot Sentry's hooks, when a higher source is present. [Managed settings sources](./enforcement.md#claude-code-managed-settings-sources) explains the ranking.

This affects you if you also deliver Claude Code settings through a configuration profile in the `com.anthropic.claudecode` domain on macOS, the `HKLM\SOFTWARE\Policies\ClaudeCode` registry key on Windows, or server-managed settings. In our tests, an MDM policy containing nothing but an unrelated setting such as `{"cleanupPeriodDays": 30}` was enough to stop Obot Sentry's hooks from running, and calls to unapproved servers went through. `managed-mcp.json` still applied.

To prevent this:

- **Set `"managedSourcesBehavior": "merge"` in every MDM policy you deliver**, the macOS profile and the Windows registry value, even if your server-managed settings already set it. A user can skip server-managed settings, for example by setting `ANTHROPIC_BASE_URL` in their own environment or in the `env` block of `~/.claude/settings.json`, which needs no administrator rights. When they do, a `merge` set only in server-managed settings no longer applies, and an MDM policy without `merge` hides the managed settings file again.
- **Put your MCP settings in the managed settings file or its drop-ins**, not only in a higher source. Obot Sentry reads servers only from the file, as described in [Managed settings sources](./enforcement.md#claude-code-managed-settings-sources).

On Windows, Claude Code also reads `HKCU\SOFTWARE\Policies\ClaudeCode`, which users can write. It ranks below the managed settings file, so it applies only when the file doesn't exist and can't override Obot Sentry's hooks.

## Claude desktop app servers {#claude-desktop-app-servers}

The Claude desktop app gives its Claude Code sessions built-in MCP servers, such as its browser, terminal, and device simulators. The **All built-in agent MCP servers** [allow rule](./enforcement.md#allow-rules) allows their tool calls by name.

Any Agent SDK app can register its own server under one of those names, and neither Claude Code's hook nor Obot Sentry can tell the two apart. While **All built-in agent MCP servers** or **Everything** is on, Obot allows that server's calls. See [What a determined user can get around](./enforcement.md#what-a-determined-user-can-get-around).

If users can run Agent SDK apps you don't trust, turn off **All built-in agent MCP servers**. Obot then blocks the desktop app's built-in servers along with any server that copies their names. `computer-use` and `claude-in-chrome` in the Claude Code CLI are blocked too.

## Deliver and monitor with your MDM {#deliver-and-monitor-with-your-mdm}

1. Deploy Obot Sentry with enforcement on by following the `INSTRUCTIONS.md` in your device configuration download. See [Enroll devices](./enroll.md).
2. Deploy `managed-mcp.json`, your managed settings drop-in, or both, to the [file locations](#file-locations) above, writable only by administrators.
3. If you deliver an MDM policy for Claude Code, add `"managedSourcesBehavior": "merge"` to it. See [Managed settings sources](#managed-settings-sources).
4. Add a [compliance check](#compliance-checks) that reports devices where the managed settings or Obot Sentry's hook are missing.
5. [Verify the deployment](#verify-the-deployment) on a test device.

### Compliance checks {#compliance-checks}

These scripts report a device as out of compliance when any of the following is true:

- Obot Sentry or its Claude Code `PreToolUse` hook is missing.
- Neither `managed-mcp.json` nor `allowManagedMcpServersOnly` restricts MCP servers.
- A Claude Code MDM policy is present without `managedSourcesBehavior` set to `merge`.
- A managed settings file can be written by non-administrators.

The Windows script also checks that enforcement is on in Obot Sentry's settings and that the registry policy is valid JSON. Adjust either script to match the settings you deliver.

<details>
<summary>macOS: Jamf Pro extension attribute or Intune custom attribute</summary>

Use it as a Jamf Pro extension attribute with the String data type, or as an Intune custom attribute for macOS. It prints `Compliant` or `Non-compliant:` followed by the problems it found.

```bash
#!/bin/bash
# Claude Code + Obot Sentry compliance check for macOS.
# Jamf: Extension Attribute (string). Intune: macOS shell script / custom attribute.
# Prints one <result>…</result> line; "Compliant" or "Non-compliant: <reasons>".
DIR="/Library/Application Support/ClaudeCode"
SETTINGS="$DIR/managed-settings.json"
PLIST="/Library/Managed Preferences/com.anthropic.claudecode.plist"
problems=()

get() { /usr/bin/plutil -extract "$2" raw -o - "$1" 2>/dev/null; }

# Sentry's enforcement hook (obot-sentry v0.1.12+ writes it to managed-settings.json).
[[ -x /usr/local/bin/obot-sentry ]] || problems+=("obot-sentry missing")
/usr/bin/grep -qs 'obot-sentry enforce --agent claude-code' "$SETTINGS" \
  || problems+=("Sentry PreToolUse hook missing from managed-settings.json")

# An MCP restriction: managed-mcp.json, or allowManagedMcpServersOnly in a file, drop-in, or profile.
locked=""
[[ -f "$DIR/managed-mcp.json" ]] && locked=1
for src in "$SETTINGS" "$DIR"/managed-settings.d/*.json "$PLIST"; do
  [[ -f "$src" && "$(get "$src" allowManagedMcpServersOnly)" == "true" ]] && locked=1
done
[[ -n "$locked" ]] || problems+=("no managed-mcp.json or allowManagedMcpServersOnly")

# A Claude Code MDM profile outranks the file; under the default first-wins it hides Sentry's hooks.
if [[ -f "$PLIST" && "$(get "$PLIST" managedSourcesBehavior)" != "merge" ]]; then
  problems+=("com.anthropic.claudecode profile without managedSourcesBehavior=merge")
fi

# Policy files must be root-owned and not writable by others.
for f in "$SETTINGS" "$DIR/managed-mcp.json" "$DIR"/managed-settings.d/*.json; do
  [[ -f "$f" ]] || continue
  [[ "$(/usr/bin/stat -f %Su "$f")" == root ]] || problems+=("$(basename "$f") not owned by root")
  [[ "$(/usr/bin/stat -f %Lp "$f")" =~ [2367]$ ]] && problems+=("$(basename "$f") world-writable")
done

if (( ${#problems[@]} )); then
  (IFS=';'; echo "<result>Non-compliant: ${problems[*]}</result>")
else
  echo "<result>Compliant</result>"
fi
```

</details>

<details>
<summary>Windows: Intune detection or custom compliance script</summary>

Use it as an Intune Remediations detection script or a custom compliance discovery script. Run it as SYSTEM in 64-bit PowerShell. It prints one JSON object and exits with 0 when the device is compliant and 1 when it isn't.

```powershell
# Claude Code + Obot Sentry compliance check for Windows.
# Intune: use as a Remediations detection script, or as a custom compliance
# discovery script (it prints one compressed JSON object). Run it as SYSTEM in
# 64-bit PowerShell. Exit code 0 = compliant, 1 = non-compliant.
$ErrorActionPreference = 'Stop'
$dir      = 'C:\Program Files\ClaudeCode'
$settings = Join-Path $dir 'managed-settings.json'
$mcp      = Join-Path $dir 'managed-mcp.json'
$dropins  = @(Get-ChildItem (Join-Path $dir 'managed-settings.d') -Filter *.json -File -ErrorAction SilentlyContinue)
$sentry   = 'C:\Program Files\Obot\obot-sentry\obot-sentry.exe'
$problems = New-Object System.Collections.Generic.List[string]

function Read-Json([string]$path) {
    try { return Get-Content -Raw -LiteralPath $path | ConvertFrom-Json } catch { $problems.Add("$(Split-Path -Leaf $path) is not valid JSON"); return $null }
}

# Sentry is installed, enforcing, and its PreToolUse hook is in managed-settings.json.
if (-not (Test-Path -LiteralPath $sentry)) { $problems.Add('obot-sentry.exe missing') }
$sentryCfg = Get-ItemProperty 'HKLM:\SOFTWARE\Obot\obot-sentry' -ErrorAction SilentlyContinue
if ($sentryCfg.EnforcementEnabled -ne 1) { $problems.Add('Sentry EnforcementEnabled is not 1') }
$main = if (Test-Path -LiteralPath $settings) { Read-Json $settings } else { $null }
$hook = $main.hooks.PreToolUse | ForEach-Object { $_.hooks } |
    Where-Object { $_.command -like '*obot-sentry.exe*enforce --agent claude-code*' }
if (-not $hook) { $problems.Add('Sentry PreToolUse hook missing from managed-settings.json') }

# An MCP restriction: managed-mcp.json, or allowManagedMcpServersOnly in the file, a drop-in, or HKLM policy.
$hklmJson = (Get-ItemProperty 'HKLM:\SOFTWARE\Policies\ClaudeCode' -ErrorAction SilentlyContinue).Settings
$hklm = $null
if ($hklmJson) { try { $hklm = $hklmJson | ConvertFrom-Json } catch { $problems.Add('HKLM ClaudeCode Settings is not valid JSON (Claude Code will not start)') } }
$sources = @($main, $hklm) + @($dropins | ForEach-Object { Read-Json $_.FullName })
$locked = (Test-Path -LiteralPath $mcp) -or [bool]($sources | Where-Object { $_.allowManagedMcpServersOnly -eq $true })
if (-not $locked) { $problems.Add('no managed-mcp.json or allowManagedMcpServersOnly') }

# HKLM policy outranks the file. Under the default first-wins it hides Sentry's hooks unless it sets merge.
if ($hklm) {
    $policyKeys = @($hklm.PSObject.Properties.Name | Where-Object { $_ -notin 'managedSourcesBehavior', 'wslInheritsWindowsSettings' })
    if ($policyKeys.Count -gt 0 -and $hklm.managedSourcesBehavior -ne 'merge') {
        $problems.Add('HKLM\SOFTWARE\Policies\ClaudeCode without managedSourcesBehavior=merge')
    }
}

# Policy files must not be writable by non-admins.
$userSids = 'S-1-1-0', 'S-1-5-11', 'S-1-5-32-545', 'S-1-5-4'   # Everyone, Authenticated Users, Users, INTERACTIVE
# WriteData/CreateFiles, AppendData/CreateDirectories, WriteExtendedAttributes, DeleteSubdirectoriesAndFiles,
# WriteAttributes, Delete, ChangePermissions, TakeOwnership, GENERIC_ALL, GENERIC_WRITE
$write = 0x2 -bor 0x4 -bor 0x10 -bor 0x40 -bor 0x100 -bor 0x10000 -bor 0x40000 -bor 0x80000 -bor 0x10000000 -bor 0x40000000
foreach ($f in @($dir, $settings, $mcp) + @($dropins | ForEach-Object FullName)) {
    if (-not (Test-Path -LiteralPath $f)) { continue }
    $acl = Get-Acl -LiteralPath $f
    foreach ($r in $acl.Access) {
        $sid = try { $r.IdentityReference.Translate([Security.Principal.SecurityIdentifier]).Value } catch { '' }
        if ($r.AccessControlType -eq 'Allow' -and $sid -in $userSids -and ($r.FileSystemRights -band $write)) {
            $problems.Add("$(Split-Path -Leaf $f) writable by $($r.IdentityReference)"); break
        }
    }
}

$result = [ordered]@{ ClaudeCodeCompliant = ($problems.Count -eq 0); Problems = ($problems -join '; ') }
$result | ConvertTo-Json -Compress
if ($problems.Count) { exit 1 } else { exit 0 }
```

</details>

### Verify the deployment {#verify-the-deployment}

On a test device:

1. Run `/status` in Claude Code. It should list **Enterprise managed settings** with the sources it applied in parentheses, such as `(file)` on a device with only the managed settings file, or `(HKLM + file, merged)` on a Windows device that also has a registry policy with `merge`. If the file is missing from the parentheses, or a `Skipped sources:` line lists it, Claude Code isn't applying Obot Sentry's hooks. `claude doctor` doesn't show this.
2. Run `claude mcp list` and check that only the servers you expect are listed.
3. Make a tool call to an Obot vMCP and confirm that it appears in [Enforcement Decisions](./enforcement.md#review-enforcement-decisions) as allowed.
4. Try to start Claude Code with `--mcp-config` and confirm that it exits with an error.

## Server-managed settings {#server-managed-settings}

On a Claude for Teams or Claude for Enterprise plan, an organization owner can also deliver Claude Code settings from **Organization settings > Claude Code > Managed settings** in Claude. See Anthropic's [server-managed settings documentation](https://code.claude.com/docs/en/server-managed-settings). They can carry `allowedMcpServers`, `deniedMcpServers`, and `managedSourcesBehavior`.

Server-managed settings apply only to sessions signed in to your organization. A user can skip them by signing in to another organization, by using an API key, Amazon Bedrock, or Google Vertex AI, or by setting `ANTHROPIC_BASE_URL`. Use them in addition to the managed settings file on managed devices, not instead of it. If they set anything besides `managedSourcesBehavior`, set `"managedSourcesBehavior": "merge"` in them too, so that Claude Code still applies the managed settings file while users are signed in to your organization.
