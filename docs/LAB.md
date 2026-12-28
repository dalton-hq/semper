# The local lab

The lab runs a stand-in for every outside party Semper talks to, on this computer, next to a scratch Semper. Then one command runs Semper end to end through real binaries, real sockets, real TLS and real ACME, and prints one line a step. DECISIONS 235 to 238 say why it is built this way; ARCHITECTURE 22.5 says how.

```
make lab        # the stand-ins and a scratch Semper in lab mode
make lab-test   # the end-to-end script: one pass, fail or skip line a step
make lab-show   # every platform on and working, kept alive; opens the lab's Semper
make lab-down   # stop it all, remove the lab's home and its keychain items
```

## It never touches your real Semper

- Its home is `~/.semper-lab` (or `SEMPER_LAB_HOME`). `make lab` and `make lab-down` refuse `~/.semper`, anything inside it, and any folder that is not a lab's.
- Its ports are 17724 to 17727. Lab mode refuses the real ones, 7724 to 7727.
- Its keychain service is `semper@<lab home>` (DECISIONS 234). `make lab-down` deletes that service's items and no other.
- Lab mode turns on only with `SEMPER_LAB` set to the same folder as `SEMPER_HOME`, in a development build, with the lab's `lab.json` in that home. In lab mode Semper runs only the mock provider: no real platform can be connected, and no prompt can reach a real bot.
- It says so: one warning when it starts, a line on the Usage page, and "Lab: a scratch Semper, not your real one." in the sidebar.

`make lab-test` acts as the person, on the lab's Semper only: it reads the one-time OAuth code, clicks Send it and Drop on held hook events, confirms the pairing's check code, and answers the planner's question from the fake phone. It never answers an agent's approval.

## Before you start

- Docker Desktop, running: `open -a Docker`. The lab uses `docker compose`.
- About 2.5 GB of images the first time: the mail server (1.1 GB) and the Go image that builds Pebble and the relay (1.3 GB). The lab's own images are small. The first build takes a few minutes.
- These ports free on 127.0.0.1: 443, 13025, 13993, 14000, 15000 and 17724 to 17727. Docker Desktop publishes 127.0.0.1:443 without a password. Nothing listens on your network.

## What each stand-in replaces

| Stand-in | Replaces | Where |
|---|---|---|
| Pebble v2.10.3 | Let's Encrypt: issues the relay address's certificate over ACME, TLS-ALPN-01 | `https://localhost:14000/dir`; its roots at `https://localhost:15000/roots/0` |
| pebble-challtestsrv | Public DNS: every name is the relay, as `*.<domain>` is for a real relay domain | inside the lab's network |
| The relay, built from `deploy/relay` | The Semper relay at its public domain | `connect.relay.localhost` and `<id>.relay.localhost` on 127.0.0.1:443 |
| Postfix and Dovecot (docker-mailserver 17.0.0) | A mail provider: IMAP over TLS for email hooks, SMTP to send to it | SMTP 127.0.0.1:13025, IMAP over TLS `localhost:13993`, `lab@lab.localhost` |
| A Go program with `internal/link` | The phone app: pairing, pinned mutual TLS, the Secure Enclave (a software key) | `cmd/semper-lab` |
| A sink on this computer | Apple's and Google's push services | in process, for one run |
| The Hermes mock | An agent platform, for hooks and Stop all | in Semper, as `--provider mock` |
| `cmd/semper-lab test` | Claude Duet's side of the connector: OAuth, MCP, held answers | through the relay |

The lab's own root signs Pebble's server and the mail server. Pebble makes a new issuing root each time it starts; `make lab` fetches it. Both are in `~/.semper-lab/roots.pem`, which the lab's Semper trusts beside this computer's roots. Nothing else trusts them.

## What `make lab-test` checks

Each line is `pass`, `fail` or `skip`, with what happened. A failed step skips the steps that need it.

