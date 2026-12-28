// The launch clip, recorded from the made-up demo in a headless Chrome, and a looping GIF of a question
// answered and taken back. Grok Bot, Hermes and a bot made in Semper,
// every bot made up, and the film says so the whole time:
//
//   make build && node tools/launch/clip.mjs [--out dir]
//
// 1280 by 864, no audio: the app at 1280 by 800 and a strip under it for the
// captions. Frames come from Chrome's
// screencast (Page.startScreencast) with their times; waits that show nothing
// are cut; ffmpeg (on PATH) stitches them at 30 fps. Writes demo.mp4 and
// answer-undo.gif in --out (default dist/launch, which git ignores); the frames stay in a
// temp folder until it ends. --stills dir also writes a picture of each beat.
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { sleep } from "./cdp.mjs";
import { ROOT, STRIP, startDemo } from "./session.mjs";

const args = process.argv.slice(2);
const flag = (name, dflt) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : dflt;
};
const OUT = flag("--out", join(ROOT, "dist/launch"));
const STILLS = flag("--stills", "");
for (const dir of [OUT, STILLS]) if (dir) mkdirSync(dir, { recursive: true });
const W = 1280;
const H = 800 + STRIP;
const FPS = 30;
/** How much faster than the take the film plays. */
const SPEED = 1.3;

const frames = mkdtempSync("/tmp/semper-clip-");
const s = await startDemo({ width: W, height: H, scale: 1, film: true });
const { page } = s;

/**
 * The recording: screencast frames with the wall time each arrived, and
 * marks where a cut starts (pause) and ends (resume). Time spent paused is
 * not in the film.
 */
const rec = {
  list: [],
  marks: [],
  paused: false,
  n: 0,
  async start() {
    page.conn.on((msg) => {
      if (msg.sessionId !== page.sessionId || msg.method !== "Page.screencastFrame") return;
      const { data, sessionId, metadata } = msg.params;
      page.send("Page.screencastFrameAck", { sessionId }).catch(() => {});
      // When Chrome drew it, not when it arrived: under load frames come late.
      const t = metadata?.timestamp ?? Date.now() / 1000;
      if (this.paused || this.cuts.some(([a, b]) => t >= a && t < b)) return;
      this.add(data, t);
    });
    await page.send("Page.startScreencast", { format: "jpeg", quality: 92, maxWidth: W, maxHeight: H, everyNthFrame: 1 });
    await this.still();
  },
  add(data, t = Date.now() / 1000) {
    const file = join(frames, `f${String(this.n++).padStart(6, "0")}.jpg`);
    writeFileSync(file, Buffer.from(data, "base64"));
    // Keep the list in time order: a late frame goes before later marks.
    let i = this.list.length;
    while (i > 0 && this.list[i - 1].t > t) i--;
    this.list.splice(i, 0, { file, t });
  },
  /** One frame of what is on screen now: a screencast sends frames only on change. */
  async still() {
    const { data } = await page.send("Page.captureScreenshot", { format: "jpeg", quality: 92 });
    this.add(data);
  },
  cuts: [],
  pause() {
    this.cutAt = Date.now() / 1000;
    this.list.push({ cut: true, t: this.cutAt });
    this.paused = true;
  },
  async resume() {
    this.cuts.push([this.cutAt, Date.now() / 1000]);
    this.paused = false;
    await this.still();
  },
  mark(name) {
    this.marks.push({ name, t: Date.now() / 1000 });
  },
  async stop() {
    await page.send("Page.stopScreencast");
    this.list.push({ end: true, t: Date.now() / 1000 });
  },
  /** The film's frames with durations, and each mark's time in the film. */
  cutList() {
    const out = [];
    let film = 0;
    const at = new Map();
    for (let i = 0; i < this.list.length; i++) {
      const e = this.list[i];
      if (!e.file) continue;
      const next = this.list[i + 1];
      const d = Math.max(1 / FPS, next.t - e.t);
      for (const m of this.marks) if (!at.has(m.name) && m.t >= e.t && m.t < next.t) at.set(m.name, film + Math.max(0, m.t - e.t));
      out.push({ file: e.file, d });
      film += d;
    }
    return { out, at, length: film };
  },
};

