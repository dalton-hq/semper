// The README's pictures, drawn around real pictures of the made-up demo (never
// a real account):
//
//   make build && node tools/launch/readme.mjs [--only cover,social,answer] [--out dir] [--keep dir]
//
// The app is gray, so each picture is one plain color with a piece of the app
// on it, close enough to read at the width GitHub shows a README. cover.png
// shows them all, and so does assets/social-preview.png, which a link to the
// repository shows; answer.gif is a question asked, answered and worked on;
// the four tiles show one thing each.
//
// Two demos run side by side (one wide, one as narrow as a phone), then a
// second headless Chrome draws the pictures. Needs ffmpeg for the GIF. About
// a minute. The makers' logos show only as the app has them, small beside the
// bots' names (DECISIONS 404): never large, and never next to a claim. --keep
// leaves the pictures of the app and the pages in a folder.
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { launch, sleep } from "./cdp.mjs";
import { ROOT, startDemo } from "./session.mjs";

const args = process.argv.slice(2);
const flag = (name, dflt) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : dflt;
};
const OUT = flag("--out", join(ROOT, "docs/images/readme"));
const KEEP = flag("--keep", "");
/** With --out it goes there too, so a trial leaves the real one alone. */
const SOCIAL = args.includes("--out") ? join(OUT, "social.png") : join(ROOT, "assets/social-preview.png");
const ONLY = flag("--only", "").split(",").filter(Boolean);
const want = (name) => ONLY.length === 0 || ONLY.includes(name);
for (const dir of [OUT, KEEP]) if (dir) mkdirSync(dir, { recursive: true });
const tmp = mkdtempSync("/tmp/semper-readme-");

/**
 * The app's window in the cover and in the moving picture, and a tile's piece
 * of it, in CSS px. The cover's and the tiles' windows are taller than what
 * their picture shows: they run off its edge.
 */
const COVER = { w: 800, h: 860 };
const STORY = { w: 780, h: 446 };
const TILE = { w: 372, h: 1000 };

/** The picture of the app as a data URL, and as a file with --keep. */
async function take(page, name) {
  await page.move(-50, -50);
  await sleep(500);
  const { data } = await page.send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false });
  if (KEEP) writeFileSync(join(KEEP, `app-${name}.png`), Buffer.from(data, "base64"));
  return `data:image/png;base64,${data}`;
}

/** A demo with its questions on the Inbox, dark. */
async function demo(size) {
  const s = await startDemo({ width: size.w, height: size.h });
  const { page } = s;
  await s.prefs({ theme: "dark", holdMs: 5000 });
  await s.go("/");
  const has = (text, timeout = 60_000) => page.until((t) => document.body.innerText.includes(t), { args: [text], timeout });
  await has("Which flight should I hold for Lisbon?");
  // triage's question comes a little later than the others: wait for it, so the count stays the same through the story.
  await has("3 need you");
  return {
    ...s,
    has,
    /** Opens a sidebar entry, also while the sidebar is closed. */
    open: async (text, path) => {
      await page.eval((t) => [...document.querySelectorAll(".sidebar a")].find((a) => a.innerText.includes(t)).click(), text);
      await page.until((p) => location.pathname.startsWith(p), { args: [path] });
    },
    /** How far down the window this text is, or the card it is in: where a tile starts. */
    from: (text, card) =>
      page.eval(
        (text, card) => {
          let el = [...document.querySelectorAll("main *")].filter((e) => e.textContent.includes(text)).at(-1);
          while (card && getComputedStyle(el).backgroundColor === "rgba(0, 0, 0, 0)") el = el.parentElement;
          return Math.round(el.getBoundingClientRect().top);
        },
        text,
        card,
      ),
    /** Scrolls the page's own scroller so that the element with this text, or its nearest `up`, starts y px from the top of the window. */
    lift: (text, y, up = "") =>
      page.eval(
        (text, y, up) => {
          const hit = [...document.querySelectorAll("main *")].filter((e) => e.children.length === 0 && e.textContent.includes(text)).at(-1) ?? [...document.querySelectorAll("main *")].filter((e) => e.textContent.includes(text)).at(-1);
          const el = up ? hit.closest(up) : hit;
          let box = el.parentElement;
          while (box && !(box.scrollHeight > box.clientHeight + 4 && /auto|scroll/.test(getComputedStyle(box).overflowY))) box = box.parentElement;
          box.scrollTop += el.getBoundingClientRect().top - y;
        },
        text,
        y,
        up,
      ),
  };
}

const shots = {};
/** Where the answer is on the Inbox, for the pointer. */
let target;

