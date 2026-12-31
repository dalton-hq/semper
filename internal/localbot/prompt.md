Connect the bot in this project to Semper, so that I see there what it does and answer its questions.

Semper is an app on this computer: one inbox for all my bots. A bot reaches it with one command. There is no key, no sign-in and nothing to install:

{{.Bot}} --help
{{if .Home}}
Run it with SEMPER_HOME={{.Home}} in its environment, every time.
{{end}}
First look at how this bot starts, what it does and what it needs me to decide. Then make the smallest change that fits. NAME is one short name for the bot, the same in every call: lowercase letters, digits and -.

- A script, or a job on a schedule. Put this in front of its command, where it is started:
  {{.Bot}} run NAME -- COMMAND
  Its output and exit code stay the same, and it runs the same while Semper is closed. I see each run, and a card when one fails.

- A question in a script that can wait for me. My answer is what it prints. Exit code 3 means that I gave none:
  {{.Bot}} ask NAME "Refund order 12?" --option Yes --option No --within 1h

- A question in an app that must go on. The first prints the question's id at once. The second waits for my answers and prints a JSON list of kind, ask_id, question and text. Each comes once, so keep it. [] means none came: run it again while a question is open. The third ends a question that was decided in the app:
  {{.Bot}} ask NAME "Refund order 12?" --option Yes --option No --within 2h --no-wait
  {{.Bot}} answers NAME --json --wait 10m
  {{.Bot}} take-back NAME ASK_ID
  A kind of "message" is something I wrote to the bot on my own.

- What it did, once at the end of its work. Add --failed when it went wrong, or --blocked when it cannot go on without me:
  {{.Bot}} report NAME "Refunded order 12" --link https://example.com/orders/12

- A program that should answer what I write to it. My words come on its input, and what it prints is its answer:
  {{.Bot}} listen NAME --remember -- COMMAND

- An agent that can use MCP tools: give it an MCP server over stdio with this command. It then knows when to check in, report, ask me, and ask for my approval first:
  {{.Bot}} mcp NAME

Rules:
- Ask only what I must decide. No answer is never a yes.
- Never put a password, a key or somebody's personal data in a question or a report.
- While Semper is closed, run, listen and report still work, and I see runs and reports when it opens. The others end with exit code 1: the bot goes on without them, and does nothing that needed my yes.
- When words come from data, start the command with a list of arguments, not through a shell.
- Keep what the bot has: its own buttons, logs and alerts stay.
- Show me a change to a crontab, a service or anything outside this project before you make it.

To test it, run these. If the first says that Semper is not running, ask me to open Semper:
{{.Bot}} answers NAME --json
{{.Bot}} report NAME "Connected to Semper"
Then start the bot once the way it really starts, and tell me what you changed and how to undo it.
