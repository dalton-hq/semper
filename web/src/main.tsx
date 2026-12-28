import { StrictMode, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { App } from "./App";
import { demoData } from "./demo/snapshot";
import { SemperService } from "./gen/semper/v1/semper_pb";
import type { SemperData } from "./lib/data";
import { watchAway } from "./lib/lastLook";
import { leavingFetch } from "./lib/leaving";
import { pageSession } from "./lib/session";
import { watchSiteIcons } from "./lib/siteIcons";
import { watchStillness } from "./lib/stillness";
import { carryOverBrowserStorage } from "./lib/storage";
import { forgetWhenUnpaired, linkToken, phoneBridge, phoneSigner } from "./lib/phone";
import { installCapacitorBridge } from "./lib/capacitorBridge";
import { PhonePair } from "./components/PhonePair";
import { SignedOut } from "./components/SignedOut";
import { applyAccent, applyTheme, readAccent, readTheme } from "./lib/theme";
import "./theme/tokens.css";
import "./theme/app.css";
import "./theme/outputs.css";
import "./theme/thread.css";

// Settings and recent picks from before a rename carry over once (DECISIONS 070).
carryOverBrowserStorage();

// A link's site icon in bot text shows once it loads (DECISIONS 195).
watchSiteIcons();

// The theme and the accent from Settings, before the first paint.
applyTheme(readTheme());
applyAccent(readAccent());

// The daemon serves the app (and proxies to Vite in --dev); plain Vite on 5173
// has no daemon behind it, so it shows the demo night. Same origin, so the
// session cookie goes along with every call, and the page proves its key beside
// it (lib/session.ts, DECISIONS 373). In the phone app the calls go to the
// paired computer through the phone's own link (DECISIONS 224), and each
// answer is signed on the phone (DECISIONS 223).
const now = new Date();
// The demo source on plain Vite: its own port, or any port with VITE_SEMPER_DEMO=1
// (a second Vite beside another, as checks in a browser run it).
const demo = window.location.port === "5173" || import.meta.env.VITE_SEMPER_DEMO === "1";
// The sidebar previews each agent's latest run, so the snapshot looks back as far as it can.
const since = new Date(now.getTime() - 7 * 24 * 3_600_000);
// When you last looked, for Ask Semper's "overnight" (not the look-back above).
watchAway();
// The lights rest while you use another window (DECISIONS 361).
watchStillness();

async function boot(root: HTMLElement) {
  const render = (node: ReactNode) => createRoot(root).render(<StrictMode>{node}</StrictMode>);
  // In the phone app, the native plugins become window.semperPhone first.
  await installCapacitorBridge();
  const phone = phoneBridge();
  if (phone) {
    const link = await phone.link();
    if (!link) {
      render(<PhonePair phone={phone} onPaired={() => window.location.reload()} />);
      return;
    }
    // Unpaired here or on the computer: forget the pairing and start again at the pairing screen (DECISIONS 243).
    const unpaired = forgetWhenUnpaired(() => void phone.forget().finally(() => window.location.reload()));
    const data: SemperData = createClient(
      SemperService,
      createConnectTransport({ baseUrl: link.baseUrl, interceptors: [linkToken(link.token), unpaired], fetch: leavingFetch }),
    );
    render(<App data={data} since={since} signer={phoneSigner(phone, link)} />);
    return;
  }
  if (demo) {
    render(<App data={demoData(now, { everyAsk: true, newerRelease: true, addressChange: true })} since={since} demo />);
    return;
  }
  const page = pageSession({ fetch: leavingFetch });
  if ((await page.open()) === "out") {
    render(<SignedOut />);
    return;
  }
  const data: SemperData = createClient(SemperService, createConnectTransport({ baseUrl: window.location.origin, fetch: page.fetch }));
  render(<App data={data} since={since} />);
}

const root = document.getElementById("root");
if (root) void boot(root);
