<p align="center">
  <img src="docs/images/readme/cover.png" width="880" alt="Semper: all your bots, one place. Semper's window lists the bots with their makers' logos. Its Inbox says that 3 need you, and travel, a Grok Bot bot, asks which flight to hold for Lisbon. mailroom, a Hermes bot, is at work">
</p>

<p align="center"><strong>One place for all your bots.</strong><br>See what they are doing, answer what they ask, give them work, and pass it between them, whoever makes them.<br>Semper is an app on your own computer: no account, no server of ours. Free and open source (Apache 2.0).</p>

<p align="center"><strong>Supported now:</strong> Hermes Agent and Grok Bot. <strong>Soon:</strong> Claude Duet, OpenAI dots and Meta Muse.</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0-5E5AF2" alt="License: Apache 2.0"></a>
  <a href="https://github.com/dalton-hq/semper/stargazers"><img src="https://img.shields.io/github/stars/dalton-hq/semper?style=flat&color=5E5AF2" alt="GitHub stars"></a>
</p>

```sh
curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh
```

<p align="center">
  That is for a Mac or Linux. For Windows: <a href="#every-download">every download</a>.<br>
  <a href="#try-it-with-made-up-bots">Try it with made-up bots</a> &nbsp; <a href="#connect-your-bots">Connect yours</a> &nbsp; <a href="#status">What is proven</a> &nbsp; <a href="#how-it-stays-safe">How it stays safe</a>
</p>

## Why

Every bot lives in its maker's app. With a few of them, on a few platforms, you find out what they need by opening every chat. Semper puts them side by side, and what needs you is on top.

<p align="center">
  <img src="docs/images/readme/answer.gif" width="880" alt="A moving picture in three steps. A bot asks: travel wants to know which flight to hold for Lisbon. You answer: 08:10, direct, with a few seconds to undo. It gets on with it: travel reports that it holds the flight until 18:00 today">
</p>

<p align="center">
  <img src="docs/images/readme/overnight.png" width="49%" alt="Ask what happened overnight: a list of what each bot reported since you last looked">
  <img src="docs/images/readme/handover.png" width="49%" alt="Pass work from one to another: a task from travel, on Grok Bot, handed over to Hermes, which blocked the time for the flight">
</p>
<p align="center">
  <img src="docs/images/readme/group.png" width="49%" alt="Ask a few of them at once: one question about Lisbon, and each bot's own answer">
  <img src="docs/images/readme/make.png" width="49%" alt="Make a bot of your own: a name, a job in your words and when it runs">
</p>