async function wide() {
  const s = await demo(COVER);
  const { page, has, open, lift } = s;
  try {
    shots.cover = await take(page, "cover");
    // Where the list of bots starts, for the share picture.
    shots.bots = await page.eval(() => [...document.querySelectorAll(".sidebar li")].find((l) => l.querySelector(".agent-mark")).getBoundingClientRect().top - 6);
    if (!want("answer")) return;

    // The story: the question, the answer with its Undo, and the work.
    await page.size(STORY.w, STORY.h, 2);
    await page.click({ selector: ".sidebar-close" });
    await lift("Needs you", 66);
    shots.asks = await take(page, "asks");
    target = await page.eval(() => {
      const r = [...document.querySelectorAll("main button, main label, main [role=radio]")].find((b) => b.innerText.includes("08:10, direct")).getBoundingClientRect();
      return { x: r.left + 150, y: r.top + r.height / 2 };
    });
    await page.click({ text: "08:10, direct", exact: true });
    shots.counts = [];
    for (const n of [5, 4, 3]) {
      await page.until((n) => document.body.innerText.includes(`Answering in ${n} s`), { args: [n] });
      const { data } = await page.send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false });
      shots.counts.push(`data:image/png;base64,${data}`);
    }
    await has("You answered 08:10, direct");
    await open("travel", "/agent/grokbot-official");
    await has("Holding the 08:10, direct until 18:00 today.");
    await has("Handed over to travel");
    await sleep(700);
    shots.works = await take(page, "works");
  } finally {
    await s.stop();
  }
}

async function narrow() {
  const s = await demo(TILE);
  const { page, has, open, from } = s;
  const piece = async (name, text, card = false) => {
    await page.move(-50, -50);
    await sleep(500);
    const y = await from(text, card);
    shots[name] = { src: await take(page, name), y };
  };
  try {
    // What happened overnight.
    await page.click({ selector: "textarea" });
    await page.type("What happened overnight?");
    await page.key("Enter");
    await has("Since you last looked");
    await piece("overnight", "Since you last looked", true);

    // One message to three bots.
    await open("Lisbon week", "/group/");
    await page.click({ selector: "textarea" });
    await page.type("What is still open for Lisbon?");
    await page.key("Enter");
    for (const t of ["Two meetings on Monday", "The hotel. Three fit", "Two emails about Lisbon have"]) await has(t);
    await piece("group", "I am in Lisbon from Monday", true);

    // A bot of your own.
    await s.go("/bots/new");
    await page.click({ selector: "main input[type=text], main input:not([type])" });
    await page.type("bookkeeper");
    await page.click({ selector: "main textarea" });
    await page.type("Every Friday, list the invoices nobody has paid. Ask me before you write to anyone.");
    await page.eval(() => [...document.querySelectorAll("main button, main label")].find((b) => b.innerText.trim() === "On a schedule too").click());
    await page.eval(() => document.activeElement?.blur());
    shots.make = { src: await take(page, "make"), y: await page.eval(() => Math.round(document.querySelector("main input").getBoundingClientRect().top) - 30) };

    // Work handed from travel, on Grok Bot, to Hermes.
    await s.go("/");
    await page.click({ text: "08:10, direct", exact: true });
    await has("You answered 08:10, direct");
    await open("travel", "/agent/grokbot-official");
    await has("Block the time for Monday's flight");
    await page.eval(() => [...document.querySelectorAll("main button")].find((b) => b.innerText.trim() === "Send to Hermes").click());
    await has("Sending to Hermes in");
    await open("Hermes", "/agent/hermes");
    await has("Blocked Monday from 06:30 to 13:00");
    await page.eval(() => [...document.querySelectorAll("main a")].find((a) => a.innerText.includes("Block the time for Monday's flight")).click());
    await has("Handed over from");
    await sleep(600);
    await piece("handover", "Handed over from");
  } finally {
    await s.stop();
  }
}

// ---- The pages the pictures are drawn on ----

const token = (() => {
  const css = readFileSync(join(ROOT, "web/src/theme/tokens.css"), "utf8");
  return (name) => css.match(new RegExp(`--${name}:\\s*(#[0-9a-fA-F]{3,8})\\s*;`))[1];
})();
/** One plain color for each picture, bright enough for black words. */
const COLOR = { answer: "#d982f3", overnight: "#f39f38", group: "#f2d350", handover: "#58d4d0", make: "#5ec966" };
/** The icon's own blue, from tools/brand/mark.py. */
const BLUE = readFileSync(join(ROOT, "tools/brand/mark.py"), "utf8").match(/^TILE = .*?0\.55, "(#[0-9A-Fa-f]{6})"/m)[1];
const INK = token("bg-sidebar");
const WORDMARK = readFileSync(join(ROOT, "assets/brand/semper-wordmark-white.svg"), "utf8");