1. **The relay.** It answers on 127.0.0.1:443 as `connect.relay.localhost`, with a certificate from Pebble.
2. **Claude Duet on.** Semper gets its address from the relay and waits for "Your address is ready." The address's certificate came from Pebble through the relay (TLS-ALPN-01). Check the door passes through the relay.
3. **Claude Duet's side**, from outside, through the relay: the 401 that names the resource metadata, the resource and server metadata, dynamic registration, the authorize page, the person's Allow through the app's API with the word the page shows, the token with PKCE, `tools/list`, `semper_checkin` and `semper_ask`, a message the person sent that waits until `semper_answers` hands it over, and Suggested tasks: Suggest tasks picked up, `semper_suggest` with two tasks, Start, and the start's words picked up.
4. **The relay's log** holds no path, tool name, code or token.
5. **Funnel**: skipped, see below.
6. **Another MCP agent** is turned on for real clients, and its address printed.
7. **Hooks.** Hooks an earlier run left are removed. A mailbox on the lab's mail server. Mail sent by SMTP with STARTTLS reaches the email hook; the lab's server does not check senders, so the event is held, and the person's Send it starts a run on the Hermes mock. A webhook hook: a delivery signed with another secret gets 401; the first three signed ones wait for a click and are dropped; the fourth fires on its own and starts a run.
8. **The phone.** It pairs from the QR link's text, with the check code on both screens. It reaches the device door with pinned mutual TLS, and a stranger's key is refused. It reads the Inbox, answers the planner's question signed with its approval key (an unsigned answer is refused), and the planner picks the answer up through the relay. Unpaired, it is refused.
9. **Push.** The notice for the planner's question, sealed with the phone's notify key, as Apple and Google would get it, posted to the sink. Neither body holds the agent, the question or a choice. The phone opens it; another key cannot. APNs and FCM themselves: skipped, see below.
10. **A Semper bot.** Made through the app's API, with the lab's made-up model and tracker. It gets a message, asks before it closes an issue, closes it once after Approve, and reports. Then it is archived.
11. **Your own bots on this computer**, with the very command the app gives: a script that `semper bot run` reports, a question from `semper bot ask` that is answered in the Inbox and goes back to the script, an app that asks, goes on, gets its answer later and takes a second question back, and a command behind `semper bot listen` that answers a message.
12. **Stop all and History.** A Hermes run that stays working, Stop all's preview, the Stop sent from the terminal, then History with each entry and where it came from: browser, phone, terminal, or not said (a hook).
13. **No secret in any log**: the token, the code, the webhook's secret and the mail password are in neither Semper's log nor any stand-in's.

Run it as often as you like on the same lab, and beside the showcase.

## See everything working

```
make lab-show            # opens the lab's Semper in your browser, signed in
make lab-show NO_OPEN=1  # the same, and prints how to sign in instead
```

One command brings the lab up, or reuses the one that runs, and turns on the platforms people run their agents on (Grok Bot, Hermes, Claude Duet, OpenAI dots, Meta Muse and Rakazo) through stand-ins on this computer (DECISIONS 254). It waits until all of it is set up, prints one line a step, then opens the lab's Semper. Its one-time sign-in link is never printed. To sign in later: `SEMPER_HOME=~/.semper-lab bin/semper open`. The first time it takes a few minutes; then about 15 seconds.

It runs the lab's Semper with `--scenario show`, which only lab mode takes, and starts the pulse, a `semper-lab pulse` process (DECISIONS 250 to 253). Every guard above still holds.

**These connections are on:**

| Platform | Its stand-in | Where it runs |
|---|---|---|
| Grok Bot, official mode | scout and ledger call Semper's door at `http://127.0.0.1:17725/mcp` with a new key | the pulse |
| Hermes | The Hermes mock | inside the lab's Semper |
| Claude Duet | planner, through the lab relay, with its OAuth done and its connection approved | the pulse |
| OpenAI dots | travel, the same way | the pulse |
| Meta Muse | studio, the same way, with Muse's own callback address | the pulse |
| Rakazo | mailroom, the same way, with the callback path from Rakazo's docs | the pulse |