const caption = (text) => page.eval((t) => window.__caption?.(t), text);
const hold = (ms) => sleep(ms);
/** A wait the film does not show. */
async function cut(fn) {
  rec.pause();
  await fn();
  await rec.resume();
}
const glide = (target, opts = {}) => page.click(target, { steps: 22, pause: 220, ...opts });

const FLIGHT = "08:10, direct";
const HELD = "Holding the 08:10, direct until 18:00 today.";
const has = (text, timeout = 30_000) => page.until((t) => document.body.innerText.includes(t), { args: [text], timeout });
const undoShown = () => [...document.querySelectorAll("button")].some((b) => b.innerText.trim() === "Undo");
let stills = 0;
const still = async (name) => {
  if (!STILLS) return;
  await page.shot(join(STILLS, `${String(++stills).padStart(2, "0")}-${name}.png`));
};

try {
  await s.prefs({ theme: "dark", holdMs: 5000 });
  await s.go("/");
  await has("Which flight should I hold for Lisbon?");
  await has("3 need you");
  await page.move(1010, 560);
  // Let the page's first loads settle: nothing should move but what you do.
  await sleep(1500);

  // The GIF is cut to travel's card, wherever it sits.
  const card = await page.eval((q) => {
    const el = [...document.querySelectorAll(".view-scroll li, .view-scroll article, .view-scroll section")].find((e) => e.innerText.includes(q) && e.getBoundingClientRect().height < 300);
    const r = el?.getBoundingClientRect();
    return r ? { x: r.left, y: r.top, w: r.width, h: r.height } : null;
  }, FLIGHT);

  await rec.start();
  // 1. One Inbox.
  await caption("Grok Bot, Hermes and your own, in one Inbox. What needs you is on top.");
  await hold(4300);
  await still("inbox");

  // 2. An answer, with Undo.
  await caption("Answer in one click. You have 5 seconds to take it back.");
  await hold(400);
  rec.mark("gif-start");
  await glide({ text: FLIGHT, exact: true });
  await page.until(undoShown);
  await hold(1100);
  await still("undo");
  await glide({ selector: "button", text: "Undo", exact: true });
  await page.until(() => ![...document.querySelectorAll("button")].some((b) => b.innerText.trim() === "Undo"));
  await hold(600);
  // Back where it started, so the GIF loops.
  await page.move(1010, 560, 18);
  await hold(400);
  rec.mark("gif-end");
  await glide({ text: FLIGHT, exact: true });
  await hold(1200);
  await cut(() => page.until(() => document.body.innerText.includes("You answered 08:10, direct"), { timeout: 20_000 }));
  await hold(1800);

  // 3. The bot picks it up and works with it.
  await caption("The bot picks up your answer, does the work and reports back.");
  await glide({ selector: ".sidebar a", text: "travel" });
  await page.until(() => location.pathname.startsWith("/agent/grokbot-official"));
  await hold(700);
  await cut(() => has(HELD, 40_000));
  await hold(3000);
  await still("reported");

  // 4. It suggests work for another maker's bot.
  await caption("It suggests work for another maker's bot. Nothing goes until you send it.");
  await glide({ selector: ".sidebar a", text: "travel" });
  await has("Block the time for Monday's flight");
  await hold(2600);
  await still("suggested");
  await glide({ selector: "button", text: "Send to Hermes", exact: true });
  await has("Sending to Hermes in");
  await hold(1600);
  await still("sending");
  await caption("From Grok Bot to Hermes, in one click.");
  await glide({ selector: ".sidebar a", text: "Hermes" });
  await page.until(() => location.pathname.startsWith("/agent/hermes"));
  await hold(700);
  await cut(() => has("Blocked Monday from 06:30 to 13:00", 60_000));
  await hold(3600);
  await still("hermes-did-it");

  // 5. All of them at once.
  await caption("Or message all of them at once. Each answers in its own words.");
  await glide({ selector: ".sidebar a", text: "Lisbon week" });
  await page.until(() => location.pathname.startsWith("/group/"));
  await hold(500);
  await glide({ selector: "textarea" });
  await page.type("What is still open for Lisbon?", 38);
  await hold(500);
  await page.key("Enter");
  await hold(1500);
  await cut(async () => {
    await has("Two meetings on Monday", 60_000);
    await has("The hotel. Three fit", 60_000);
    await has("Two emails about Lisbon have", 60_000);
  });
  await hold(4200);
  await still("group");

  // 6. Ask Semper.
  await caption("Ask what happened overnight. Semper answers from what it saw. No bot is woken.");
  await glide({ selector: ".sidebar a", text: "Inbox" });
  await page.until(() => location.pathname === "/");
  await glide({ selector: "textarea" });
  await page.type("What happened overnight?", 42);
  await hold(300);
  await page.key("Enter");
  await has("Since you last looked", 15_000);
  await hold(4300);
  await still("overnight");

  // 7. The repo and a star.
  await caption("");
  await page.move(-40, -40);
  await page.eval(() =>
    window.__endCard({ say: ["Every bot you run, in one place.", "Open source. Runs on your computer."], repo: "github.com/dalton-hq/semper" }),
  );
  await hold(4500);
  await still("end");
  await rec.stop();

  // Stitch.
  const { out, at, length } = rec.cutList();
  const list = join(frames, "list.txt");
  writeFileSync(list, out.map((f) => `file '${f.file}'\nduration ${f.d.toFixed(4)}`).join("\n") + `\nfile '${out[out.length - 1].file}'\n`);
  const mp4 = join(frames, "take.mp4");
  const ff = (...a) => execFileSync("ffmpeg", ["-hide_banner", "-loglevel", "error", "-y", ...a], { stdio: "inherit" });
  ff("-f", "concat", "-safe", "0", "-i", list, "-vf", `fps=${FPS},format=yuv420p`, "-c:v", "libx264", "-preset", "slow", "-crf", "18", "-movflags", "+faststart", mp4);
  // Each pointer step is a round trip to Chrome, so the take runs slow.
  const film = join(OUT, "demo.mp4");
  ff("-i", mp4, "-vf", `setpts=PTS/${SPEED},fps=${FPS}`, "-c:v", "libx264", "-preset", "slow", "-crf", "20", "-pix_fmt", "yuv420p", "-movflags", "+faststart", film);
  console.log(`  ${film}: ${(length / SPEED).toFixed(1)} s, ${(statSync(film).size / 1e6).toFixed(1)} MB`);

  // The GIF: the choice answered and taken back, cropped to the Inbox column.
  const from = at.get("gif-start");
  const to = at.get("gif-end");
  if (from !== undefined && to !== undefined) {
    const gif = join(OUT, "answer-undo.gif");
    // Each pointer step is a round trip to Chrome, so the take runs slow:
    // play it faster, to about 7.5 s.
    const speed = Math.max(1, (to - from) / 7.5);
    // travel's card with a little room around it, on even numbers for the encoder.
    const even = (n) => 2 * Math.round(n / 2);
    const box = card
      ? { w: even(Math.min(W, card.w + 24)), h: even(Math.min(H, card.h + 24)), x: even(Math.max(0, card.x - 12)), y: even(Math.max(0, card.y - 12)) }
      : { w: 760, h: 300, x: 398, y: 196 };
    const crop = `crop=${box.w}:${box.h}:${box.x}:${box.y},setpts=PTS/${speed.toFixed(3)}`;
    const palette = join(frames, "palette.png");
    ff("-ss", from.toFixed(2), "-t", (to - from).toFixed(2), "-i", mp4, "-vf", `${crop},fps=15,palettegen=stats_mode=diff`, palette);
    ff("-ss", from.toFixed(2), "-t", (to - from).toFixed(2), "-i", mp4, "-i", palette, "-lavfi", `${crop},fps=15[x];[x][1:v]paletteuse=dither=bayer:bayer_scale=4`, "-loop", "0", gif);
    console.log(`  ${gif}: ${((to - from) / speed).toFixed(1)} s at ${speed.toFixed(2)}x, ${(statSync(gif).size / 1e6).toFixed(1)} MB`);
  }
} catch (err) {
  await page.shot(join(OUT, "failed.png")).catch(() => {});
  throw err;
} finally {
  await s.stop();
  if (!args.includes("--keep-frames")) rmSync(frames, { recursive: true, force: true });
}
