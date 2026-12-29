// Writes what an installed Mac app updates from (DECISIONS 406), next to the
// zip of the signed app:
//
//     node scripts/mac-feed.mjs out/Semper-0.1.1-mac-arm64.zip 0.1.1
//
// The zip's .blockmap names its parts, so the next update downloads only the
// parts that changed. latest-mac.yml names the zip and its SHA-512. Both by
// electron-builder's own code, which does this for Windows and Linux.
import { createRequire } from "node:module";
import fs from "node:fs";
import path from "node:path";

const [zip, version] = process.argv.slice(2);
if (!zip || !/^\d+\.\d+\.\d+$/.test(version ?? "")) throw new Error("Name the zip and its version, such as 0.1.1.");
// app-builder-lib is electron-builder's, so it is found from there.
const require = createRequire(createRequire(import.meta.url).resolve("electron-builder"));
const { buildBlockMap } = require("app-builder-lib/out/targets/blockmap/blockmap");

const { size, sha512 } = await buildBlockMap(zip, "gzip", `${zip}.blockmap`);
const name = path.basename(zip);
fs.writeFileSync(
  path.join(path.dirname(zip), "latest-mac.yml"),
  `version: ${version}
files:
  - url: ${name}
    sha512: ${sha512}
    size: ${size}
path: ${name}
sha512: ${sha512}
releaseDate: '${new Date().toISOString()}'
`,
);
console.log(`Wrote ${name}.blockmap and latest-mac.yml.`);
