# Third-party notices

Semper is under the Apache License 2.0 (`LICENSE`). These files in the repository come from others, under their own licenses.

Semper names the tools it works with in plain text; a provider without a logo here is Semper's own monogram tile and a link Semper's own glyph by kind (DECISIONS 173). In the app, a link to one of nine services starts with that service's logo, Hermes Agent's tile is its own icon, Grok Bot's tile is Grok's logomark from SpaceXSI's kit, and the tiles of the Claude platforms and of OpenAI dots are their makers' marks, which also stand beside the name of each agent on them: the marks in the table below (DECISIONS 185, 187, 188, 401, 404). GitHub's, Linear's and SpaceXSI's stand on their owners' published rules. The others name a link's host or an agent's platform as apps commonly do: those owners have not approved it, and Semper takes one out when its owner asks. Each is its owner's own file where a download worked, else a file from a free icon set, shown as an image in its own colors and never recolored. An icon set's license covers its drawing, not the trademark. The site shows none. The README's pictures are of the app, so the logos are in them as the app shows them. Every file, its source, its SHA-256 and its license are in this table and in `testdata/logos/permitted.json`, which the tests check each file against. The mark of the agents made in Semper and the terminal of your own scripts are Semper's own drawings (DECISIONS 404).

| What | Where | License |
| --- | --- | --- |
| The color scales from Radix Colors 3.0.0 (slate, indigo, teal, green, amber, pink, red), from which Semper's palette is derived (DECISIONS 176) | `web/src/theme/tokens.css` and its copies: `site/styles.css`, `site/index.html`, the desktop window's first frame, the share images (`assets/social-preview.png`, `site/assets/og.png`) | MIT, below |
| The Claude icon, as the tile of Claude's own platforms in the app | `web/src/assets/marks/gilbarbara/claude-icon.svg` (SHA-256 `9821277268934ad3e1565cc651adb849ffc51b6cd88b3dbdac7097652bef5677`). From https://raw.githubusercontent.com/gilbarbara/logos/main/logos/claude-icon.svg (CC0). Byte for byte the set's own file (Git blob 88968da6). | CC0 1.0 for the file; the mark is Anthropic's trademark, not licensed: shown as common use, not approved by its owner (DECISIONS 401). Anthropic's guidelines (https://www.anthropic.com/legal/trademark-guidelines) ask for its approval first |
| OpenAI's mark for light surfaces, as OpenAI dots' tile in the app | `web/src/assets/marks/svgl/openai-light.svg` (SHA-256 `efe3811d52a8528bbe0cbba6d1c4ce68b958d534b992e72c8b1e4c801bdd7372`). From https://svgl.app/library/openai.svg (MIT). The same drawing as the set's file (Git blob 708500e6), with only the empty border around it cut in the first tag, so it fills its box like every other mark. OpenAI asks users to retain clear space. | MIT for the file, below; the mark is OpenAI's trademark, not licensed: shown as common use, not approved by its owner (DECISIONS 401). OpenAI's brand page (https://openai.com/brand/) asks for its permission for plugins, and for clear space around the mark |
| OpenAI's mark for dark surfaces, as OpenAI dots' tile in the app | `web/src/assets/marks/svgl/openai-dark.svg` (SHA-256 `e71f61eef30f084a83429c67ad166c42f1a72736edd21dda332a04a760b32a39`). From https://svgl.app/library/openai_dark.svg (MIT). The same drawing as the set's file (Git blob ee3a3fd9), with only the empty border around it cut in the first tag, so it fills its box like every other mark. OpenAI asks users to retain clear space. | MIT for the file, below; the mark is OpenAI's trademark, not licensed: shown as common use, not approved by its owner (DECISIONS 401). OpenAI's brand page (https://openai.com/brand/) asks for its permission for plugins, and for clear space around the mark |
| The GitHub Invertocat, GitHub's logo, on links to GitHub in the app | `web/src/assets/marks/github/GitHub_Invertocat_Black.svg` (SHA-256 `693d7abe6f899646cc2e96856723b45e95f71885a54910b2749f6decdf7e1ee1`) and `GitHub_Invertocat_White.svg` (SHA-256 `ccd84c89b1056345608fc3489357f8acc7397e49a3cdc2d418b6c8016911d47b`), from `GitHub Logos/SVG/` in https://brand.github.com/GitHub_Logos.zip (the kit's SHA-256 on 2026-11-17: `e2a67d6cc51d990a52c46c1cf6bcab688db4830982174bca50e0be7a5c2f3194`) | GitHub's trademark, not licensed: used under GitHub's logo rules (https://brand.github.com/foundations/logo; read 2026-11-17) to link to GitHub; unchanged; less prominent than Semper's own marks |
| The Linear logomark, on links to Linear in the app | `web/src/assets/marks/linear/logo-dark.svg` (SHA-256 `e683e95a5eb9b360ae06360c0350fd1b5fcf3d2222ef9de8e71fa0bc413dccc3`) and `logo-light.svg` (SHA-256 `32f9883452188b39787f8242c7bfce723ded255f35f13254e727871d3dae2fd1`), from https://static.linear.app/design-assets/Linear-Brand-Assets.zip?v=3 (the kit's SHA-256 on 2026-11-17: `94e12fb9c93933e85e2e81cfeb535636ae535a82303fe9ee355e93cd35cc920a`) | Linear's trademark, not licensed: used under Linear's brand guidelines (https://linear.app/brand; read 2026-11-17); unchanged; no implied relationship; not combined with other graphics |
| LinkedIn's [in] logo, in its blue, on links to LinkedIn in the app | `web/src/assets/marks/linkedin/LI-In-Bug.png` (SHA-256 `3c0149f26168b5fe0f43e68664abe40341a6443b3cd435d18a73e12f64f8b600`), from `in-logo/` in https://content.linkedin.com/content/dam/me/business/en-us/amp/xbu/linkedin-revised-brand-guidelines/logos/in-logo.zip (the kit's SHA-256 on 2026-11-17: `32c4b7bbf902c1d957881e2eca16bc765891dc86da8ce4d416a849f161222a87`), unchanged | LinkedIn's trademark, not licensed: shown as apps commonly mark a link's host, without its owner's approval (DECISIONS 187, 188). LinkedIn's rules (https://brand.linkedin.com/in-logo, read 2026-11-17) do not list this use |
| The Gmail, Google Docs and Google Drive icons, in their colors, on links to those services in the app | `web/src/assets/marks/google/gmail_2020q4/192px.svg` (SHA-256 `4a255e631f5e08a0426ec385148d216eb5fe42c82ffa8097b7e44622c6862a6e`) from https://www.gstatic.com/images/branding/productlogos/gmail_2020q4/v11/192px.svg, `google/docs_2020q4/192px.svg` (SHA-256 `e6e2ab85a4dfda5833e49f806a6c5df9d3c6c4ca5769424a8ae58e800f0116e3`) from https://www.gstatic.com/images/branding/productlogos/docs_2020q4/v12/192px.svg and `google/drive_2020q4/192px.svg` (SHA-256 `2897441606067de8560ef21fc1357ce314331f5ac233760b22e3de224cc0bb09`) from https://www.gstatic.com/images/branding/productlogos/drive_2020q4/v10/192px.svg, Google's own files as its pages load them, fetched 2026-11-17, unchanged | Google's trademarks, not licensed: shown as apps commonly mark a link's host, without its owner's approval (DECISIONS 187, 188). Google gives product icons to partners only with approval |
| The Notion mark, black and white, on links to Notion in the app | `web/src/assets/marks/gilbarbara/notion-icon.svg` (SHA-256 `cc6ff11b366b2b24e29d2eb5cdfd2d916fb3c034da6f3626614a893f234338fb`), from `logos/notion-icon.svg` in https://github.com/gilbarbara/logos at commit `b9edc65f8946027cb5e2fe6c772e914cf3649fba` (2026-11-11), fetched 2026-11-17, unchanged | CC0 1.0 for the file; the mark is Notion's trademark, not licensed: shown as apps commonly mark a link's host, without its owner's approval (DECISIONS 187, 188). No Notion kit was found, and its guidelines say not to use the standalone logo |
| The X logo, black on light surfaces and white on dark, on links to X in the app | `web/src/assets/marks/wikimedia/X_logo_2023.svg` (SHA-256 `9e52b6f6b71be2e3bda34c68d49e0aaf0c35436dad1aa367bba74bfb7c29eace`) from https://commons.wikimedia.org/wiki/File:X_logo_2023.svg and `X_logo_2023_(white).svg` (SHA-256 `f09b59f320840f8e74fc7df2f76bfb834250c2fb4f6de9c21a82842d827cf627`) from https://commons.wikimedia.org/wiki/File:X_logo_2023_(white).svg, fetched 2026-11-17, unchanged | Public domain on Wikimedia Commons (too simple for copyright); the mark is X's trademark, not licensed: shown as apps commonly mark a link's host, without its owner's approval (DECISIONS 187, 188). X's brand toolkit refuses scripted reads, and X authorizes only the uses it names |
| Slack's mark, in its four colors, on links to Slack in the app | `web/src/assets/marks/gilbarbara/slack-icon.svg` (SHA-256 `cf3c36c4ec98189ac7195410f0b93839b33527a71d023b69960d95129a4532a2`), from `logos/slack-icon.svg` in https://github.com/gilbarbara/logos at commit `b9edc65f8946027cb5e2fe6c772e914cf3649fba`, fetched 2026-11-17, unchanged | CC0 1.0 for the file; the mark is Slack's trademark, not licensed: shown as apps commonly mark a link's host, without its owner's approval (DECISIONS 187, 188). Slack's own files sit behind its asset portal, Simple Icons took Slack's mark out at Slack's request, and Slack's brand terms (https://slack.com/terms-of-service/slack-brand, read 2026-11-17) ask for a license |
| The Hermes Agent icon, as Hermes Agent's tile in the app | `web/src/assets/marks/hermes-agent/icon-master.svg` (SHA-256 `6c4968c1a46f104559684826ed8061fad6052711ff0af9c6b36a6ce674536684`), from `assets/icon-master.svg` in https://github.com/NousResearch/hermes-agent, read 2026-11-17 | MIT for the drawing, below. The name and the mark are Nous Research's: it publishes no logo rules, and has not approved this use (DECISIONS 187) |
| Grok's logomark, as Grok Bot's tile in the app | `web/src/assets/marks/grok/on-light/Grok_Logomark_Dark.svg` (SHA-256 `a127a7cd42b0450f7d3827a331b0730aab49fd99c3fe920d172475b9ffc83992`) and `grok/on-dark/Grok_Logomark_Light.svg` (SHA-256 `b20648e2f111d7fbc91f58b22d1e76e9885b68a163cb5a1010f7f11bf5840491`), from https://data.x.ai/logos/SpaceXAI_Grok_Assets.zip (the kit's SHA-256 on 2026-11-17: `db9129acd4efc4c2202d25afe31b70281a79f8507f75520ab5e6b3356895a7e9`), unchanged | SpaceXSI's trademark, not licensed: used under SpaceXSI's brand guidelines (https://x.ai/legal/brand-guidelines; read 2026-11-17) to name Grok Bot; black on light surfaces and white on dark; DECISIONS 188 |

## In the release builds

The code from others that ships in Semper is listed in [`internal/licenses/THIRD_PARTY_LICENSES.txt`](internal/licenses/THIRD_PARTY_LICENSES.txt), with the full text of each license and notice: the Go modules linked into the `semper` program and the Go standard library, the npm packages in the web app inside it, and Electron in the desktop apps. This file, as it is, is the first part of it.

`make notices` writes it from the Go modules and the installed npm packages (`tools/release/notices.py`, DECISIONS 161). `make check` and `make release` stop when it is stale, and when a dependency has no license text or a copyleft or unknown license.

Where it ships:

| Build | Where |
| --- | --- |
| The `semper` archives (`make release`) | `THIRD_PARTY_LICENSES.txt`, next to `semper`, with `LICENSE` and `NOTICE` |
| The Mac app | `Semper.app/Contents/Resources/`, with `LICENSE`, `NOTICE`, Electron's `LICENSE.electron.txt` and Chromium's `LICENSES.chromium.html` |
| The Windows and Linux apps | The app's folder, next to the executable, with the same four files |
| Every `semper` program | Built in, at `http://127.0.0.1:7724/licenses.txt`: Settings, Version, **Open-source licenses** |

Chromium and Node.js come inside Electron. Their notices are Electron's `LICENSES.chromium.html`, which the apps carry as Electron ships it.

## Radix Colors

From `@radix-ui/colors` 3.0.0 (https://github.com/radix-ui/colors). Semper copies none of its code, only color values, mixed by the rules in `web/src/theme/tokens.test.ts`.

```
MIT License

Copyright (c) 2021 Radix

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## Hermes Agent

The icon in `web/src/assets/marks/hermes-agent/` is from https://github.com/NousResearch/hermes-agent, unchanged.

```
MIT License

Copyright (c) 2025 Nous Research

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## SVGL

From https://github.com/pheralb/svgl/blob/main/LICENSE.

```
MIT License

Copyright (c) 2022 Pablo Hdez

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
