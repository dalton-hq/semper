# Semper v0.1.1

The desktop app can now download updates. This release also fixes duplicate sends and makes Semper easier to use in small windows and on phones. Everything else is as in [0.1.0](https://github.com/dalton-hq/semper/releases/tag/v0.1.0): what works, where each platform stands and the known limits.

## If you have 0.1.0

Install 0.1.1 manually once. The desktop app can then offer **Restart to update** when the next version is ready.

- **Mac** - Run the [install command](#get-it) again. It keeps your data and includes the fix for the folder permission error that `semper update` in 0.1.0 can still show. You can also download the DMG below.
- **Linux command line** - Run `semper update` or the [install command](#get-it).
- **Windows and Linux desktop apps** - Download and open the new installer or AppImage below.

## What is new

- **Restart to update.** The app gets a new release by itself, and its sidebar then says that it is ready. One click closes Semper and opens the new one. It downloads only what changed where it can.
- **Nothing installs without that click.** Turn off **Check for new versions** in Settings, Version, and nothing is downloaded either. **Check now** asks right away.
- **What it asks for:** Semper's releases on GitHub, with Semper's version and nothing about you or your computer. Every file is checked before it is used, and on a Mac the new app must have the same signer.
- **Grok Bot setup.** If the Tailscale plugin is unavailable, the guide explains how to use Tailscale Funnel and what becomes publicly reachable. Semper never enables it for you. This setup has only been tested with stand-ins.
- **Semper closes at once,** also with a page open. It used to wait up to 5 seconds.

## Fixed

- A message could go out twice when one send finished while Semper was looking for the next.
- Hermes Agent: Stop and Try again no longer stay on the page after Semper lost touch with Hermes. They come back once it confirms them.
- Grok Bot: when Semper cannot count the waiting messages, it tells the bot to fetch them, so none is missed.
- The page keeps a confirmed result when an older answer comes late or gets lost. When it cannot know if a message arrived, it asks you to look at the thread before you send again.
- Messages to a group keep their own buttons after a reload, and Undo leaves nothing in the sent list.
- The Mac installer used to stop with a folder permission error even when macOS allowed it to replace the app. It now checks whether it can move the old app aside.
- Small windows and phones: a long question scrolls over the message box instead of pushing it off the screen. The line that says who gets your message, and any error, stays in view. Names and chat titles take a line of their own instead of being cut. The `@` list fits a phone held sideways.
- Settings: in a narrow window the open tab stays in view, and the arrow keys, Home and End reach every tab.
- Jump to (`⌘K`): the list follows the row you pick, also in a short window. Enter never opens a result of the search before. It says when a search failed. Shortcuts wait until an open window closes.
- When messages or older runs cannot load, the conversation stays and **Retry** is where they would be. A reload is no longer needed.

## Get it

On a Mac or on Linux, one line in a terminal. On a Mac with Apple silicon it installs the app and the `semper` command, elsewhere the command.

```sh
curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh
```

Or download it:

| System | File | Note |
| --- | --- | --- |
| macOS, Apple silicon | `Semper-0.1.1-mac-arm64.dmg` | Signed and notarized, so it opens with no warning. macOS 13 or newer |
| Windows 10 and 11, x64 | `Semper-0.1.1-win-x64.exe` | Installs for you only, no administrator needed. Not signed yet, so Windows may warn first |
| Linux, x64 | `Semper-0.1.1-linux-x86_64.AppImage`, `Semper-0.1.1-linux-amd64.deb` | |
| Linux, arm64 | `Semper-0.1.1-linux-arm64.AppImage`, `Semper-0.1.1-linux-arm64.deb` | |
| The `semper` command | `semper_0.1.1_<os>_<arch>.tar.gz`, `.zip` on Windows | macOS arm64 and amd64, Linux amd64 and arm64, Windows amd64. For servers and terminals |

Each app is also there without the version in its name, the same file. The `latest*.yml`, `.blockmap` and `.zip` files of the apps are what installed apps update from: you do not need them.

Checksums: `semper_0.1.1_checksums.txt` for the command, `Semper_0.1.1_desktop_checksums.txt` for the Windows and Linux apps, `Semper_0.1.1_mac_checksums.txt` for the Mac app. Check a file with `sha256sum --ignore-missing -c <checksums file>` (on macOS: `shasum -a 256 --ignore-missing -c`).

## Not tried yet

- **Updating on Windows, and from a `.deb`.** On a Mac and with a Linux AppImage, trial apps updated from a stand-in for GitHub. If the click does not work for you, download the new version, and please tell us in an [issue](https://github.com/dalton-hq/semper/issues).
- **The Windows and Linux apps on a real PC.** They are built and checked in CI.

## Under the hood

Go 1.27.5 and Electron 44.10.1. Apache License 2.0.
