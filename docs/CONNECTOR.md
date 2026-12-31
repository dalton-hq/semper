# The Semper connector

**Not offered in the app yet.** Claude Duet, OpenAI dots and Meta Muse come soon, and Rakazo later (DECISIONS 405): their rows in Settings, Connections say so and have no way to connect. The code is here and works as this page says. To help test one, open Semper in your browser, open the browser's console and run:

```js
localStorage.setItem("semper.early", "on")
```

Reload, and the rows have their buttons. `localStorage.removeItem("semper.early")` takes them away again; a platform that is on stays on. Other MCP agents, under **More platforms**, need none of this.

For agents in the cloud or on another computer. A script, an agent or your own code on the computer Semper runs on needs none of this: one line connects it, see [OWN_BOTS.md](OWN_BOTS.md).

The Semper connector is how agents on any platform with custom MCP connectors report to Semper: Claude Duet, OpenAI dots, Meta Muse, Rakazo, Grok Bot and any other MCP agent (DECISIONS 198, 303, 336). Semper never reads these platforms. Your agents call Semper's tools themselves, and your answers wait in Semper until they pick them up. It takes about 5 minutes per platform.

Grok Bot uses the same connector in official mode, with its own setup and key: [GROKBOT_OFFICIAL.md](GROKBOT_OFFICIAL.md). This page is about Claude Duet, OpenAI dots, Meta Muse, Rakazo and other MCP agents.

