# Semper v0.2.0

A Grok bot can now ask for your approval in Semper before it acts. You see exactly what it wants to do, and approve or deny it from the same Inbox as everything else. Everything not listed here is as in [0.1.1](https://github.com/dalton-hq/semper/releases/tag/v0.1.1).

## If you have an older version

- **The app, 0.1.1** - Click **Restart to update** when it shows, or **Check now** in Settings, Version.
- **The app, 0.1.0** - Run the [install command](#get-it) once, or download the new version below. From then on the app updates itself.
- **The `semper` command** - Run `semper update`.

**Then, for Grok Bot:** copy the skill again in Settings, Connections, Grok Bot, and ask one bot to save it over the old one. Your bots share it, and your routines work as they are. If a bot does not find `semper_ask_approval`, remove the Semper connector in Grok Bot and add it again, with the same address and key. Semper showed the key only once: if you did not keep it, click **Make a new key** in the same place and paste that one.

## What is new

- **Approve it in Semper first.** Tell a bot "Ask for my approval in Semper before you send, publish, pay or delete anything." Its request comes to your Inbox with what it wants to do and all of it: the full message, the command, the amount.
- **Approve once, Deny, or say what to change.** Your answer goes back through the bot's Semper inbox routine and starts a run, or waits in Semper until the bot checks in. A yes covers exactly what you saw, once.
- **No answer is never a yes.** Neither is a request you dismissed, one that ended, or words alone.
- **Agents on your computer too.** One you connected with `semper connect`, such as Claude Code or Codex, asks the same way and can wait for your answer.
- **Clearer notifications.** One for an approval says "Asks for your approval: ...", so it does not read as something already done.

## What it does not do

- **It does not answer Grok Bot's own approval cards.** Grok Bot has no documented way for another app to do that, so those stay in Grok Bot. It may still show its own card for something you approved in Semper.
- **It does not hold a bot to it.** The bot asks because you and the skill tell it to. Semper cannot stop one that acts without asking. Leave Grok Bot's own approvals on for what must never happen without you.
- **It has not run against a real Grok Bot account yet.** The whole loop is tested, but against stand-ins. If you try it, please tell us how it goes in an [issue](https://github.com/dalton-hq/semper/issues).

[Connect Grok Bot](https://github.com/dalton-hq/semper/blob/v0.2.0/docs/GROKBOT_OFFICIAL.md) has the setup, step by step.

## Get it

On a Mac or on Linux, one line in a terminal. On a Mac with Apple silicon it installs the app and the `semper` command, elsewhere the command.

```sh
curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh
```

Or download it:

| System | File | Note |
| --- | --- | --- |
| macOS, Apple silicon | `Semper-0.2.0-mac-arm64.dmg` | Signed and notarized, so it opens with no warning. macOS 13 or newer |
| Windows 10 and 11, x64 | `Semper-0.2.0-win-x64.exe` | Installs for you only, no administrator needed. Not signed yet, so Windows may warn first |
| Linux, x64 | `Semper-0.2.0-linux-x86_64.AppImage`, `Semper-0.2.0-linux-amd64.deb` | |
| Linux, arm64 | `Semper-0.2.0-linux-arm64.AppImage`, `Semper-0.2.0-linux-arm64.deb` | |
| The `semper` command | `semper_0.2.0_<os>_<arch>.tar.gz`, `.zip` on Windows | macOS arm64 and amd64, Linux amd64 and arm64, Windows amd64. For servers and terminals |

Each app is also there without the version in its name, the same file. The `latest*.yml`, `.blockmap` and `.zip` files of the apps are what installed apps update from: you do not need them.

Checksums: `semper_0.2.0_checksums.txt` for the command, `Semper_0.2.0_desktop_checksums.txt` for the Windows and Linux apps, `Semper_0.2.0_mac_checksums.txt` for the Mac app. Check a file with `sha256sum --ignore-missing -c <checksums file>` (on macOS: `shasum -a 256 --ignore-missing -c`).

## Not tried yet

- **Updating on Windows, and from a `.deb`.** If the click does not work for you, download the new version, and please tell us in an [issue](https://github.com/dalton-hq/semper/issues).
- **The Windows and Linux apps on a real PC.** They are built and checked in CI.

## Under the hood

Semper reads its history again once, the first time this version starts. Nothing is lost, and with a long history it takes a little while. Go 1.27.5 and Electron 44.10.1. Apache License 2.0.
