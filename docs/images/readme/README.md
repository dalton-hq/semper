# The README's pictures

Every piece of the app here comes from the made-up demo, never a real account: `semper serve --provider mock --scenario bots`. The bots, messages and people are invented. A maker's name or logo in a picture says which kind of bot the demo plays, as the app shows it (DECISIONS 404). No maker's product was connected, and no maker took part.

`tools/launch/readme.mjs` takes them in a headless Chrome and draws them on plain colors, one to a picture. All of them, in about a minute:

```sh
make build && make readme-pictures
```

One of them: `node tools/launch/readme.mjs --only group`. A trial that leaves these alone: `--out <folder>`.

| File | What it shows |
|---|---|
| `cover.png` | The Inbox with three bots that need you, and the bots' list beside it. |
| `answer.gif` | A bot asks, you answer, with a few seconds to undo, and it gets on with it. 10 seconds, looping. |
| `overnight.png` | Ask Semper what happened overnight. |
| `handover.png` | A task passed from travel, on Grok Bot, to Hermes, and what Hermes did with it. |
| `group.png` | One question to three bots, with each one's answer. |
| `make.png` | The form for a bot of your own. |
