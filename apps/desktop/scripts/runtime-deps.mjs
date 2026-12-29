// Copies the desktop app's runtime dependencies, and theirs, into a folder:
//
//     node scripts/runtime-deps.mjs <Semper.app>/Contents/Resources/app/node_modules
//
// For the Mac app, which scripts/package-mac.sh puts together itself.
// electron-builder does the same for Windows and Linux. pnpm keeps packages
// behind links, and the app needs plain folders. One version of each: two
// would need nested folders, so it stops and says so.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const out = process.argv[2];
if (!out) throw new Error("Name the folder to copy to.");

/** Where Node finds a package from a folder: its node_modules, or one above. */
function find(name, from) {
  for (let d = from; ; d = path.dirname(d)) {
    const p = path.join(d, "node_modules", name);
    if (path.basename(d) !== "node_modules" && fs.existsSync(path.join(p, "package.json"))) return fs.realpathSync(p);
    if (d === path.dirname(d)) throw new Error(`${name} is not installed: run pnpm install in apps/desktop.`);
  }
}

const read = (dir) => JSON.parse(fs.readFileSync(path.join(dir, "package.json"), "utf8"));
const copied = new Map();
const queue = Object.keys(read(here).dependencies ?? {}).map((name) => [name, here]);
for (let next; (next = queue.shift()); ) {
  const [name, from] = next;
  const dir = find(name, from);
  const pkg = read(dir);
  const had = copied.get(name);
  if (had === pkg.version) continue;
  if (had) throw new Error(`Two versions of ${name} (${had} and ${pkg.version}): teach scripts/runtime-deps.mjs to nest them.`);
  copied.set(name, pkg.version);
  fs.cpSync(dir, path.join(out, name), {
    recursive: true,
    filter: (f) => !path.relative(dir, f).split(path.sep).includes("node_modules") && !/\.(map|d\.ts)$/.test(f),
  });
  queue.push(...Object.keys(pkg.dependencies ?? {}).map((d) => [d, dir]));
}
console.log(`Copied ${copied.size} runtime packages.`);
