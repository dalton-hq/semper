# The Semper relay

The Semper relay gives every Semper a public https address, `https://<id>.<domain>`, so Claude Duet, OpenAI dots and other MCP agents can reach the Semper connector on a person's computer with no account, no install and no terminal (DECISIONS 228 to 230, ARCHITECTURE 22).

It forwards encrypted bytes. TLS ends on the person's computer, with a certificate that computer gets from Let's Encrypt itself. The relay reads only the name a connection asks for (its TLS SNI), never what it carries, and holds no Semper's key or certificate. Whoever runs it holds the domain, so they could answer Let's Encrypt's check for a Semper's address, get a certificate and read its traffic: run it as something people trust, and say so. A person who uses their own Tailscale Funnel or their own address has no relay in the path. It keeps no database: a Semper's address exists while its tunnel is open.

Nothing here is deployed by the repository. This folder is the kit.

## What it needs

- **A domain**, for example `relay.example`. Every Semper gets `<id>.<domain>`, and the relay itself answers at `connect.<domain>`.
- **One host** with a public IPv4 address (and IPv6 if you have it), Docker with `docker compose`, and ports **443** and **80** open to the internet. 443 carries everything. 80 is for Let's Encrypt's http-01 check of `connect.<domain>` and a redirect to https.
- **DNS**, both pointing at the host:
  - `*.<domain>` A (and AAAA): every Semper's address.
  - `connect.<domain>` A (and AAAA): the relay's own name. The wildcard covers it, but an explicit record keeps it working if the wildcard changes.
  - Optional: a CAA record `0 issue "letsencrypt.org"` on `<domain>`.
- **An abuse address**, such as `abuse@<domain>`, read by a person. The relay's page and every refusal show it.
- **The Public Suffix List**, before launch. Let's Encrypt issues at most 50 certificates a week for one registered domain, and each Semper gets its own. Without a PSL entry, the 51st new Semper of a week has no certificate until the next week. A PSL request takes weeks: send it early (https://github.com/publicsuffix/list).

## Run it

From this folder:

```
cp .env.example .env    # set SEMPER_RELAY_DOMAIN and SEMPER_RELAY_ABUSE
docker compose up -d --build
docker compose logs -f relay
```

`.env.example` points at Let's Encrypt's staging directory, so a first try costs no real certificate. When `curl -k https://connect.<domain>/v1/health` says `ok`, remove the `SEMPER_RELAY_ACME` line from `.env` and run `docker compose up -d` again.

Check it works:

```
curl https://connect.<domain>/v1/health    # ok
curl https://connect.<domain>/             # what the relay is, and the abuse address
```

Then turn on the Semper connector in a Semper with `[connector] relay_domain = "<domain>"` in its config.toml (not needed for `relay.example`, the default). Its setup sheet shows the address with a light, and Check the door goes out through the relay and back.

## Settings

Each flag has an environment variable. compose.yaml sets the first three from `.env`.

| Variable | Default | What |
| --- | --- | --- |
| `SEMPER_RELAY_DOMAIN` | none | The domain. Required. |
| `SEMPER_RELAY_ABUSE` | none | The abuse address. Required. |
| `SEMPER_RELAY_ACME` | Let's Encrypt | The ACME directory for `connect.<domain>`'s certificate. |
| `SEMPER_RELAY_LISTEN` | `:443` | The public TLS port. |
| `SEMPER_RELAY_HTTP` | `:80` | The plain port. Empty for none. |
| `SEMPER_RELAY_CERTS` | `/var/lib/semper-relay/certs` | `connect.<domain>`'s certificate, in the `certs` volume. |
| `SEMPER_RELAY_DENYLIST` | `/etc/semper-relay/denylist.txt` | The denylist, from `conf/` here. |

## Abuse and the off switch

`conf/denylist.txt` holds the ids the relay refuses, one a line. The relay reads it again within 30 s of a change, cuts a refused Semper off at once, and tells it why with the abuse address. A line with `*` alone refuses every Semper: the relay's remote off switch. No restart is needed either way.

The id is the 20 characters before the domain in an address. To refuse `https://abcdefghijklmnopqrst.relay.example`, add `abcdefghijklmnopqrst`.

## Limits

Built into the relay (internal/relay/server, `Limits`). Each refusal is logged with its reason:

- 4096 public connections in all, 256 from one address, 32 to one Semper, and at most 16 of those 32 from one network address, so nobody can hold them all.
- 64 MiB a minute to and from one Semper, then it slows.
- 2 minutes of silence ends a connection. A TLS hello must arrive within 10 s and fit in 16 KiB.
- 5 new addresses an hour from one network address, and 100 listens in 5 minutes.
- A network address is an IPv4 address or an IPv6 /64, except in the 256 above, which counts each address.
- A listen request must be signed by the Semper's key with the time within 2 minutes and a number used once.

## What it logs, and what it never does

It logs to standard error, as JSON: an address opening and closing (its id and the Semper's network address), and each refusal with its reason. The Docker log keeps 5 files of 20 MB.

It never logs or keeps what a connection carries, a token, a signature, a nonce, or a path. It never ends TLS for a Semper's address, never holds its key, and never keeps a database. When it restarts, every Semper reconnects within seconds to minutes and keeps its address: the address comes from the Semper's own key.

## Keeping it running

The relay's uptime is Dalton's job: when it is down, platforms cannot reach any Semper that uses it (each Semper says so, with a light). A Semper's person can always switch to their own Tailscale Funnel in the setup sheet.

- Update: `git pull`, then `docker compose up -d --build`.
- Restart: `docker compose restart relay`.
- Stop: `docker compose down`. The `certs` volume stays.