**What is tried for real.** Claude Duet, on one account on a Team plan, in December 2026: it signed in, checked in, asked a question, reported, and picked up the answer given in Semper. For OpenAI dots, Meta Muse and Rakazo the connector is tested against stand-ins only, so some steps below may not match what those apps show you. The Semper relay is not running yet either: until it is, Semper opens your address through a Cloudflare tunnel it runs itself (below). Tell us how it goes, in an [issue](https://github.com/dalton-hq/semper/issues). Semper is an independent project: none of these makers made it, reviewed it or endorses it.

## What you get, and what you do not

You get, for every agent that reports:
- a light that says it is working, from its check-in,
- each of its conversations as a thread of its own, and each job it repeats (see [Chats](#chats)),
- in each: what you asked, what the agent says it did, its questions and what it made,
- its questions in your Inbox, answered from Semper,
- a line on an ask that waits in the agent's own app, with **Open in Duet**, **Open in ChatGPT** or **Open in Muse**. Rakazo runs at an address of its own, so Semper has nothing to open there.

You do not get, because only the platform shows them:
- the word-for-word chat: what you read in Semper is the agent's own account of it, and Semper says so,
- what the agent did between reports,
- its own approval cards and rules: you answer those in Claude Duet, ChatGPT, Muse or Rakazo, never in Semper,
- agents that never call the connector.

## What you need

- Semper running on a Mac (or another computer) that stays awake while your agents work.
- For Claude Duet: a Claude plan with custom connectors and Duet. For OpenAI dots: a ChatGPT plan that lets you add a custom MCP connector. For Meta Muse: a Muse account that can add custom connectors. Muse is for adults in the US (some guides say Canada too), and custom connectors may not be on every account. For Rakazo: one you run, or its cloud, where you may add an MCP server. An organization can turn that off for its members.

Claude's custom connectors must be reachable from the public internet, and ChatGPT adds a connector by its URL. Semper gives your computer a public address in one of four ways:

- **A Cloudflare tunnel Semper runs** (the default while the Semper relay is not live, DECISIONS 282): no account, nothing to type. Semper runs Cloudflare's free tunnel program, `cloudflared`, and your computer gets `https://<name>.trycloudflare.com`. If `cloudflared` is not on your computer, **Get cloudflared** downloads one pinned release from Cloudflare's GitHub and keeps it only if it matches the copy Semper expects. Cloudflare ends TLS, so it can read what passes through: see [A Cloudflare tunnel Semper runs](#a-cloudflare-tunnel-semper-runs).
- **The Semper relay** (the default once it is live; not live yet): nothing to install, no account. Your computer gets `https://<id>.<relay domain>`, where `<id>` comes from a key Semper makes once and keeps in your keychain, so the address stays yours. The relay passes each connection on to your computer still encrypted and does not read it: it sees that a connection came, and from where. [Safety](#safety) says what whoever runs the relay could do. Your computer gets its own certificate from Let's Encrypt, accepting its [Subscriber Agreement](https://letsencrypt.org/repository/) for you, and keeps the certificate and its key in your keychain.
- **Your own Tailscale Funnel**, with no Semper relay in the path: [Tailscale](https://tailscale.com), signed in, with [Funnel](https://tailscale.com/kb/1223/funnel) allowed for this computer. Funnel gives Semper's door a public https address on your tailnet's name.
- **Your own address**, for testing: any https tunnel you run that points at Semper's door, such as a Cloudflare quick tunnel. You paste the address it gives you. Whatever runs the tunnel can read everything that passes through it: see [Your own address, for testing](#your-own-address-for-testing).

## Set it up: about 5 minutes

Settings, Connections, the platform's row, **Set up**. The sheet has three steps and opens one at a time. Semper sees by itself when a step is done: its light comes on, it folds, and the next one opens. **Show** opens a folded one again.

1. **Your address.** Click **Turn on Claude Duet** (or **Turn on OpenAI dots**, **Turn on Meta Muse** or **Turn on Rakazo**). The light says "Getting your address...", then "Your address is ready:" and its name in a few seconds, the first time maybe a minute. While the relay is not live, the address comes from Semper's Cloudflare tunnel. **Check the door** sends one request out through the tunnel or the relay and shows whether it came back to Semper. The other doors are under **Other ways in**.
   With your own Funnel instead: open **Use your own Tailscale Funnel instead (no Semper relay in the path)** and click **Use my own Funnel**. Run the command the sheet shows, in Terminal: `tailscale funnel --bg 7725`. Semper never runs it for you. Click **Look at Funnel**: Semper reads `tailscale funnel status --json`, which changes nothing, and shows the public address. If other people use this computer, turn Funnel off before you quit Semper (`tailscale funnel --https=443 off`): while Semper is closed, another user could take its port and receive what your agents send. **Use the Semper relay instead** goes back. Switching changes the address, so add the connector again.
   With your own address instead: open **Use another address (for testing)**, start a tunnel, paste its address and click **Use this address**. The next section says how.
2. **Add Semper there, then allow it here.** What to do depends on the platform:
   - **Claude Duet**: click **Add Semper to Claude**. Claude opens its own window with the name and the address filled in. Click **Continue**, then **Add**, then **Connect** beside Semper in Claude's list. On a Team or Enterprise plan an owner adds it once for everyone: **On a Team or Enterprise plan**, **Add it for the team**.
   - **OpenAI dots**: **Copy the address**, then **Open ChatGPT's plugins**. There: the plus, **Add custom MCP server**, the name Semper, the address, OAuth, **I understand and want to continue**, **Create as a plugin**. Then install it from [your own plugins](https://chatgpt.com/plugins?view=personal), so your dots can use it ([OpenAI's steps](https://developers.openai.com/api/docs/guides/custom-mcp-server), read on 28 December 2026).
   - **Meta Muse** and **Rakazo**: **Copy the message** and send it to Muse, or to your bot in Rakazo. It makes the connection, starts the sign-in and then says hello, so step 3 needs nothing from you. More on [Rakazo](#rakazo).
   - **Another MCP agent**: give it the address as a remote MCP server. For Claude Code or Codex on another computer the sheet has one line: `claude mcp add -s user --transport http semper <address> && claude mcp login semper`, or `codex mcp add semper --url <address>`. On the computer Semper runs on, use [`semper connect`](OWN_BOTS.md#a-coding-agent) instead: no address, no sign-in.

   The address ends in the platform's own path: `/mcp/duet`, `/mcp/dots`, `/mcp/muse`, `/mcp/rakazo` or `/mcp/other`.

   When the platform connects, it opens Semper's page. The page shows a word, such as **otter**, and waits: nothing to type. Semper shows the request in this step, in your Inbox and as a notification if they are on, with a few words to pick from: "Claude Duet wants to connect. If you just added Semper in Claude, its page shows a word. Pick that word." Pick the word on your page and click **Allow**. The page goes on by itself. **Deny** ends it, and the page says so. A page waits 10 minutes, for that platform only. If it runs out, your Inbox says so: ask again from Claude or ChatGPT. If your word is not in the list, or you did not start a connection, click Deny. Anyone who knows your address can open such a page, so Semper never says which word is whose, and a word no page shows connects nothing.
3. **Say hello to your agent.** Send it the words in the sheet: "Check in with Semper, report what you are working on, and ask me one question there." The light waits for its first check-in, then links to the agent. Semper's connector tells the agent when to check in, report, ask and pick up your answers, and each tool says it again, so later runs need no words. The agent names itself: a short name like `blog`, from its own role or name, the same every run. A second agent on the same connection picks its own name.

   Claude asks before Duet uses each Semper tool, and the run waits there until you allow it. To stop that, open Semper in [your connectors](https://claude.ai/customize/connectors/yours), then **Permissions**, and pick **Always allow**. On a team, Claude can still ask after that, until an owner turns on **Allow "Always allow" for connector tools** in [the organization's Cowork settings](https://claude.ai/admin-settings/cowork). It is [off by default](https://support.claude.com/en/articles/13455879-use-claude-cowork-on-team-and-enterprise-plans), and it covers every connector for the whole team, not only Semper: the owner decides. Semper's tools add to your own Semper only: they delete nothing and reach nothing else. Nothing in Semper wakes Duet, so it picks your answer up when it next checks in, or at once when you tell it "Check Semper for my answer."

## When nothing happens

The sheet says in one line where it stops, and after a minute where to look. `semper doctor` says the same in a terminal, one line for each platform that is on:

| What it says | What to do |
| --- | --- |
| It is off, and an app called it | Turn it on, then connect again there |
| Your address is not ready, or does not answer | Wait a minute. The words say what is wrong. **Other ways in** has other doors |
| It has not asked to connect yet | Add Semper there and click Connect. After a minute the sheet checks by itself that your address answers |
| It found your address and has not asked | Click Connect there |
| It called a path Semper does not know | Copy the whole address again |
| It asks to connect | Pick the word its page shows, then **Allow** |
| The request waited too long, or you clicked Deny | Click Connect there again |
| Connected, and no agent has checked in | Send the words of step 3. If the agent says that it did, it waits for you to allow Semper's tools: look in your conversation with it |
| An agent's last call did not go through | The line says why |

Semper cannot see into the platform. It says what reached it, and what did not.

**If your agent does not check in.** Some platforms may not pass a connector's instructions on to the agent. Open **If your agent does not check in** under step 3 and paste the text into the agent's instructions. It names no id: the same text works for every agent, and it says `semper_suggest` too: only when you ask for ideas, and never to start a suggested task on its own.

**Deadlines still need your words.** A deadline that counts reports needs the agent to name the deadline's id, like `blog-daily`, in its report. The agent cannot know the id you chose, so add one line to its instructions, such as "blog-daily is the daily post." The connector already tells it to name a deadline id you give it.

## Names

An agent's name is how Semper tells agents apart on a platform: lowercase letters, digits and -, up to 48 characters, like `blog`. A name Semper cannot keep gets one sentence back: "agent must be a short name for yourself: lowercase letters, digits and -, up to 48 characters, like blog." Nothing is recorded.

The first check-in with a new name adds a new agent. If an agent calls itself something else on a later run, Semper shows both: it never guesses that two names are one agent, and it drops nothing. The first keeps its history; the new one starts its own. The check-in answer tells the agent it is new and names the platform's other agents, so one that renamed itself by mistake checks in again under its old name at once. Semper cannot merge or rename agents yet.

Grok Bot's official mode is different: you give each Grok Bot agent its Semper id, and it uses that id exactly ([GROKBOT_OFFICIAL.md](GROKBOT_OFFICIAL.md)).

## Chats

An agent can be in several conversations at once. In Semper each is a chat: a thread of its own under the agent, with its own questions and its own box. A job the agent repeats, like a morning brief, is one chat for all its runs.

- **How Semper knows.** The platforms do not tell a connector which conversation a call is from. So the first check-in in a conversation gives the agent a short chat id, like `nts4m9`, and the agent names it in every later call from there. You do nothing.
- **When the agent forgets it**, what it says goes under **Other**. Semper does not guess which chat it was.
- **Where your words go.** An answer goes back to the chat that asked. A message you write in a chat waits for that chat. A message you write on the agent's page waits for the next chat that checks in, whichever it is.
- **What it shows.** Your words as the agent repeats them, its questions, and its report: one line, and the fuller account it gives. The agent can shorten or misremember. The word-for-word chat stays in its app: **Open in Duet** takes you there.

What an agent reported before Semper had chats is under **Other** too.

## A Cloudflare tunnel Semper runs

While the Semper relay has no domain, turning a platform on starts a [Cloudflare quick tunnel](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/do-more-with-tunnels/trycloudflare/): no account, nothing to type, and it works on a network that blocks every inbound connection, because `cloudflared` connects out.

1. Click **Turn on Claude Duet**. Semper looks for `cloudflared` on your `PATH`, then in `/opt/homebrew/bin`, `/usr/local/bin` and Semper's own `bin` folder. If none is there, the light says "Semper needs cloudflared, Cloudflare's free tunnel program, to open your address." Click **Get cloudflared**: Semper downloads cloudflared 2026.11.2 for your computer from `github.com/cloudflare/cloudflared` and keeps it in `~/.semper/bin` only if its SHA-256 matches the one written in Semper's code. Anything else is deleted, and the sheet says so. You can also install it yourself (on a Mac: `brew install cloudflared`).
2. Semper runs `cloudflared tunnel --no-autoupdate --metrics 127.0.0.1:<a free port> --url http://127.0.0.1:0 --config ~/.semper/cloudflared.yml`. The file has one rule: every call goes to `~/.semper/door.sock`, a private file only you can open. (On Windows the tunnel leads to port 7725.) Semper reads the address from cloudflared's own metrics endpoint, and checks the door through it by itself. The light says "Getting your address...", then "Your address is ready."
3. Copy the connector address, such as `https://brave-otter.trycloudflare.com/mcp/duet`, and add a custom connector named Semper with it. For Claude, **Add Semper to Claude** fills it in for you. For OpenAI dots, add it in ChatGPT's connector settings: Semper has no link to them.

If Cloudflare is busy (it answers 429 when too many quick tunnels start), the light says "Cloudflare is busy. Semper tries again in 1 min." Semper waits 30 seconds, 1 minute, 2 minutes, then every 2 minutes.

**The address across restarts.** cloudflared runs in its own process group, so quitting or updating Semper leaves it running, and the next Semper finds it again (it keeps the pid and the metrics port in `~/.semper/tunnel.json`). While Semper is closed the tunnel leads to no one: another user of the computer cannot open the private file. A tunnel from before 2026-12-28 led to the port, so Semper replaces it once, with a new address. If the tunnel stops anyway, as when the Mac sleeps with the lid closed and Cloudflare drops the tunnel, Semper starts a new one, and a quick tunnel's address changes each time it starts. Claude or ChatGPT keeps the old address, so your agents cannot reach Semper until you give it the new one. Semper says so as soon as the door answers through the new address:
- **In your Inbox**, one card per platform that has a connection, with a notification if they are on: "Claude Duet's address changed. Claude still uses the old one, so your agents cannot reach Semper. Give Claude the new address." Under it the new address, **Copy the new address**, **Add Semper to Claude** and **Open Claude's connectors** (**Open ChatGPT's plugins** for OpenAI dots, **Open the setup** for the others) and **Dismiss**.
- **In the platform's row and sheet**: "The address changed at 21:20. Give Claude the new one." with the new address, and step 2 with **Add Semper to Claude**.

Then: in Claude, remove the old Semper connector (Claude cannot change its address), click **Add Semper to Claude**, then **Connect**, then pick the word its page shows in Semper and click **Allow**. A reconnect always waits for your Allow, even from the same Claude: Semper never connects anything by itself. Your agents carry on: an agent that checks in under its own name is the same agent, in the same thread, with its history, and what waited for it is handed over. If you added a new connector and kept the old one, the sheet lists both, each with when it was made, and the old one says "Not used since the address changed. Claude's old connector still points at the old address: remove it in Claude, then Revoke it here." Semper does not revoke it for you. The card goes by itself once Claude connects or calls Semper with the new address. **Dismiss** hides the card for that change until Semper restarts; the sheet still says it. Turning the platform off ends it too. **Turn off Claude Duet** (once no other platform is on) or **Use the Semper relay instead** stops the tunnel.

**Sleep and lost networks.** When your Mac sleeps or loses Wi-Fi, cloudflared loses its connection to Cloudflare and the address stops answering. The light says "The tunnel lost its connection. Semper waits for it to come back." and the address stays: a short outage comes back by itself, with the same address. If it is gone long enough, Cloudflare deletes the quick tunnel (after about 12 minutes, the one time we measured it), and cloudflared's log says "Tunnel not found". Semper then stops it and starts a new one, so the address changes, as above. Semper also starts a new one after 15 minutes awake with no connection; the hours your Mac sleeps do not count (DECISIONS 285).

**The trade-off, plainly.** Cloudflare carries this address and can read what passes through it. TLS ends at Cloudflare, not on this computer: it can read paths, tool calls, what your agents report, your one-time code and the tokens Semper issues. Semper's sign-in still guards the door. Once the relay is live, it leads again: the relay passes the encrypted bytes on and does not read them. Settings, Usage declares the process, the download and its hash, the metrics port and its files under **Cloudflare tunnel**.

## Your own address, for testing

Use this when you want to run the tunnel yourself, for example another tunnel than Cloudflare's. A tunnel you run makes an outbound connection and gives Semper's door a public https address. It is under **Other ways in** while Semper's own tunnel is the door.

With a Cloudflare quick tunnel, which needs no account:

1. Install `cloudflared` from Cloudflare (on a Mac: `brew install cloudflared`). Here it is a tool you run: Semper does not start this one or call it.
2. In Terminal, run the command the sheet shows, with Semper's door port: `cloudflared tunnel --url http://127.0.0.1:7725`. Leave it running while Semper runs. If other people use this computer, stop it before you quit Semper: another user could take the port and receive what your agents send. It prints an address like `https://your-name.trycloudflare.com`.
3. In the sheet, open **Use another address (for testing)**, paste that address and click **Use this address**. Semper takes only `https://name` or `https://name:port`: no path, no query. Anything else gets one line that says what to paste.
4. Click **Check the door**. Semper calls the address once, out through the tunnel and back, and shows whether its own door answered.
5. Add the connector in Claude with the address the sheet shows, such as `https://your-name.trycloudflare.com/mcp/duet`, and allow it in Semper as usual.

A quick tunnel gets a new address each time it starts. Paste the new one in the sheet, then add the connector again in Claude with it: the old address stops working, and Semper names only the new one. **Use the Semper relay instead** goes back. Semper keeps the address in `config.toml` (`[connector] door = "address"` and `address`), so it holds across restarts, but only the tunnel decides whether it still works.

**The trade-off, plainly.** With the relay and with Funnel, TLS ends on your computer. With your own address, TLS ends at whatever runs the tunnel, here Cloudflare, not on this computer. It can read everything that passes through: paths, tool calls, what your agents report, the approval page and its match word, and the tokens Semper issues. Semper's sign-in still guards the door, but use this for testing, and stop the tunnel (Control-C in its Terminal) when you are done. Settings, Usage says the same.

## What Semper knows, and the connection log

Semper cannot see Claude or ChatGPT. It knows when a connection last made a call it took, when its own address changed, and whether its own address answers. So it says only that: "Claude last reached Semper 50 s ago.", or, after the address changed with no call since, "Claude has not reached Semper since 19:45 yesterday. Your messages wait until it does." It never says a platform is connected because a connection exists or a call came before the change. The thread's composer, the sidebar and the setup sheet say it.

The setup sheet's **Connection log** lists, newest first: each request to connect with the client's name and how it ended (allowed, denied, expired, replaced, or ended when the platform was turned off or Semper restarted), each connection made and revoked, each change of Semper's address from and to, each connection left on the old address, and each call Semper refused, with why and what to do (bad arguments, a revoked or expired token, a token for another platform, a path no platform has). It keeps up to 500 lines a platform in Semper's database. Refused calls and requests have their own part of those, so a stranger who tries your address without end cannot push out the connections you made and revoked. It never keeps a token, a code, a match word or what an agent wrote.

An app that calls a platform that is off is told so, and your Inbox says which platform it was, with the way to its setup. Nothing turns on by itself: if the app was not yours, dismiss the line.

## How answers reach an agent

- **Claude Duet:** your answers and messages wait in Semper. Duet gets them when it calls `semper_answers`, which the connector tells it to do at the start of every run. Semper shows "Waits in Semper until planner checks in.", then "Handed over to planner at 09:42." Each is handed over once, and waits across restarts until then. A reply to one of its messages, or a Cite, goes as a quote in your words, since the connector cannot link a reply. Semper cannot wake Duet: Duet takes work only from its own apps.
- **OpenAI dots:** your words wait in Semper too, and Semper sends the dot one event, `answers_waiting`, through OpenAI's [MCP Events](https://developers.openai.com/plugins/build/mcp-events). The event names the agent and nothing else: the dot picks up the words with `semper_answers`. Semper sends each event once, at most one per agent every 30 seconds and 60 an hour, and never again when it cannot tell whether one arrived.
- **Meta Muse:** like Claude Duet. Nothing outside Muse can wake it: it picks up your words the next time it checks in, on a run you or its own schedule starts. Muse can ask you before it uses a connector ("Ask on first use"). Until you allow it there, a scheduled run may wait for your tap.
- **Rakazo:** like Claude Duet, until you tell a bot to watch Semper. Then Rakazo asks Semper every few minutes whether something waits for that bot, and starts it when it does. Semper answers yes or no, never with your words: the bot gets them from `semper_answers`. See [Rakazo](#rakazo).
- **Another MCP agent:** like Claude Duet.

**Suggest tasks** on an agent's page (or `/suggest` in its box) asks it what it could take on next, with your words and one line more: "Call semper_suggest with them." Like any message, it waits until the agent checks in.

**Hand work to another agent.** Tell an agent about another one: "When something needs booking, suggest it for travel in Semper." When its work gets there, it suggests the task by that name, and Semper shows it under Suggested with **Send to travel**. You send it with one click, whatever makers the two are from. The agents never talk to each other, and Semper does not tell one about the others: it knows only the names you give it.

**Keep going** on an agent's page (DESIGN 7.16) has Semper queue its next task when a run ends. Semper cannot start a run on these platforms, so the task waits like any message, and the agent gets it when it calls `semper_answers` once more at the end of its run, as the connector tells it to.

## Rakazo

[Rakazo](https://github.com/elie222/rakazo) is open source: you run it yourself, or use its cloud. These steps come from its public docs, read on 27 December 2026. Nobody has tried them with a real Rakazo yet.

**Add the connector.**

In Semper: Settings, Connections, Rakazo, **Set up**, **Turn on Rakazo**. Then **Copy the message** and send it to your bot. [Rakazo's docs](https://rakazo.com/docs/integrations/) say a bot takes a remote MCP server's address in the chat and shows a connection card: check the address and choose **Connect**. Semper's page opens and shows a word. Pick that word in Semper and click **Allow**. The bot then checks in, asks you something, and makes the routine that starts it when you write to it.

Or fill in Rakazo's form yourself:

1. Copy the address in the sheet, under **Or fill in Rakazo's form yourself**. It ends in `/mcp/rakazo`.
2. In Rakazo, on the web or the desktop app, choose **Connect apps** at the bottom of the sidebar. **Integrations** opens. Choose the **+**, then **MCP server** ([its docs](https://rakazo.com/docs/integrations/)).
3. Name it Semper and paste the address. Pick OAuth, and which spaces and bots can use it. Choose **Save and sign in**.
4. Semper's page opens and shows a word. In Semper, pick that word and click **Allow**.
5. Send a bot the words of step 3.

**Stop it from asking at each call.** Rakazo may ask you before a bot uses each Semper tool. In a run that starts by itself nobody is there to answer, and Rakazo drops the request after 30 minutes unless you changed that ([its docs](https://rakazo.com/docs/approvals/)). To stop the asking: **Your apps**, **Manage MCP servers**, Semper's **Tool permissions**, then **Allow** for Semper's tools. They add to your own Semper only.

**Have a bot start when you write to it.** Without this, what you write waits for the bot's next run. The message above asks for it already. For another bot, step 3 of the sheet has a message of its own, under **Have another bot start when you write to it**. It asks the bot to make a routine that watches Semper for `answers_waiting` and to check every 5 minutes ([how Rakazo watches](https://rakazo.com/docs/routines/)). Each bot needs its own. Semper cannot see whether a watch exists, so it still says "Waits in Semper until mailroom checks in."

**If you run Rakazo yourself:**
- It needs no setting to reach Semper: Semper's address is a public https one. `MCP_ALLOW_PRIVATE_ENDPOINT` is for private addresses, and it opens them for the whole server. Leave it off.
- Open Rakazo at the address its `WEB_ORIGIN` names. The sign-in goes back to `<that address>/mcp/oauth/callback`, and Semper sends you back only there: over https, or on this computer.
- Rakazo's server must be able to reach the internet, since it calls Semper at its public address even when both run on one computer.
- The same Rakazo can connect again and its bots keep their names. Two Rakazos at different addresses are two connections: a bot in one cannot take a name the other uses.

**What Semper does not do.** Rakazo has an API of its own. It shows no history and no scheduled runs, and it cannot answer an approval, so Semper does not use it (DECISIONS 338).

Semper has no tie to Rakazo or its maker. Its [terms](https://rakazo.com/terms) keep its name and logo to itself, so Semper shows a letter, not a logo.

## Meta Muse's terms

Meta's [platform terms](https://platform.muse.ai/terms) count an MCP server as a connector. They ask whoever makes one "available through Muse" to send it for review first, and let them say it "works with Muse" only after Meta approves it. Guides by others say Meta does not review a custom connector you add to your own account. The terms do not say so either way. So: Semper is not a Meta-approved connector, and the choice to add it to your own Muse is yours. Meta did not make, review or endorse Semper.

## The tools agents call

| Tool | When | What it does |
| --- | --- | --- |
| `semper_checkin {agent, run_title?, chat?, job?, asked?}` | the start of every run | shows the agent working; says when answers wait, here and in its other chats. The first one in a conversation answers the chat id. `job` names repeated work, `asked` is what you asked for, in your words. A new name adds a new agent, and the answer says so |
| `semper_answers {agent, chat?}` | right after the check-in, and once more after `semper_report` | hands over your answers and messages for this chat, and those for no chat in particular, once each. The second call picks up the next task Keep going queued, if any (DECISIONS 292) |
| `semper_ask {agent, chat?, question, options?, urgency?, in_app?}` | when you must decide | puts the question in your Inbox; returns an `ask_id` at once and never waits. `in_app: true` says it waits in the agent's own app too |
| `semper_ask_approval {agent, chat?, action, details?, urgency?}` | before it does something you want to approve first | puts one thing to approve or deny in your Inbox: `action` in one line, under 280 characters, and all of it in `details`, up to 6,000. Returns an `ask_id` at once and never waits. The answer has a `decision`, `approved` or `denied`: only `approved` is a yes, to exactly that, once. The agent asks because it is told to: Semper cannot stop one that does not. It does not answer the approval cards the agent's own app shows |
| `semper_report {agent, chat?, status, summary, details?, links?, deadline?, in_app?}` | the end of every run | `done`, `failed`, `blocked` (the summary says what it needs) or `working`; one line, under 280 characters, and `details`, up to 6,000, for what it did and found. With `blocked`, `in_app: true` says it waits in the agent's own app |
| `semper_suggest {agent, chat?, tasks: [{title, why, for?}]}` | when you ask it to suggest tasks, or when the next step is for another of your agents | puts 1 to 5 tasks under Suggested, each a title of up to 120 characters and a why of up to 280. You start one with **Start**, which sends "Go ahead with this task: ..." the way any message goes. With `for`, the name of another of your agents, you get **Send to** that agent instead. Nothing starts on its own |

**Another MCP agent** is your own program, so it gets two things more (DECISIONS 359): `expires_in` on `semper_ask` and `semper_ask_approval`, the seconds until the question ends by itself, and `semper_take_back {agent, ask_id}`, which ends a question it asked that needs no answer any more. An approval that ended either way is never a yes. The agents of every other platform have the six above and nothing else. If the program runs on this computer, it needs none of this page: [connect it with one line](OWN_BOTS.md).

A dot also sees the event `answers_waiting {agent}` in `events/list`, and subscribes to it once. A Rakazo bot sees the same event and watches it.

## Safety

- Semper's door listens only on this computer, on port 7725 and on the private file `~/.semper/door.sock`, apart from the app. Semper's Cloudflare tunnel or the Semper relay, while the connector is on, or Funnel or a tunnel, which you run and can stop, is what makes it public. Semper names only that public address in its OAuth metadata, never what a request says.
- With Semper's Cloudflare tunnel, TLS ends at Cloudflare, and it can read the connector's traffic (above). Semper downloads only the pinned cloudflared, from GitHub, with no credential, and keeps it only if its hash matches. It runs cloudflared with `--no-autoupdate` and a minimal environment, and reads only its address from cloudflared's metrics endpoint on 127.0.0.1.
- With your own address, TLS ends at whatever runs the tunnel, and it can read the connector's traffic (above). Semper checks the address you paste and calls only that address.
- With the relay, TLS ends on your computer: the relay passes the encrypted bytes on and does not read them, so no path, tool, match word, code or token shows there. It holds no key. Whoever runs the relay could still answer Let's Encrypt's check for your address, get a certificate of their own and read the traffic; with your own Funnel or your own address, the relay is not in the path. Semper signs each request to the relay with its key, which stays in your keychain. Each public address gets its own limit of calls a minute. If the relay or Let's Encrypt has trouble, the sheet and the platform's row say so with a light, in their words, and Semper keeps trying.
- Each platform has its own address and its own sign-in. A token Claude got works only on `/mcp/duet`; one ChatGPT got works only on `/mcp/dots`; one Muse got works only on `/mcp/muse`; one Rakazo got works only on `/mcp/rakazo`.
- Sign-in is OAuth 2.1 with PKCE, as the MCP spec asks. You allow each new connection with a click on **Allow** in Semper, on this computer, after you pick the word its page shows from a few in the app. A device you paired cannot allow one. Nothing is ever allowed for you. The page learns only how its request stands (waiting, allowed, denied, expired or replaced), by its own random id, and the code Claude or ChatGPT swaps for a token goes back to them only after your click. Semper keeps tokens only as hashes; an access token lasts an hour, a refresh token 30 days and changes each time it is used. Settings revokes one connection or all of them.
- Semper fetches a client's details only from the platform's own hosts (claude.ai, claude.com and anthropic.com; chatgpt.com and openai.com; muse.ai), and sends people back only to those hosts and, for Muse, agent.meta.ai. Rakazo can run anywhere, so for Rakazo Semper sends people back to any https address or to this computer, only on the path `/mcp/oauth/callback`, and the request in Semper names the address. Allow it only if it is your Rakazo.
- A dot's event goes only to an https address on chatgpt.com or openai.com that answered Semper's check, signed with the secret ChatGPT gave (Standard Webhooks). The secret lives only in your keychain. No redirects.
- Each connection you allowed has its own limit of calls a minute, and strangers share a small one, so nobody who finds your address can keep your agents out. Someone who floods it can slow down a new sign-in while it lasts: try again a minute later.
- On **Rakazo** and **Another MCP agent**, more than one installation can connect, so a name belongs to the connection that uses it. Another connection that asks for the same name is refused and told why, and the connection log says so. If you connected the same agent again and it is refused its old name, revoke its old connection in the sheet.
- The door refuses requests from web pages, caps their size and rate, and runs nothing. What agents report is shown as text, never as HTML or a page.
- When your Mac sleeps, agents cannot reach Semper, through the relay or Funnel. Reports made then are lost; the agent's next run reports again.
- If the people who make Semper must stop a platform for everyone, a line in Semper's newest release does it, such as `semper-provider-off: claude-duet`. Semper then sends nothing to that platform's agents and closes its path on the door, until a later release drops the line, and says so in Settings.

Settings, Usage shows every address, route and call the connector makes, with a count of each.

## Turn it off

Settings, Connections, the platform, **Open the setup**, then **Turn off Claude Duet** (or **Turn off OpenAI dots**, **Turn off Meta Muse** or **Turn off Rakazo**), and confirm. Every connection of that platform is revoked and a dot's subscriptions are dropped. Your agents and their history stay. When no platform and no Grok Bot official mode is on, the relay address closes at once. When no platform is on, Semper stops its Cloudflare tunnel, and that address is gone. Remove the connector in Claude, ChatGPT, Muse or Rakazo too, and any routine there that watches Semper. With Funnel, run `tailscale funnel --https=443 off` when nothing else uses it; with your own address, stop the tunnel.