const html = (w, h, css, body) => `<!doctype html><html lang="en"><head><meta charset="utf-8"><style>
*{box-sizing:border-box}html,body{margin:0;width:${w}px;height:${h}px;overflow:hidden}
body{position:relative;font-family:-apple-system,BlinkMacSystemFont,"SF Pro Display",system-ui,sans-serif;color:${INK};-webkit-font-smoothing:antialiased}
.app{position:absolute;overflow:hidden;background:${token("bg")};box-shadow:0 0 0 1px rgba(0,0,0,.55),0 22px 44px -14px rgba(0,0,0,.42)}
.app img{position:absolute;left:0;top:0;display:block;width:100%}
h1{position:absolute;margin:0;font-weight:640;letter-spacing:-.032em;line-height:1.04}
${css}</style></head><body>${body}</body></html>`;

function cover() {
  const w = 880;
  const top = 214;
  return html(
    w,
    690,
    `body{background:${BLUE};color:#fff}
.name{position:absolute;left:40px;top:36px;width:150px;line-height:0}.name svg{width:100%;height:auto}
h1{left:36px;top:${top - 108}px;font-size:77px;white-space:nowrap}
.app{left:40px;top:${top}px;width:${COVER.w}px;height:${COVER.h}px;border-radius:12px 12px 0 0}`,
    `<div class="name">${WORDMARK}</div><h1>All your bots. One place.</h1><div class="app"><img src="${shots.cover}"></div>`,
  );
}

/** How much larger than the app the list of bots is in the share picture. */
const BIG = 1.1;

/** GitHub's social preview, which a link to the repository shows: the line, and the list of bots, large, since it is seen small. Drawn at half size. */
function social() {
  const w = 640;
  return html(
    w,
    320,
    `body{background:${BLUE};color:#fff}
.name{position:absolute;left:40px;top:40px;width:128px;line-height:0}.name svg{width:100%;height:auto}
h1{left:38px;top:172px;font-size:49px}
.app{left:350px;top:40px;width:300px;height:300px;border-radius:12px 0 0 0}
.app img{width:${COVER.w * BIG}px;top:${-shots.bots * BIG}px}`,
    `<div class="name">${WORDMARK}</div><h1>All your bots.<br>One place.</h1><div class="app"><img src="${shots.cover}"></div>`,
  );
}

function tile(title, color, shot) {
  return html(
    420,
    450,
    `body{background:${color}}h1{left:24px;top:22px;font-size:28px}
.app{left:24px;top:102px;width:${TILE.w}px;height:360px;border-radius:12px 12px 0 0}
.in{position:absolute;inset:16px 0 0;overflow:hidden}.in img{top:${-shot.y}px}`,
    `<h1>${title}</h1><div class="app"><div class="in"><img src="${shot.src}"></div></div>`,
  );
}

