# Contributing to Semper

Thank you for helping. Semper is open source under the Apache License 2.0 (`LICENSE`).

## Before you start

- New here? `docs/GOOD_FIRST_ISSUES.md` has places to start, and the README's "Try it with made-up bots" gets Semper running with no account.
- Read `CLAUDE.md` for the rules: safety first (never log a token, never auto-approve), inputs are the source of truth, short and plain copy.
- Read `docs/DESIGN.md` and `docs/ARCHITECTURE.md` for what Semper is and how it works. Decisions already made are in `docs/DECISIONS.md`.
- For anything larger than a fix, open an issue first and say what you want to change.
- Working on a provider? Read "Working with providers" below first, then its guide in `docs/`.

## Making a change

1. Write a test first. Go tests are table tests; web tests use Vitest.
2. Run `make check`. It must pass: formatting, lint, codegen, Go tests with the race detector, and the web typecheck, tests and build.
3. Keep code, tests and docs in the same change.
4. Never commit real transcripts, tokens or personal data. Test fixtures are made up.

## Working with providers

Semper talks to other companies' products. These rules keep that honest. They apply to every provider, and to every contributor and maintainer.

- **Use only what the provider offers for this:** its official API, or a custom connector the person adds in its app. Never call a private API, and never read another app's sign-in. A change that does is not merged.

- **Learn only from Semper's own traffic and from public sources:** published docs, public forums, and open-source clients under their licenses.
- **Never decompile, unpack or study a vendor's app or code.**
- **Never probe a vendor's undocumented behavior on a live account.** Build against the mock (`semper serve --provider mock`) and the provider's documented behavior.
- **Never route around a refusal.** When a vendor refuses Semper, Semper stops that call and says so. Do not try another method, header or route to get the same thing. A change that does is not merged.
- **Honor a vendor's request to stop.** If a vendor asks Semper to stop, the maintainers turn that connection off (`docs/GROKBOT_OFFICIAL.md`, "For the Grok Bot team", says how for Grok Bot).

## Sign off your commits

Every commit needs a `Signed-off-by` line. It says you wrote the change, or have the right to submit it under the project's license (the Developer Certificate of Origin, https://developercertificate.org). Add it with:

```
git commit -s
```

## The name

The code is yours to fork. The name "Semper" and the logo are not: see `TRADEMARKS.md`.
