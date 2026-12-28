// Screenshots of whole windows, from the made-up demo (never a real account):
//
//   make build && node tools/launch/shots.mjs [--only inbox,thread] [--out dir]
//
// They go to dist/launch, which git ignores. The README's pictures are readme.mjs's.
//
// It starts `semper serve --provider mock --scenario bots` in a temp home and
// a headless Chrome at 1440 by 900 CSS px and 2x, in the Mac app's look, in a
// time zone where it is morning. The bots are made up: planner, travel
// and studio on Grok Bot, Hermes and mailroom on Hermes Agent,
// triage made in Semper and a backup script. Everything shown is the default. About a minute.
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { sleep } from "./cdp.mjs";
import { ROOT, startDemo } from "./session.mjs";

const args = process.argv.slice(2);
const flag = (name, dflt) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : dflt;
};
const OUT = flag("--out", join(ROOT, "dist/launch"));
const ONLY = flag("--only", "")
  .split(",")
  .filter(Boolean);
mkdirSync(OUT, { recursive: true });

const s = await startDemo({ width: 1440, height: 900 });
const { page } = s;
const want = (name) => ONLY.length === 0 || ONLY.some((o) => name.startsWith(o));
const has = (text, timeout = 60_000) => page.until((t) => document.body.innerText.includes(t), { args: [text], timeout });
const shot = async (name) => {
  await page.move(-50, -50);
  await sleep(500);
  await page.shot(join(OUT, `${name}.png`));
  console.log(`  ${name}.png`);
};
const HELD = "Holding the 08:10, direct until 18:00 today.";

try {
  // The Inbox with questions from two makers' bots, dark and light.
  for (const theme of ["light", "dark"]) {
    await s.prefs({ theme, holdMs: 5000 });
    await s.go("/");
    await has("Which flight should I hold for Lisbon?");
    await has("3 need you");
    if (want("inbox")) await shot(`inbox-bots-${theme}`);
  }

  // An answer waits 5 seconds, with Undo; then travel works with it.
  await page.click({ text: "08:10, direct", exact: true });
  await page.until(() => [...document.querySelectorAll("button")].some((b) => b.innerText.trim() === "Undo"));
  if (want("answer")) await shot("answer-bots-dark");
  await has("You answered 08:10, direct");
  await page.click({ selector: ".sidebar a", text: "travel" });
  await has(HELD);
  await has("You answered 08:10, direct");

  // Its report, sent to Hermes.
  await page.hover({ text: HELD, last: true });
  await page.click({ selector: ".run-send", last: true });
  await has("Pick an agent.");
  await page.type("Hermes");
  await page.key("Enter");
  await has("Opens Hermes's box");
  if (want("send-to")) await shot("send-to-bots-dark");
  await page.click({ selector: "button", text: "Cancel", exact: true });

  // The task it suggests for Hermes, sent with one click (DECISIONS 307).
  await page.click({ selector: ".sidebar a", text: "travel" });
  await has("Block the time for Monday's flight");
  if (want("suggested")) await shot("suggested-bots-dark");
  await page.click({ selector: "button", text: "Send to Hermes", exact: true });
  await has("Sending to Hermes in");
  await page.click({ selector: ".sidebar a", text: "Hermes" });
  await page.until(() => location.pathname.startsWith("/agent/hermes"));
  await has("Blocked Monday from 06:30 to 13:00");
  if (want("handoff")) await shot("handoff-bots-dark");

  // One message to all three.
  await page.click({ selector: ".sidebar a", text: "Lisbon week" });
  await page.until(() => location.pathname.startsWith("/group/"));
  await page.click({ selector: "textarea" });
  await page.type("What is still open for Lisbon?");
  await page.key("Enter");
  for (const t of ["Two meetings on Monday", "The hotel. Three fit", "Two emails about Lisbon have"]) await has(t);
  if (want("group")) await shot("group-bots-dark");

  // What happened overnight, from what Semper saw.
  await page.click({ selector: ".sidebar a", text: "Inbox" });
  await page.until(() => location.pathname === "/");
  await page.click({ selector: "textarea" });
  await page.type("What happened overnight?");
  await page.key("Enter");
  await has("Since you last looked");
  if (want("ask")) await shot("ask-semper-dark");
} catch (err) {
  await page.shot(join(OUT, "failed.png")).catch(() => {});
  throw err;
} finally {
  await s.stop();
}