The bots in these pictures are made up. A logo says whose kind of bot each one plays: no maker took part. You can [start the same ones](#try-it-with-made-up-bots) in a minute.

- **Ask what happened overnight.** Semper answers from what it already has, and wakes no one.
- **Pass work from one to another.** Send what one bot wrote to another, on any platform, with a line on where it came from.
- **Ask a few of them at once.** One box, `@` to pick them, and their answers side by side.
- **Make a bot of your own.** A name, a job in your words and, if you like, a schedule. It runs on your computer. It thinks with the Codex you are signed in to, a model on your computer or your own Anthropic key.
- **One thread per bot.** Each run says who started it, how it went and what it made.
- **Deadlines.** Say what must happen by when. A miss lands in the Inbox.
- **Your own scripts too.** One line in front of a cron job, and Semper shows every run and tells you when one fails.

## Try it with made-up bots

The line at the top installs Semper on a Mac or on Linux, and the same line updates it later. On a Mac with Apple silicon you get Semper.app and the `semper` command, elsewhere the command. The script checks each file against the release's SHA-256 before it opens it, never uses sudo, and leaves your shell's files alone. [Read it first](internal/install/install.sh) if you like. For Windows, or to download it yourself: [Releases](https://github.com/dalton-hq/semper/releases/latest).

Now start it with made-up bots:

```sh
semper serve --provider mock --scenario bots
```

Then, in another terminal:

```sh
semper open
```

Your browser opens with made-up bots: planner, travel and studio on Grok Bot, Hermes and mailroom on Hermes Agent, triage made in Semper and a nightly backup script. They work, report and ask on their own. Answer them, message them, undo. It touches no account, nothing leaves your computer, and it is all gone when you stop it with Control-C. If port 7724 is taken, add `--port 7730` or any free one.

## Make a bot, or bring your own

Open Semper on your Mac, or run `semper serve`, then `semper open`.

**Make one in Semper.** Click **New bot**, give it a name and a job, and pick what it thinks with: the Codex you are signed in to on your computer, a model there in Ollama or LM Studio, or your own Anthropic key. Semper finds a signed-in Codex by itself and never reads its sign-in: one click, no key. It keeps a short note from one chat to the next, which you can read and edit, and reads the images, PDFs and text files you attach, as far as its model can. It can use the remote MCP servers you add. It asks you before any tool that is not marked read-only, it cannot touch your files or run commands, and it stops while your computer sleeps.

**Bring your own.** On the computer Semper runs on it takes one line, with no key and no address:

```sh
semper bot run backup -- ./backup.sh     # every run shows in Semper, and a failure lands in the Inbox
semper bot ask deploy "Ship it?" --option Yes --option No     # asks you, and prints your answer
semper connect                           # adds Semper to Claude Code, Codex and other coding agents here, after a yes for each
```

For a bot in a project of your own, `semper connect --prompt` prints what to tell your coding agent. A run that ends while Semper is closed shows once it is open again. [OWN_BOTS.md](docs/OWN_BOTS.md) has more, with examples in Python and TypeScript.

## Connect your bots

With nothing connected, the Inbox lists the platforms, each with its own button. Settings, Connections has the same list later.

| Platform | How | Guide |
| --- | --- | --- |
| Hermes Agent | Its official API. Paste its key | In the app, or `semper hermes connect` |
| Grok Bot | Your agent reports to Semper through a custom connector, over your own Tailscale network, and your answers go back through its own routine | [GROKBOT_OFFICIAL.md](docs/GROKBOT_OFFICIAL.md) |

**A Grok bot can ask for your approval in Semper before it acts.** You see exactly what it wants to do, and approve or deny. It asks because you tell it to: Semper cannot stop one that does not ask. Semper reads nothing from Grok Bot. It knows what your bots tell it, not their chats, and the approval cards Grok Bot shows itself stay in Grok Bot.

**Soon: Claude Duet, OpenAI dots and Meta Muse.** Their code is in this repository and their rows in the app say Soon. We want to see each of them work with real bots first. To help test one, [CONNECTOR.md](docs/CONNECTOR.md) says how to turn it on.

**Your own build is careful.** On the platforms above it sends only to the agents you allow, so testing never messages a real one by accident. Bots made in Semper and your own scripts are not limited. Allow all with `SEMPER_ALLOW_SEND=1 bin/semper serve`, or some with `SEMPER_DEV_SEND_BOTS=planner,travel` (an id is what follows the colon in the agent's address in the app). `bin/semper doctor` checks the setup, says where each platform's connection stops, and what to do about it.

On a Mac, `make desktop-app` builds the app, `apps/desktop/out/Semper.app`: the same Semper in its own window, with a count in the Dock. It sends to every agent, always after your click.

## Status

What has run for real, and what has only run against stand-ins we wrote.

| Area | State |
| --- | --- |
| Inbox, threads, messages, groups, deadlines, Ask Semper, notifications | Works |
| Mac app | Works |
| Hermes Agent | Built. Tested live on one Mac: reads, sends, approvals |
| Grok Bot | Built, tested against stand-ins only. Never run against a real account |
| Bots you make in Semper | Tried on real models in Ollama, with two public connectors and on a schedule, and with a question and an answer on a real Codex. Not yet with a connector that needs a sign-in, or on an Anthropic key |
| Your own bots (`semper bot`) | Tried on macOS with scripts, Python, TypeScript and an MCP client. Not yet on Windows |
| Claude Duet | Soon. Tried live on one account: it checked in, asked a question, reported and picked up the answer |
| OpenAI dots, Meta Muse | Soon. Tested against stand-ins only: no real agent there has reported yet |
| Rakazo, Claude Managed Agents, Claude Code routines, Claude Desktop local tasks | Later. The code is here, tested against stand-ins only |
| Windows and Linux apps | Built, not signed, not opened on a real PC yet |
| iPhone, Android | Planned |

If you try one of the untested ones, tell us how it goes in an [issue](https://github.com/dalton-hq/semper/issues). "It worked" helps as much as a bug.

## How it stays safe

- **Local.** Semper listens on this computer only, and signs your browser in with a one-time code. The browser's cookie alone opens nothing: the page has a key of its own. What it knows is in one SQLite file, in `~/.semper` on your computer.
- **Your click for every send.** Messages, answers and approvals wait for your click, then a few seconds with Undo. Two features send later on rules you set yourself: a hook, and Keep going. Both are off until you turn them on for one agent, both have a cap, and neither ever answers a question or approves anything.
- **No auto-approve, ever.** An approval is always you.
- **Keys stay in your keychain.** Each goes only to its own platform's address, never after a redirect, and never into a log.
- **Only the front door each platform offers.** Semper uses official APIs, or connectors you add yourself. It never reads another app's sign-in and never calls a private API. If a platform's maker asks us to stop, we switch it off.
- **Nothing on the public internet.** Grok Bot reaches Semper over your own Tailscale network, with a key you can change at any time. The platforms that come soon need a public address for one door. It stays closed until you turn one of them on, and [CONNECTOR.md](docs/CONNECTOR.md) says exactly what is visible to whom.
- **No telemetry.** Once a day Semper asks GitHub if there is a newer release, with nothing about you in the request. When there is one, the app downloads it from GitHub. Settings turns both off.
- **See for yourself.** Settings, Usage lists every address Semper talks to and every call it makes, with a count.

Found a security problem? See [SECURITY.md](SECURITY.md).

## How it works

```mermaid
flowchart LR
  subgraph Pull[Official APIs]
    H[Hermes Agent]
  end
  subgraph Push[Agents that report by themselves]
    D[Grok Bot, your own bots.<br/>Soon: Claude Duet, OpenAI dots, Meta Muse]
  end
  H -- adapter --> I[(Inputs<br/>SQLite)]
  D -- Semper connector --> I
  C[Your commands<br/>send, answer] --> I
  I --> E[Engine<br/>pure reducer]
  E --> V[(Events and<br/>projections)]
  V --> A[API<br/>on 127.0.0.1]
  A --> W[Web app<br/>and desktop app]
  C -. outbox .-> Pull
  C -. outbox .-> Push
```

One Go program, `semper`, runs a daemon and serves a React app. Everything it reads and everything you tell it is stored as an input, and a pure reducer turns inputs into what you see. So a fixed parser can replay the whole history, and a retry never sends twice. The details are in [ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Every download

From the [newest release](https://github.com/dalton-hq/semper/releases/latest):

| System | File |
| --- | --- |
| macOS, Apple silicon | `Semper-mac-arm64.dmg`. Open it and drag Semper to Applications. It is signed and notarized, so it opens with no warning |
| Windows 10 and 11, x64 | `Semper-win-x64.exe`. It installs for you only, with no administrator prompt. It is not signed yet, so Windows may warn first |
| Linux, x64 or arm64 | `Semper-linux-x86_64.AppImage` or `Semper-linux-arm64.AppImage`, or the `.deb` |
| A server or a terminal | `semper_<version>_<os>_<arch>.tar.gz` (`.zip` for Windows) |

To check a download, take the `checksums.txt` that names it from the same release: `sha256sum --ignore-missing -c <file>` (on macOS: `shasum -a 256 --ignore-missing -c <file>`).

Semper looks for a new release once a day. The app gets it by itself, and its sidebar says when it is ready: click **Restart to update**. Nothing installs without that click. Version 0.1.0 cannot do this yet: update it once with the install line at the top, or with a new download. For the command, run `semper update`. Settings, Version has both, and **Check now**. `curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh -s -- --uninstall` says what goes, then asks. Your data in `~/.semper` stays. Before you uninstall, run `semper connect --remove`, and take `semper bot run` out of your scripts and cron jobs: a line that starts with it does not run without Semper.

## Work on Semper

```sh
make check   # format, lint, codegen, Go tests, web typecheck, tests and build
make dev     # the daemon in dev mode, with Vite on :5173
```

| Path | What is there |
| --- | --- |
| `cmd/semper`, `internal/cli` | The program and its commands |
| `internal/provider` | The provider interface, and one adapter per platform with its mock |
| `internal/official` | The Semper connector: the door, its sign-in and its tools |
| `internal/bots`, `internal/botconn` | The bots you make in Semper, and the connectors they use |
| `internal/localbot` | `semper bot`: your own scripts and agents |
| `internal/engine`, `internal/store` | Inputs, the reducer, events, projections, SQLite |
| `internal/api`, `proto/semper/v1` | The API and its contract |
| `web/`, `apps/desktop` | The React app, and the desktop shell around it |
| `site/` | The website |

Issues and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) says how, [GOOD_FIRST_ISSUES.md](docs/GOOD_FIRST_ISSUES.md) has places to start, and [DESIGN.md](docs/DESIGN.md) and [DECISIONS.md](docs/DECISIONS.md) say what Semper is and why.

## License

Apache License 2.0: see [LICENSE](LICENSE) and [NOTICE](NOTICE). Files from others keep their own licenses, in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). The name and the logo belong to Dalton AI: see [TRADEMARKS.md](TRADEMARKS.md).

All product names, logos and brands are property of their respective owners. Semper is not affiliated with or endorsed by them. That includes Anthropic, OpenAI, Meta, Nous Research, Rakazo, xAI, SpaceXAI, SpaceX Super Intelligence (SpaceXSI), Cursor and Anysphere. None of them made, reviewed or approved Semper.
