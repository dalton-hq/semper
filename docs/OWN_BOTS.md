# Connect your own bot

Anything that runs on your computer can be a bot in Semper: a script, a cron job, your own code, Claude Code, Codex, a local model. One line connects it. There is no key, no sign-in, no public address and nothing to turn on.

In the app: **New bot**, **Connect one you have**. Pick what it is, copy the line, run it. The page says so when the bot's first word arrives.

The command is `~/.semper/bin/semper`. Semper keeps that link pointing at the app you have, so a line you copy today works after an update. To write only `semper`, as below, add it to your path:

```
export PATH="$HOME/.semper/bin:$PATH"
```

On Windows there is no link: the app shows the full path of the command.

## A script or a cron job

Put `semper bot run NAME --` in front of it:

```
semper bot run backup -- ./backup.sh
0 3 * * * $HOME/.semper/bin/semper bot run backup -- $HOME/backup.sh
```

Semper shows when it started, how it ended and the end of what it printed. When it fails, a card in your Inbox says why, and goes away by itself when the script works again.

The script runs as it does alone: the same output, the same exit code, and Ctrl-C or `kill` reaches it once, as it was sent. It runs the same while Semper is closed.

### While Semper is closed

The run waits, and Semper shows it when it opens, with the time it really started and ended. A backup that failed at 03:00 is in your Inbox in the morning as "failed 03:00", and a deadline counts it by its real time.

- It waits in `~/.semper/kept-runs`, which only your own user can open: one small file per run, with the same end of the output that Semper would show, and the same lines left out. Semper deletes each once it has it.
- There is room for 100 runs of a job and 500 in all. After that the oldest that went well go first, then the oldest that failed. The job's thread says how many are gone.
- A job that fails again and again is one card in your Inbox: its last failure. Failures from earlier are one notification, not one each.
- `semper bot run` says "It gets this run when it opens" only in a terminal. In a log or in cron's mail there is only what the script printed.
- When the run cannot be kept, because the disk is full or the folder cannot be written, it says so on the error output, and the script's exit code stays its own.

A question is different: nobody can answer it while Semper is closed. `semper bot ask` then ends at once with exit code 1 and "Semper is not running. Open Semper, then try again."

### What differs from running it alone

Two things differ, because Semper reads along:
- The script prints into a pipe, not a terminal, so a progress bar or colors may be plainer.
- A program it leaves running in the background should write to a file of its own. If it holds on to the script's output, `semper bot run` waits 5 seconds for it, and then nobody reads that output any more.

With `--no-output` the script has the terminal to itself, and nothing it prints goes to Semper.

A line that looks like a password or a key is left out: `DB_PASSWORD=...`, a token, a key, an address with a password in it. That catches the usual ones, not every one. Use `--no-output` for a script that prints secrets.

## Ask yourself something

```
answer=$(semper bot ask deploy "Ship version 12?" --option Yes --option "Wait until Monday" --within 1h)
[ "$answer" = Yes ] && ./ship.sh
```

The question waits in your Inbox, and on your phone if you paired it. The script gets your answer on its output. After `--within` the question ends in Semper too, and the exit code is 3. It is also 3 when you dismiss the question. Without `--within` it waits as long as it takes, also while Semper restarts.

Stop the script, or close its terminal, and its question is taken back. A question stays until you dismiss it only when its own process was killed hard (`kill -9`), or stopped while Semper was closed. Two questions at once each get their own answer.

## An app that asks and comes back later

An app of your own should not stand still while you think. It asks, goes on, and gets your answer when it comes:

```
id=$(semper bot ask shop "Refund the three orders?" --option Refund --option "Leave them" --no-wait --within 2h)
semper bot answers shop --json --wait 10m
semper bot take-back shop "$id"
```