Claude Managed Agents, Claude Code routines, Claude Desktop and Another MCP agent are not in the showcase (DECISIONS 254): `make lab-test` still checks Another MCP agent's door, and `semper serve --provider mock --scenario demo` shows the Claude ones.

**The Inbox stays alive.** Every 45 seconds the pulse makes its agents check in, work, report and ask. An agent asks only when no question of its own is in the Inbox, so there is always one, never a pile. Needs you always holds a Duet ask, a dots ask, a Muse ask, a Grok Bot ask and the mail hook's events.

**Answer one and it comes back.** On its next beat the agent calls `semper_answers`, gets your answer and reports "Used your answer: ..." in its thread. A message you send an agent comes back the same way ("Read your message: ..."). dots picks answers up on its beat too: the showcase sends it no wake event.

**Suggest tasks works.** Click Suggest tasks over the box in planner's, travel's, studio's, scout's or ledger's thread (or type `/suggest`): on its next beat the stand-in answers through `semper_suggest`, and its tasks show under Suggested on its page and in the Inbox. Start one and on the next beat it checks in for that task, then reports it done the beat after (DECISIONS 255). The Hermes mock answers from inside Semper.

**Hooks fire.** About every 3 minutes the pulse sends mail from `news@example.org` to the lab's mail server and a signed delivery to a webhook hook. The mail goes to planner and waits for your Send, because the lab's server checks no sender. Once you send it, planner reports which mail it read on its next beat. The webhook goes to Hermes; its first three deliveries wait for your click.

**A phone is paired.** Settings, Devices shows "Lab phone (software key)": the Go phone from `make lab-test`, connected, reading the Inbox and answering nothing. It pairs saying its approval key is in software, so its row has the Degraded light and "It has no secure hardware for keys, so its approval key is kept in software." (DECISIONS 271); its name says so too. A showcase phone paired before that says "Where it keeps its approval key is unknown."

**The relay's address is ready.** Each connector's address is `https://<id>.relay.localhost/mcp/<slug>`, with Pebble's certificate.

