# CLAUDE.md: working on Semper

Semper is an open-source, local-first control plane for your bots, whoever makes them. It supports Hermes Agent and Grok Bot now; Claude Duet, OpenAI dots and Meta Muse come soon (DECISIONS 405). One Go binary (`semper`) runs a daemon on 127.0.0.1 and serves a React app.

## Read first, in this order

1. `docs/DESIGN.md`: what we build and why, the nouns, screens, visual language.
2. `docs/ARCHITECTURE.md`: how it works, package by package.
3. `docs/DECISIONS.md`: choices already made. Code comments cite its rows by number. Do not reopen one without a reason written there.
4. The guide for the platform you touch: `docs/CONNECTOR.md`, `docs/GROKBOT_OFFICIAL.md`, `docs/HERMES_API.md` or `docs/CLAUDE_API.md`.
5. `CONTRIBUTING.md`: tests first, sign off, and how we work with providers.

Contracts that come first: `proto/semper/v1/semper.proto` (API), `internal/store/migrations/0001_init.sql` (schema). Change them first, then the code.

## Commands

```
make check     # fmt, lint, proto, test, web typecheck and build: must be green before a commit
make test      # go test -race ./...
make proto     # buf lint && buf generate
make dev       # daemon --dev with Vite on 5173
make build     # binary with the web app embedded
bin/semper serve --provider mock --scenario demo   # work on the UI without a real account
```

Run Go through make: it uses exactly the Go in `go.mod`, fetched into the module cache when the installed one differs (DECISIONS 072).

## Rules

**Safety (never break these):**
- Never log, print, or store a token, cookie, or decrypted credential. Use `secrets.Redact`. Add a test when you touch auth.
- Credentials only go to allowlisted hosts. Never follow redirects with credentials.
- Never call a provider's private API, and never read another app's sign-in. Use the official API, or a connector the person adds.
- Never report a person as present or active on a platform.
- Never resolve an approval without an explicit user command. No auto-approve, ever.
- Never call a real provider from tests. Never send a prompt to a real agent from a test or a script. Respect the dev send guardrail (DECISIONS 016).
- Before you run anything against somebody's live account, ask them first.
- Never commit a real transcript, message, name, address or account id. Fixtures are made up.
- Learn about a provider only from Semper's own traffic and from public sources. Never decompile, unpack or study a vendor's app or code, never probe a vendor's undocumented behavior on a live account, never route around a refusal, and honor a vendor's request to stop (CONTRIBUTING, "Working with providers"; DECISIONS 172).

**Design:**
- Inputs are the source of truth. The reducer is pure: no clock, no randomness, no I/O. Ids are deterministic.
- One writer goroutine. Adapters never write to the store.
- Unknown provider data is kept raw and shown as "other", never dropped, never a crash.
- Degrade honestly: show "degraded" or "inferred" instead of guessing silently.

**Code:**
- Go: standard layout from ARCHITECTURE 2, `log/slog`, wrapped errors with context, `context.Context` first, no panics outside `main`, table tests, golden files under `testdata/golden` with `-update`.
- Web: TypeScript strict, generated client only (no hand-written fetch to the API), tokens from `web/src/theme/tokens.css`, no new colors, a highlight color only for "needs you" (once DESIGN defines it), every state drawn as a light (DESIGN 8.2), no all-caps labels, no monospace outside code. States are lights, never icons; tool icons (providers, services, link hosts) are welcome where they make a tool easy to spot (DECISIONS 040).
- No new dependency without a line in DECISIONS.
- Match the app as it is and `docs/DESIGN.md`: same spacing, same words, same lights.

**Writing (UI copy, docs, commits):**
- Short sentences, plain words, no filler. No em dashes: use a hyphen or a colon.
- Say what happened and what to do next.

## Definition of done

Code + tests + docs in the same change, `make check` green, and a DECISIONS row if you chose differently from one. When something needs a person (an account, a key, a choice), stop and say exactly what you need.
