# Connect Grok Bot

Semper connects Grok Bot in one way, which the app calls official mode (DECISIONS 175): it uses only what Grok Bot offers for this. Semper never reads Grok Bot and never asks for your Grok Bot sign-in. Your agents report to Semper themselves, through a custom connector, and your answers go back to them through a routine, or through a link that opens Grok Bot with your words filled in. It takes about 5 minutes once, and about 2 minutes per agent.

The same door, the Semper connector, also serves other MCP agents, and soon Claude Duet, OpenAI dots and Meta Muse, each on its own path with its own sign-in: [CONNECTOR.md](CONNECTOR.md) (DECISIONS 198). Grok Bot keeps `/mcp`, `tailscale serve` and its key. If you also turn on Funnel for the connector, `/mcp` is reachable from the internet too, and still answers only a request with your key.

**Not tried for real yet.** Official mode is built and tested against stand-ins only. Nobody has run it against a real Grok Bot account, so some steps below may not match what Grok Bot shows you. Tell us how it goes, in an [issue](https://github.com/dalton-hq/semper/issues).

Semper is an independent project. It is not made by, affiliated with or endorsed by the makers of Grok Bot. Grok Bot and the other product names belong to their owners.

## What you get, and what you do not

You get, for every agent that reports:
- a light that says it is working, from its check-in,
- each run with its one-line report and what it made,
- its questions in your Inbox, answered from Semper,
- its requests for your approval before it does something, with exactly what it will do: you approve or deny in Semper,
- missed deadlines, from reports that did not come.

You do not get, because only Grok Bot shows them:
- transcripts: Semper sees what agents report, not what they said or did,
- agents that never report,
- Grok Bot's own approval cards, sign-in and secret forms, and drafts. Those stay in Grok Bot, and its notifications cover them. An approval you give in Semper does not answer one of those cards.

Everything an agent reports is its own word. Semper labels it "reported" and shows it as plain text.

## What you need

- Semper running on your Mac.
- [Tailscale](https://tailscale.com) installed and signed in, with MagicDNS on. Grok Bot's agents run in the cloud. With Tailscale Serve, they reach your Mac over your private tailnet.
- For a private connection, connect Grok Bot's Tailscale plugin to your tailnet. If the plugin says "Not available yet", see the optional public connection in step 2.

## Once: about 5 minutes

1. **Turn it on.** In Semper, open Settings, Connections, Grok Bot, **Connect**, and click **Turn on**. Semper shows its key once. Copy it now: Semper will not show it again. You can always make a new one, which stops the old one at once.
2. **Serve Semper on your tailnet.** Click **Look at Tailscale** so Semper checks it, then run the command it shows in Terminal:

   ```
   tailscale serve --bg 7725
   ```

   Semper never runs it for you. It serves only Semper's MCP port, 7725, and only on your tailnet. The app on 7724 stays private to your Mac.

   **Tailscale plugin unavailable?** [Tailscale Funnel](https://tailscale.com/docs/features/tailscale-funnel) lets Grok Bot reach the connector without the plugin. Anyone on the public internet can reach the connector at this address, including any other paths it serves. Requests to Grok Bot's `/mcp` still need your key. Keep that key private.

   If you accept public access, run this command instead of the Serve command above. Serve and Funnel cannot share the same HTTPS port.

   ```
   tailscale funnel --bg 7725
   ```

   Tailscale may ask you to enable Funnel first. Use the same address in step 3. On a shared Mac, turn off Funnel with `tailscale funnel --https=443 off` before quitting Semper. Otherwise another user could take the port and receive your agents' requests.
3. **Add the connector in Grok Bot.** Connect apps, Add a custom connector, Remote HTTPS. Name it Semper. The server URL is the one Semper shows, like `https://your-mac.your-tailnet.ts.net/mcp`. Add one HTTP header: `Authorization`, with the value `Bearer ` and the key.
4. **Add the Auto Review rule.** In Grok Bot's Auto Review settings, add a custom rule: "Allow automatically when calling the Semper connector's tools." Without it, Grok Bot may stop for your approval on each report.
5. **Save the skill.** Copy the "Report to Semper" skill from Semper and ask any agent to save it as a skill. Grok Bot's private skills are shared by all your agents.

## Per agent: about 2 minutes

1. **Send it one message**, which Semper shows with Copy:

   > Use the Report to Semper skill. Your Semper id is blog.

   Pick a short id per agent: lowercase letters, digits, - or _.
2. **Give it a way back.** Send it the second message Semper shows: it asks the agent to add a routine named "Semper inbox" that runs when a webhook fires. Open that routine in Grok Bot, choose Webhook, and paste its **POST to** address and its **key** into Semper, next to the agent. The key goes to your keychain and is never shown again.
3. **Optional: paste its share link.** In Grok Bot, click the agent's name, Share, Copy link. Semper then offers "Send it now in Grok Bot" for a message that waits.
4. **Test it.** Click **Test it** in Semper and ask the agent to run. Semper says when it checks in.

## Approve it in Semper first

An agent can ask for your yes in Semper before it acts. Tell it when, in its instructions or in chat:

> Ask for my approval in Semper before you send, publish, pay, delete or give anyone access.

Its request then comes to your Inbox: what it wants to do, in one line, and under it **What exactly**, whole: the full message, the command, the amount. You pick **Approve once** or **Deny**, or write what to change, which denies this version and sends your words. After the Undo window the answer goes back to the agent, with what you approved. It may do exactly that, once. For anything else it asks again.

No answer is never a yes. If you dismiss the request, the agent hears nothing, and the skill tells it to do nothing without your yes.

**What this does not do:**

- **It does not hold the agent to it.** The agent asks because you and the skill tell it to. Semper cannot stop one that acts without asking. Leave Grok Bot's own approvals on for what must never happen without you.
- **It does not replace Grok Bot's own cards.** Grok Bot may still show its own card for the same thing, after your yes in Semper. In a run that a routine started, that card [expires after 30 minutes](https://docs.grok.com/grok-bot/approvals-security-and-privacy).
- **Without the Semper inbox routine it is slow.** Your answer waits in Semper until the agent checks in.

**Connected before Semper 0.2.0?** Copy the skill from Semper again and ask one agent to save it over the old one: every agent then knows how to ask. Your routines work as they are. If an agent does not find `semper_ask_approval`, remove the Semper connector in Grok Bot and add it again, with the same address and key. Did not keep the key? Semper showed it only once: click **Make a new key** in Settings, Connections, Grok Bot, and paste that one. The old key stops working at once. Grok Bot's docs do not say when it reads a connector's tools again.

## How answers reach an agent

- **With its Semper inbox routine:** after the Undo window, Semper sends your answer or message to the routine, once. Each one starts a run and uses some of your Grok Bot usage. Grok Bot allows 300 routine runs an hour across all routines and 200 per routine; Semper keeps its own sends under that. If Semper cannot tell whether a run started, it does not send again: look in Grok Bot.
- **Without one:** your words wait in Semper. The agent gets them when it calls `semper_answers`, which the skill tells it to do at the start of every run. Semper shows "Waits in Semper until blog checks in." With the share link set, "Send it now in Grok Bot" opens the agent's chat with your words filled in, for you to send.

## The tools agents call

| Tool | When | What it does |
| --- | --- | --- |
| `semper_checkin {agent, run_title?}` | the start of every run | shows the agent working and tells it to call `semper_answers` if anything waits or the count failed |
| `semper_answers {agent}` | right after the check-in | hands over your answers and messages, once each |
| `semper_ask {agent, question, options?, urgency?}` | when you must decide | puts the question in your Inbox; returns an `ask_id` at once and never waits |
| `semper_ask_approval {agent, action, details?, urgency?}` | before it does something you want to approve first | puts one thing to approve or deny in your Inbox: `action` in one line, under 280 characters, and all of it in `details`, up to 6,000. Returns an `ask_id` at once and never waits. The answer has a `decision`, `approved` or `denied` |
| `semper_report {agent, status, summary, links?, deadline?}` | the end of every run | `done`, `failed`, `blocked` (the summary says what it needs) or `working`; one line, under 280 characters |
| `semper_suggest {agent, tasks: [{title, why, for?}]}` | when you ask it to suggest tasks, or when the next step is for another of your agents (`for`: its name) | puts 1 to 5 tasks under Suggested on its page; **Start** sends one back to it. Nothing starts on its own |

## Safety

- Semper's MCP server listens only on 127.0.0.1:7725, apart from the app, and answers only `POST /mcp` with the key. It refuses requests from web pages, caps their size and rate, and runs nothing.
- Your key and each routine's key live only in your keychain. Semper sends a routine's key only to the address you pasted for that routine, and takes the address only when it is https on one of Grok Bot's own domains: `cursor.sh`, `cursor.com` or a name under one. The key goes in a header, never in the address, and never after a redirect. Each request names Semper in its `User-Agent`.
- What agents report is shown as text, never as HTML or a page. Links become cards only when they are real http or https addresses.
- When your Mac sleeps, agents cannot reach Semper. Reports made then are lost; the agent's next run reports again.
- If the people who make Semper must stop official mode for everyone, a line in Semper's newest release does it (`semper-provider-off: grokbot-official`): Semper then sends nothing to a routine and its MCP server stops listening, until a later release drops the line. Semper says so in Settings. You cannot turn it back on yourself before that. Semper asks GitHub for its newest release about once a day; if you turned the version check off in Settings, the line cannot reach your copy, and Settings says so.

## Where requests go

| Address | What goes there |
| --- | --- |
| The webhook address you pasted for an agent's routine: https, on `cursor.sh`, `cursor.com` or a name under one | Your answer or message, and that routine's key. One request per answer |
| `api.github.com`, about once a day | A request for Semper's own newest release, with nothing about you or your agents. It carries the off switch above |

Nothing else goes out for Grok Bot. Semper never polls it. If a routine refuses an answer, Semper says so and does not send that answer again by itself.

## For the Grok Bot team

If you want Semper to stop, to connect differently, or to identify itself another way, open an [issue](https://github.com/dalton-hq/semper/issues) or a private [security advisory](https://github.com/dalton-hq/semper/security/advisories/new). We turn Semper's connection to Grok Bot off within 7 days of your request, through the off switch above and a release. After a "no", we do not look for another way in.

## Turn it off

Settings, Connections, Grok Bot, **Turn off official mode**. Semper stops its MCP server and forgets its key. Your agents and their history stay. Remove the connector in Grok Bot too, and close the connection if nothing else uses it. Run `tailscale serve --https=443 off` for Serve or `tailscale funnel --https=443 off` for Funnel.