**Stop all works.** The agents that are working at the moment (a stand-in's run, Hermes after a hook) are what Stop all stops. History says where each action came from: browser, phone, terminal, or not said for a hook.

**Stop it:** `make lab-down` stops the pulse and the lab's Semper and removes the lab. `make lab` stops the pulse too, and starts a plain lab. The pulse writes to `~/.semper-lab/pulse.log` and keeps its state in `pulse.json`; its pid is in `pulse.pid`, next to Semper's `semper.pid`.

The pulse acts as the person only to set up: it turns platforms on, reads the one-time OAuth code on the lab's Semper, confirms the phone's check code and makes the hooks. It never answers an ask or an approval and never clicks Send. That is yours.

## Real clients

`make lab-test` turns on Another MCP agent and prints its address, `https://<id>.relay.localhost/mcp/other`.

**Claude Code's CLI.** Node does not trust the lab's roots unless told:

```
export NODE_EXTRA_CA_CERTS=~/.semper-lab/roots.pem
claude mcp add --transport http semper-lab https://<id>.relay.localhost/mcp/other
claude mcp list        # semper-lab: ... ! Needs authentication
```

That much works without a browser: Claude Code reaches the address through the relay, trusts Pebble's certificate and finds the OAuth metadata. Without `NODE_EXTRA_CA_CERTS` it says `UNABLE_TO_GET_ISSUER_CERT_LOCALLY`, as it should. To finish, run `claude`, then `/mcp`, pick semper-lab and Authenticate: the browser opens Semper's sign-in page. In the lab's Semper, open Settings, Connections, Another MCP agent, check that the match word is the same on both, and click Allow. This last part needs a browser and has not been tried in the lab yet. To keep your own Claude Code settings apart, set `CLAUDE_CONFIG_DIR` to a scratch folder first.

**MCP Inspector.** `NODE_EXTRA_CA_CERTS=~/.semper-lab/roots.pem npx @modelcontextprotocol/inspector`, then Streamable HTTP and the same address. Its OAuth flow runs in the browser and waits for the same Allow. It is a package from npm, not part of Semper; the lab does not run it for you, and it has not been tried against the lab yet.

**The lab's own app.** `SEMPER_HOME=~/.semper-lab bin/semper open` signs you in at http://127.0.0.1:17724. The sidebar says it is the lab. Everything `make lab-test` did is there: the planner, the hooks and their events, the phone in Devices (unpaired), History.

## What is still not local, and why

- **Claude Duet, ChatGPT's dots, Meta Muse and Rakazo themselves.** They run on Anthropic's, OpenAI's and Meta's servers, and Rakazo on its maker's or your own, and reach Semper from the internet. The lab plays their side from the protocol: same requests, same order. Only a public relay domain and the real apps can show they agree.
- **Let's Encrypt in production.** Pebble follows the same ACME, with no rate limits and a root nobody else trusts. Real issuance needs a public domain pointed at a real relay.
- **Tailscale Funnel.** It needs a tailnet and a Tailscale sign-in. The relay is the default door; Funnel's commands are covered by Go tests in `internal/official`.
- **APNs and FCM.** Semper has no push sender yet: `internal/push` builds the notice and stops. Sending needs Apple's push key and a Firebase project. The lab stops at the sink.
- **The phone apps and store builds.** The fake phone is `internal/link`, the same code the app binds with gomobile. The Secure Enclave, Face ID, the notification extension and TestFlight or Play builds need a device and the store accounts.
- **Real mail providers.** Gmail, iCloud and Fastmail have their own sign-in rules and sender checks; the lab's server checks no sender, so lab mail is always held as not verified.
- **Every platform's own servers, in the showcase.** Hermes is Semper's own mock, built from what its API says ([HERMES_API.md](HERMES_API.md)). The agents of Grok Bot, Duet, dots, Muse and Rakazo are the pulse, not the real agents: they ask and report what the pulse tells them to, and do no work. Only real accounts show that the real platforms agree with the stand-ins.
- **dots' wake event.** The real dots get an `answers_waiting` event when an answer waits. The showcase's dots picks its answers up on its beat instead: Semper posts that event only to OpenAI's own domains over https (DECISIONS 201), and the lab does not loosen that.
- **Face ID and the Secure Enclave.** The showcase's phone signs with a software key, and says so when it pairs.

## Clean up

`make lab-down` stops the pulse (only a `semper-lab pulse` with the lab's home) and the lab's Semper (only a `semper serve --scenario lab` or `show`), removes the containers and their volumes, deletes the keychain items of `semper@~/.semper-lab`, then removes `~/.semper-lab`. The images stay; remove them with `docker image rm semper-lab-pebble:v2.10.3 semper-lab-relay:dev mailserver/docker-mailserver:17.0.0` if you want the space back.

## When it does not work

- **"docker does not answer"**: start Docker Desktop and wait until it says it runs.
- **Port 443 is taken**: something else on this computer listens on 127.0.0.1:443. Stop it, or run the lab later.
- **ghcr.io refuses pulls**: the lab does not pull from it. Pebble is built from its tagged source (DECISIONS 236).
- **A step fails**: the lab's Semper writes to `~/.semper-lab/semper.log`; the stand-ins' logs are in `docker compose -p semper-lab -f lab/compose.yaml logs` (set `SEMPER_LAB_HOME`, `SEMPER_RELAY_DOMAIN` and `SEMPER_RELAY_ABUSE` first, or use `make lab-test`, which reads them for you).
- **The lab's Semper is not running**: run `make lab` again. It starts fresh.
