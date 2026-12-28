# Semper v0.1.0

The first public release of Semper: one place for all your bots. See what they are doing, answer what they ask, give them work, and move work between them, whoever makes them. It runs on your computer. Your bots' messages stay in a SQLite file in your home folder, and nothing goes to a server of ours.

**Supported now: Hermes Agent and Grok Bot. Soon: Claude Duet, OpenAI dots and Meta Muse.**

This is an early release. Much of it is tested against stand-ins, not real accounts: the list below says which. Tell us what breaks: [issues](https://github.com/dalton-hq/semper/issues).

## Get it

On a Mac or on Linux, one line in a terminal. On a Mac with Apple silicon it installs the app and the `semper` command, elsewhere the command. The same line updates it later.

```sh
curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh
```

Or download it:

| System | File | Note |
| --- | --- | --- |
| macOS, Apple silicon | `Semper-0.1.0-mac-arm64.dmg` | Signed and notarized, so it opens with no warning. macOS 13 or newer |
| Windows 10 and 11, x64 | `Semper-0.1.0-win-x64.exe` | Installs for you only, no administrator needed. |
| Linux, x64 | `Semper-0.1.0-linux-x86_64.AppImage`, `Semper-0.1.0-linux-amd64.deb` | |
| Linux, arm64 | `Semper-0.1.0-linux-arm64.AppImage`, `Semper-0.1.0-linux-arm64.deb` | |
| The `semper` command | `semper_0.1.0_<os>_<arch>.tar.gz`, `.zip` on Windows | macOS arm64 and amd64, Linux amd64 and arm64, Windows amd64. For servers and terminals |

Each app is also there without the version in its name (`Semper-mac-arm64.dmg`, `Semper-win-x64.exe` and so on), the same file: links to those always get the newest release. `install.sh` is what the line above runs.

Checksums: `semper_0.1.0_checksums.txt` for the command (`semper_checksums.txt` is the same list, for the install line), `Semper_0.1.0_desktop_checksums.txt` for the Windows and Linux apps, `Semper_0.1.0_mac_checksums.txt` for the Mac app. Check a file with `sha256sum --ignore-missing -c <checksums file>` (on macOS: `shasum -a 256 --ignore-missing -c`).

The apps and the command are release builds: they send and answer to every bot, always after your click and a few seconds with Undo. A build from source sends only to the bots you allow, to the ones you make in Semper and to your own scripts.

## Try it first

`semper serve --provider mock --scenario bots`, then `semper open` in another terminal: made-up bots on Grok Bot and Hermes Agent, one made in Semper and a nightly script. It touches no account.

## What works

- **The Inbox.** Choices, questions and missed deadlines from all your bots, soonest first. Answer on the card. Not now and Dismiss, with Undo.
- **One thread per bot,** with runs marked by who started them and what they made.
- **Messages to one bot or several,** with the answers side by side.
- **A bot made in Semper.** A name, a job and, if you like, a schedule. It runs on your computer. It thinks with the Codex you are signed in to there, a model in Ollama or LM Studio, or your own Anthropic key, and asks before any tool that is not marked read-only. It keeps a short note from one chat to the next, which you can read, change and empty. It takes text files, images when its model sees them, and PDFs when that model is Claude.
- **Your own scripts and agents,** with one line: `semper bot run`, `ask`, `listen` or `mcp`. [OWN_BOTS.md](https://github.com/dalton-hq/semper/blob/main/docs/OWN_BOTS.md) has examples. A script's run that ends while Semper is closed shows when Semper opens again.
- **Your coding agents.** `semper connect` adds Semper's tools to Claude Code, Codex, Gemini CLI, Copilot CLI and Grok Build, after it shows the exact command and you say yes. For OpenCode it prints the lines for its settings.
- **⌘K** finds bots, their chats by title, and what they made.
- **Deadlines.** Add, edit and delete them; a missed one shows in the Inbox.
- **Notifications** for what needs you, at most one per bot every 2 minutes. On in the app, opt in from a browser.
- **The apps** start Semper or attach to a running one, and keep it watching when you close the window. The count of what needs you shows in the Dock, the menu bar or the tray.
- **Nothing connected yet?** Semper still starts, and Settings connects a platform.

## Where each platform stands

| Platform | How it connects | Tried for real? |
| --- | --- | --- |
| Hermes Agent | Its official API, with a key you paste | Yes, on one Mac: reads, sends, approvals |
| Grok Bot | Its agents report to Semper through a custom connector, answers go back through a routine | No. Built, tested against stand-ins only |
| Bots made in Semper | They run in Semper on your computer | On real models in Ollama, with two public connectors, on a schedule, with notes, text files and images. With a question and an answer on a real Codex. Not with a connector that needs a sign-in, or on an Anthropic key, which PDFs need |
| Your own bots (`semper bot`) | One line on this computer | On macOS, with scripts, Python, TypeScript and an MCP client. Not on Windows |
| Coding agents (`semper connect`) | Semper's tools, added with the agent's own command | No. Built, tested against stand-ins only |
| Claude Duet | Soon | On one account: check-in, question, report, answer |
| OpenAI dots, Meta Muse | Soon | No. Tested against stand-ins only |
| Rakazo, Claude Managed Agents, Claude Code routines, Claude Desktop local tasks | Later | No. Tested against stand-ins only |

[GROKBOT_OFFICIAL.md](https://github.com/dalton-hq/semper/blob/main/docs/GROKBOT_OFFICIAL.md) is Grok Bot's setup guide. To help test one that comes soon: [CONNECTOR.md](https://github.com/dalton-hq/semper/blob/main/docs/CONNECTOR.md).

The makers of these platforms did not make, review or endorse Semper.

## Known limits

- **No automatic updates.** Semper says when a new version is out and shows the line that installs it: `semper update` for the command, the line above for the Mac app. On Windows, and for the Linux apps, download the next one.
- **Transcripts from Grok Bot.** Semper shows what its agents report, not their chats. Their own approvals stay in Grok Bot.
- **The Windows installer is not signed,** so Windows SmartScreen may warn.
- **Intel Macs** have no app yet. Use the `semper` command (`darwin_amd64`) and your browser.
- **Windows and Linux** are built and checked in CI: the daemon starts, signs in, and on Windows keeps its home in `%USERPROFILE%\.semper`. Nobody has used the apps on a real PC yet.
- **When your computer sleeps,** agents that report to Semper cannot reach it, and bots made in Semper stop. Their next run reports again.
- **Linux tray:** stock GNOME shows no tray icon without an extension. Semper keeps running when you close the window; open Semper again to bring it back.
- **Windows Quit** ends the daemon at once, not after its last write. The database stays whole, but a click in its last second may be lost.
- **Phones:** the iPhone and Android apps come later.

## What Semper never does

- Never logs, prints or stores a token, cookie or decrypted credential.
- Never sends credentials anywhere but an allowlisted host, and never follows a redirect with them.
- Never approves anything by itself. Every answer and send needs your click, then waits with Undo.
- Never reads another app's sign-in, and never calls a platform's private API.
- Listens on 127.0.0.1 only. Grok Bot reaches it over your own Tailscale network.

## Under the hood

Go 1.27.4 and Electron 44.10.1. Apache License 2.0.
