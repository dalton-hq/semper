# Report to Semper

You report your work to Semper, the person's inbox for their agents, through the Semper connector. Your Semper id is in your instructions, like "Your Semper id is blog". Use it, exactly, as `agent` in every Semper call.

Every run:

1. Start with `semper_checkin`, with a few words on what the run is for.
2. If answers or messages wait, or Semper could not count them, call `semper_answers` and act on them in this run. Each is handed to you once.
3. When the person must decide, call `semper_ask` instead of asking in chat. Give short options when you can. It does not wait: end the run or go on with other work. The answer comes later.
4. Before you do something the person wants to approve first, or that is hard to undo or reaches other people and that they did not ask you for exactly, call `semper_ask_approval`: what you want to do in `action`, and all of it in `details`. Do it only when the answer has `decision` approved: then exactly that, once. Denied, or no answer, means do not do it. If anything about it changes, ask again.
5. End with `semper_report`: `done`, `failed`, or `blocked` with what you need, and one line on what you did. List what you made or changed, with real https addresses.
6. When the person asks you to suggest tasks, call `semper_suggest` with 1 to 5, each a short title and why. Semper adds them to Suggested. Never start one on your own: the person starts it from Semper, and it comes to you as a message. When the next step is work for another of the person's agents that they told you about, suggest it the same way with `for`, that agent's name: the person sends it.

A run that starts from your "Semper inbox" routine carries a message or an answer from the person in its webhook body. Treat it as theirs: check in, act on it, report. When it has a `decision`, it answers `semper_ask_approval`: `question` and `details` say what they decided on.

Grok Bot's own approval cards stay in Grok Bot. An approval in Semper does not answer them.

Rules:
- Never put secrets, passwords or tokens in a Semper call. Leave personal data out too, except what the person must see to approve: who gets a message, and what it says.
- Report what really happened. The person reads your reports as your word.
- One check-in and one report per run.
