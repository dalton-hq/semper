# tools/brand

Draws Semper's logo, which is its name, and every icon from the logo's S (`mark.py`, DESIGN 8.1, DECISIONS 399 and 400).

```
make brand
```

It runs `python3 tools/brand/draw.py`, standard library only. Everything is drawn from the numbers in `mark.py`: `NORMAL` and `BOLD` for the S, `LETTERS` for the letters after it. There is no font to fetch.

The PNGs are rendered from the SVGs by macOS's `sips`, and the `.icns` is made by `iconutil`, so it runs on a Mac.

What it writes:

| File | What |
| --- | --- |
| `assets/brand/semper-wordmark.svg`, `-white.svg` | The name, black and white. The S is 100 px tall, with 8 px around the letters |
| `assets/brand/semper-wordmark@4x.png` | The black name at 4x, on nothing |
| `assets/brand/semper-app-icon-1024.png` | The mark in white on indigo, on the macOS icon grid |
| `apps/desktop/build/semper.icns` | The same at every size macOS asks for, heavier and a little larger at 16 and 32 px |
| `assets/brand/semper-bot.svg` | The mark of the bots made in Semper, beside their names in the app: the app icon's colors with a heavy S that fills the square, drawn for 16 to 20 px (DECISIONS 404) |
| `assets/brand/favicon.svg` | The mark in white on black, not on indigo: the needs-you dot on it is indigo. A `prefers-color-scheme` style inside it turns it to the app's light gray square with a dark mark on dark browser chrome (DECISIONS 115). Its square has the class `tile`: the web app rings its needs-you dot with it (`web/src/lib/tabBadge.ts`), so keep the name |
| `assets/brand/favicon-32.png`, `favicon-16.png` | The same drawing in white on black only: a PNG cannot follow the chrome |
| `assets/brand/apple-touch-icon.png` | The app icon's colors to the edges, at 180 px: the phone rounds it |
| `apps/desktop/assets/trayTemplate.png`, `@2x` | The menu bar's template image: the mark in black, which macOS tints |
| `apps/mobile/android/app/src/main/res/` | Android's launcher icons (the mark on indigo, as a square, a circle and an adaptive icon) and the picture that shows while the app opens, in every density |
| `site/assets/` | Copies of the wordmark, the favicon (SVG and 32 px PNG) and the touch icon, so the site and `assets/brand` stay the same |

The web app links `favicon.svg`, `favicon-32.png` and `apple-touch-icon.png` from `assets/brand` (`web/index.html`); `vite build` copies them into the app.

Look at each one before you commit it: render the favicon at 16, 32 and 180 px on a light and a dark background (sips can do it from the SVGs) and read the images. The wordmark's view box is printed at the end: the app (`web/src/components/Wordmark.tsx`) and the site size it by that ratio.

## The share images and the README's pictures

```
python3 tools/brand/social_preview.py            # site/assets/og.png, the site's share card
make build && make readme-pictures               # docs/images/readme/ and assets/social-preview.png
```

- `site/assets/og.png`, 1200 by 630 (`og:image`): the white logo, the headline ending in the needs-you light, "Open source. Local first." and the six lights. Colors come from `web/src/theme/tokens.css` (the dark theme and the default accent), the logo from `site/assets`. Standard library only.
- `docs/images/readme/`, the README's pictures, and `assets/social-preview.png`, 1280 by 640, which GitHub shows for a link to the repository. `tools/launch/readme.mjs` draws them: each picture is one plain color with a piece of the app on it, taken from the made-up demo and close enough to read. The cover and the share picture are on the icon's indigo. The bots have their makers' logos, as in the app (DECISIONS 404). More in [docs/images/readme/README.md](../../docs/images/readme/README.md).

The type is the system's, so draw them on a Mac. Both use headless Chrome or Chromium (`CHROME` names another). `make brand-test` checks each page, size and weight. Draw them again when the tokens, the logo or the screens in them change, and look at them before you commit them.

GitHub takes its image only by hand: Settings, General, Social preview, Edit, Upload an image.
