// Site icons in HTML built outside React (bot text, lib/markdown.ts): an icon
// sits over its glyph unseen, and shows once it has loaded (DECISIONS 195). A
// load event does not bubble, so one listener on the document catches every
// icon in the capture phase, however often the HTML is drawn again. An icon
// that never loads leaves the glyph. One drawn before Semper restarted has an
// address that no longer opens (lib/session.ts), so it is asked for once more.
import { siteIconUrl } from "./linkMarks";

/** Marks a site icon's holder loaded, so app.css shows the icon in place of the glyph. */
export function showLoadedSiteIcon(e: Event): void {
  const img = e.target;
  if (!(img instanceof HTMLImageElement) || !img.classList.contains("site-icon")) return;
  img.parentElement?.setAttribute("data-loaded", "");
}

/** Asks again for an icon whose address is from before a restart of Semper. */
export function retryStaleSiteIcon(e: Event): void {
  const img = e.target;
  if (!(img instanceof HTMLImageElement) || !img.classList.contains("site-icon")) return;
  const site = img.parentElement?.getAttribute("data-site");
  if (!site) return;
  const now = siteIconUrl(site);
  if (img.getAttribute("src") !== now) img.setAttribute("src", now);
}

/** Starts watching. Once, before the app draws. Returns a stop. */
export function watchSiteIcons(doc: Document = document): () => void {
  doc.addEventListener("load", showLoadedSiteIcon, true);
  doc.addEventListener("error", retryStaleSiteIcon, true);
  return () => {
    doc.removeEventListener("load", showLoadedSiteIcon, true);
    doc.removeEventListener("error", retryStaleSiteIcon, true);
  };
}
