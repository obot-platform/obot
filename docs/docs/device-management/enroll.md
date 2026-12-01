---
title: "Enroll devices"
---

## Configuration {#configuration}

The Configuration view sets up [Obot Sentry](https://github.com/obot-platform/obot-sentry), a lightweight agent that enrolls workstations with Obot and enables device scanning, local agent audit logs, and optional tool call enforcement on enrolled devices.

On first visit, select **Get Started** to create the device configuration, then follow the numbered install guide:

1. **Generate an enrollment key.** New devices enroll with your Obot server using this key. The credential is revealed once, when the key is created.
2. **Select your installation method.** How Obot Sentry is delivered to your devices.
3. **Select an operating system.** The operating system your devices run.
4. **Download the install artifacts.** A ZIP package for the selected installation method and operating system.
5. **Follow the install instructions.** The steps match your selections and show where to put the enrollment key.

Once Obot Sentry is installed and enrolled, devices begin reporting to Obot and appear in the other Device Management views.

### Installation methods {#installation-methods}

Installation methods and operating systems vary by Obot Sentry release. The current release supports:

| Installation method | Operating system | What the download contains |
|---------------------|------------------|----------------------------|
| Do it Yourself | Windows | An MSI that sets up automatic scanning and hook maintenance, and handles upgrades and uninstalls. A standalone `obot-sentry.exe` is also included for running one-off scans or installing hooks manually. |
| Do it Yourself | macOS | A `.pkg` installer that sets up automatic scanning and hook maintenance, an uninstall script, and a standalone `obot-sentry` binary for running scans and installing hooks manually. |
| Microsoft Intune | Windows | An `.intunewin` package to deploy as a Windows app (Win32) from the Intune admin center. Assigned device groups install Obot Sentry on their next check-in, then scan and maintain hooks automatically. |
| Microsoft Intune | macOS | A `.pkg` installer, a configuration profile with your settings, a privacy preferences (PPPC) profile, and an uninstall script to deploy from the Intune admin center. |
| Jamf Pro | macOS | A `.pkg` installer, a configuration profile with your settings, a privacy preferences (PPPC) profile, and an uninstall script to deploy from Jamf Pro. |

Each download's install instructions cover installing, configuring the enrollment key, and uninstalling for that method and operating system.

### Hook maintenance {#hook-maintenance}

The installers register a scheduled job that runs as SYSTEM on Windows and as root on macOS. Every 5 minutes, and at startup, it checks whether the hooks are due for a check. They are due once the [hook check interval](#settings-and-updates) has passed, and right away after a restart, a new or removed user profile, a change to the enforcement setting, an Obot Sentry upgrade, or a failed check. A check restores any missing or modified Obot Sentry hooks in the machine-wide client files and in every local user's files, whether or not the user is signed in, and leaves other hooks in place.

Each check logs the hooks it changed, and any failures, to `hook-install.log`. The log and the schedule state (`schedule.json`) are in a folder only administrators can write: `/Library/Application Support/obot/obot-sentry-hook-install` on macOS and `C:\Program Files\Obot\obot-sentry\hook-install` on Windows.

### Enrollment keys {#enrollment-keys}

- Keys can be named and given an expiration date. The default expiration is one year.
- Revoking a key stops new devices from enrolling with it. Already-enrolled devices are unaffected.
- New devices cannot enroll until at least one key exists.
- New devices cannot enroll once your license's device limit is reached. Remove devices you no longer use from the [Devices](./inventory.md#devices-1) view to free their seats.

### Settings and updates {#settings-and-updates}

Open the agent settings (the gear icon) to review or change how Obot Sentry behaves on your devices.

The available settings also vary by Obot Sentry release. The current release has:

| Setting | Description | Default |
|---------|-------------|---------|
| Scan interval (minutes) | How often each signed-in user's device submits a scan. Accepts 15–1440 minutes. | 60 |
| Hook check interval (minutes) | How often each device verifies its managed agent hooks and repairs any that are missing or modified. See [Hook maintenance](#hook-maintenance). Accepts 5–1440 minutes. | 15 |

Use **Check for updates** to pick up new Obot Sentry releases. If an Update available badge appears, save the agent settings to rebuild your downloads with the new release.