const STORY_H = 540;
/** The moving picture: the page has window.at(seconds), which draws one moment. */
function story() {
  const left = 50;
  const top = STORY_H - STORY.h + 6;
  const start = { x: 640, y: 330 };
  return html(
    880,
    STORY_H,
    `body{background:${COLOR.answer}}
.say{position:absolute;left:50px;right:50px;top:27px;display:flex;gap:22px;font-size:31px;font-weight:640;letter-spacing:-.03em;white-space:nowrap}
.app{left:${left}px;top:${top}px;width:${STORY.w}px;height:${STORY.h}px;border-radius:12px 12px 0 0}
#p,#r{position:absolute}#r{width:38px;height:38px;border-radius:50%;border:2px solid #fff;margin:-19px 0 0 -19px}`,
    `<div class="say"><span>A bot asks.</span><span>You answer.</span><span>It gets on with it.</span></div>
<div class="app"><img id="a" src="${shots.asks}"><img id="b5" src="${shots.counts[0]}"><img id="b4" src="${shots.counts[1]}"><img id="b3" src="${shots.counts[2]}"><img id="c" src="${shots.works}">
<div id="r"></div><svg id="p" width="24" height="24" viewBox="0 0 22 22"><path d="M5 2.5v15.2l3.9-3.7 2.6 6 2.6-1.1-2.6-5.9h5.4z" fill="#111" stroke="#fff" stroke-width="1.4" stroke-linejoin="round"/></svg></div>
<script>
const clamp=(v)=>Math.max(0,Math.min(1,v)),ease=(v)=>v<.5?4*v*v*v:1-Math.pow(-2*v+2,3)/2,ramp=(t,a,b)=>ease(clamp((t-a)/(b-a)));
const el=(i)=>document.getElementById(i),say=[...document.querySelectorAll(".say span")];
const S=${JSON.stringify(start)},T=${JSON.stringify(target)};
window.at=(t)=>{
  const click=2.3,away=[2.9,3.5],turn=[5.2,5.5],back=[9.6,9.9];
  const b=t>=click?1:0,c=ramp(t,...turn)*(1-ramp(t,...back)),again=ramp(t,...back);
  el("b5").style.opacity=t>=click&&t<3.2&&!again?1:0;el("b4").style.opacity=t>=3.2&&t<4.2?1:0;el("b3").style.opacity=t>=4.2&&t<back[0]?1:0;
  el("c").style.opacity=t<back[0]?ramp(t,...turn):1-again;
  const g=ramp(t,1.3,2.15),w=ramp(t,...away),h=1-ramp(t,...turn)+again;
  const x=S.x+(T.x-S.x)*g+(S.x-T.x)*w,y=S.y+(T.y-S.y)*g+(S.y-T.y)*w;
  el("p").style.transform="translate("+(x-5)+"px,"+(y-2)+"px)";el("p").style.opacity=clamp(h);
  const r=clamp((t-click)/.4);el("r").style.cssText+=";left:"+T.x+"px;top:"+T.y+"px;opacity:"+(t>=click&&r<1?.7*(1-r):0)+";transform:scale("+(.4+.6*r)+")";
  const on=[t<click?1:again,t>=click?1-ramp(t,...turn):0,c];
  say.forEach((s,i)=>s.style.opacity=.36+.64*clamp(on[i]));
  return [...document.querySelectorAll(".app *,.say span")].map((e)=>e.style.cssText).join("|");
};at(0);
</script>`,
  );
}

async function draw() {
  const browser = await launch({ port: 9850 + Math.floor(Math.random() * 100), userDataDir: join(tmp, "chrome"), reuse: false });
  const page = await browser.page();
  const show = async (name, doc, w, h) => {
    const file = join(KEEP || tmp, `${name}.html`);
    writeFileSync(file, doc);
    await page.size(w, h, 2);
    await page.go(`file://${file}`);
    await page.eval(() => Promise.all([...document.images].map((i) => i.decode())).then(() => true));
  };
  const say = (name) => console.log(`  ${name}: ${(statSync(name).size / 1e3).toFixed(0)} KB`);
  try {
    const stills = [
      ["cover", cover, 880, 690],
      ["social", social, 640, 320],
      ["overnight", () => tile("Ask what happened<br>overnight", COLOR.overnight, shots.overnight), 420, 450],
      ["group", () => tile("Ask a few of them<br>at once", COLOR.group, shots.group), 420, 450],
      ["handover", () => tile("Pass work from one<br>to another", COLOR.handover, shots.handover), 420, 450],
      ["make", () => tile("Make a bot<br>of your own", COLOR.make, shots.make), 420, 450],
    ];
    for (const [name, doc, w, h] of stills) {
      if (!want(name)) continue;
      await show(name, doc(), w, h);
      const file = name === "social" ? SOCIAL : join(OUT, `${name}.png`);
      await page.shot(file);
      say(file);
    }
    if (want("answer")) {
      await show("answer", story(), 880, STORY_H);
      const FPS = 20;
      const length = 10;
      let last = {};
      for (let i = 0; i < FPS * length; i++) {
        const file = join(tmp, `f${String(i).padStart(4, "0")}.png`);
        const looks = await page.eval((t) => window.at(t), i / FPS);
        // Most moments look like the one before: draw only what changed.
        if (looks === last.looks) copyFileSync(last.file, file);
        else await page.shot(file);
        last = { looks, file };
      }
      const gif = join(OUT, "answer.gif");
      const ff = (...a) => execFileSync("ffmpeg", ["-hide_banner", "-loglevel", "error", "-y", ...a], { stdio: "inherit" });
      const frames = ["-framerate", String(FPS), "-i", join(tmp, "f%04d.png")];
      ff(...frames, "-vf", "palettegen=stats_mode=full", join(tmp, "palette.png"));
      ff(...frames, "-i", join(tmp, "palette.png"), "-lavfi", "paletteuse=dither=none:diff_mode=rectangle", "-loop", "0", gif);
      say(gif);
    }
  } finally {
    await browser.close();
  }
}

const needWide = ["cover", "social", "answer"].some(want);
const needNarrow = ["overnight", "group", "handover", "make"].some(want);
try {
  await Promise.all([needWide ? wide() : undefined, needNarrow ? narrow() : undefined]);
  await draw();
} finally {
  await sleep(200);
  rmSync(tmp, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
}