- `--no-wait` prints the question's id and ends. `--within` is when the question stops mattering: it then leaves your Inbox by itself. `--urgent` puts it first and notifies you at once.
- `answers` waits for up to the time you give and prints a JSON list, each with its `kind` (`answer` or `message`), `ask_id`, `question` and `text`. When an agent under the same name [asked for your approval](#a-coding-agent), it also has the `decision`, and `details`: exactly what you decided on. Each comes once, so keep it. `[]` means that nothing came. When the app that waits is gone, it stops, and the answer waits for the next one that asks.
- `take-back` ends a question that was decided in the app itself. An answer you gave before that still comes with `answers`.

You do not have to write this yourself: [give your coding agent the prompt](#let-your-coding-agent-do-it).

## Say what happened

```
semper bot report blog "Posted the weekly update" --link https://example.com/weekly
./summary.sh | semper bot report blog "The week in numbers" --details -
```

It counts as done, unless you say `--failed`, `--blocked` (it needs you) or `--working` (it goes on). While Semper is closed the report waits like a run does, with the time you said it, and the exit code is 0. Inside a script that `semper bot run` started, leave the name out: `semper bot report "Copied 312 files"`.

What a bot asks, your answers and what it did are one thread on its page. With `--job "Weekly check"`, `run` and `report` give a job a thread of its own.

## A command you can talk to

```
semper bot listen helper --remember -- claude -p
semper bot listen coder --remember -- codex exec -
semper bot listen local --remember -- ollama run llama3.2
semper bot listen home -- ./home.py
```

What you write to the bot in Semper goes to the command's input, and what the command prints is its answer. Each chat in Semper stays a chat of its own. `--remember` gives the command the chat so far with each message, for a program that keeps nothing between two runs.

It listens until you stop it, also while Semper restarts. What you write while it is not running waits in Semper. One of these runs for each bot: a second one is refused, because each would get half of what you write. The command runs as you, in the folder you started it in, with all that it is allowed to do, and Semper does not ask you first: you decide what that is.

## A coding agent

```
semper connect
```

It finds Claude Code, Codex, Gemini CLI, Copilot CLI, Grok Build and OpenCode on this computer, shows the exact command it will run for each, and asks before each. It uses the tool's own documented command and changes nothing without your yes. What has Semper already is left alone. Then start the agent again and tell it: "Check in with Semper, report what you are working on, and ask me one question there."

- `semper connect claude` is for one of them, `--yes` asks nothing, `--print` only shows the commands.
- `semper connect claude --remove` takes it out again.
- OpenCode has no command to take a server out, so `semper connect opencode` prints the lines for its settings instead.

Or run the tool's command yourself:

```
claude mcp add -s user semper -- ~/.semper/bin/semper bot mcp
codex mcp add semper -- ~/.semper/bin/semper bot mcp
```

Any other agent takes this in its MCP settings, with the full path of your own command:

```json
{ "mcpServers": { "semper": { "command": "/Users/you/.semper/bin/semper", "args": ["bot", "mcp"] } } }
```

It gets the same tools as every agent that reports to Semper ([the tools](CONNECTOR.md#the-tools-agents-call)): check in, report, ask you, ask for your approval, read your answers, suggest tasks. One more, `semper_take_back`, ends a question it asked that needs no answer any more. `semper_answers` takes `wait`, up to 50 seconds, so the agent can wait for you without asking again and again. A question can end at a time of its own, with `expires_in`.

**Before it does something, it can ask for your approval.** Tell it when: "Ask for my approval in Semper before you deploy or delete anything." You see what it wants to do and all of it, and approve or deny. The answer it reads has a `decision`, and only `approved` is a yes. No answer, a request you dismissed and one that ended are not. It asks because you tell it to: Semper does not stop an agent that does not ask.

What the agent may do on your computer stays in its own settings. Semper shows what it tells it, not every step.

## Let your coding agent do it

In the folder of your bot, give Claude Code, Codex or another coding agent the prompt from **Connect one you have**, **Your own code**. This prints the same one:

```
semper connect --prompt
```

It says what Semper is, which command fits a script, a question, an app or an agent, what happens while Semper is closed, what never to send, and how to test it.

## From your code

Call the command. Python:

```python
import subprocess
from pathlib import Path

SEMPER = Path.home() / ".semper/bin/semper"

def ask(bot, question, *options):
    args = [SEMPER, "bot", "ask", bot, question]
    for o in options:
        args += ["--option", o]
    return subprocess.run(args, capture_output=True, text=True, check=True).stdout.strip()

if ask("shop", "Three orders look wrong. Refund them?", "Yes", "No") == "Yes":
    subprocess.run([SEMPER, "bot", "report", "shop", "Refunded three orders"], check=True)
```

`check=True` stops the program when Semper is closed and nobody can answer. A report waits for Semper instead.

TypeScript:

```ts
import { execFileSync } from "node:child_process";
import { homedir } from "node:os";

const semper = (...args: string[]) => execFileSync(`${homedir()}/.semper/bin/semper`, ["bot", ...args], { encoding: "utf8" }).trim();

if (semper("ask", "shop", "Three orders look wrong. Refund them?", "--option", "Yes", "--option", "No") === "Yes") {
  semper("report", "shop", "Refunded three orders");
}
```

That stands still until you answer, which is fine for a script. A server or an app with a window asks, goes on, and hears of the answer later:

```ts
import { execFile } from "node:child_process";
import { homedir } from "node:os";
import { promisify } from "node:util";

const run = promisify(execFile);
const semper = async (...args: string[]) => (await run(`${homedir()}/.semper/bin/semper`, ["bot", ...args])).stdout.trim();

type Answer = { kind: "answer" | "message"; ask_id?: string; question?: string; text: string };
const open = new Map<string, (text: string) => void>();
let listening = false;

/** Asks you, and calls back with your answer. The app goes on at once. */
export async function ask(question: string, options: string[], then: (text: string) => void) {
  const id = await semper("ask", "shop", question, ...options.flatMap((o) => ["--option", o]), "--no-wait");
  open.set(id, then);
  void listen();
  return id;
}

/** Decided in the app: the question leaves your Inbox. */
export async function decided(id: string) {
  open.delete(id);
  await semper("take-back", "shop", id);
}

async function listen() {
  if (listening) return;
  listening = true;
  while (open.size > 0) {
    try {
      for (const a of JSON.parse(await semper("answers", "shop", "--json", "--wait", "10m")) as Answer[]) {
        if (a.kind === "message") console.log("You wrote:", a.text); // yours to handle
        const then = open.get(a.ask_id ?? "");
        open.delete(a.ask_id ?? "");
        then?.(a.text);
      }
    } catch {
      await new Promise((done) => setTimeout(done, 5_000));
    }
  }
  listening = false;
}
```

The ids live in memory here. Keep them with your data if the app may restart before you answer.

A script and an agent can share a name. What you write to the bot is then for the agent, never for the script.

## Who can use it

`semper bot` talks to Semper over a socket in your home folder that only your own user can open. No port is opened, and nothing leaves the computer. What waits while Semper is closed is in a folder that only your own user can open. No `semper bot` command answers a question or approves anything.

There is no key, so any program you run can report under any name. That is the trust your programs have already: one of them could open Semper as you can. Do not run what you do not trust, with or without Semper.

A bot in the cloud or on another computer comes in through the connector, with an address and your Allow: [CONNECTOR.md](CONNECTOR.md).

## What was tried

Shell scripts, the Python and TypeScript above, an app that dies while it waits, a command that answers and an MCP client, on macOS, by hand and in `make lab-test`. In a terminal: Ctrl-C, `kill`, a closed window, `| head -1` and a killed script around a question. With Semper closed: a script that works, one that fails, a report on its own, a deadline met and one missed, a full disk, a folder that cannot be written, 500 runs that waited, and Semper killed three times while it read them. `semper connect` was tried with stand-ins for the six agent apps. Not yet: a real Claude Code, Codex or Ollama behind `semper bot`, and Windows.
