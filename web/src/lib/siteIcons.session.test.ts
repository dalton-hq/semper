import { afterEach, describe, expect, it } from "vitest";
import { linkMarkHtml } from "../components/LinkGlyphs";
import { freshDatabases, keyFrom, signInWith } from "../test/indexedDb";
import { clearFilePass, filePass, makeProof, pageSession } from "./session";
import { watchSiteIcons } from "./siteIcons";

afterEach(() => {
  localStorage.clear();
  clearFilePass();
  document.body.innerHTML = "";
});

describe("a site icon drawn before Semper restarted (DECISIONS 373)", () => {
  it("is asked for once more, with the pass of now", async () => {
    let run = "run-1";
    freshDatabases();
    await signInWith("k");
    const key = await keyFrom("k");
    const page = pageSession({
      fetch: async (_i, init) =>
        new Headers(init?.headers).get("Semper-Proof") === (await makeProof(key, run))
          ? new Response(null, { status: 204, headers: { "Semper-Answer": await makeProof(key, run, "answer") } })
          : new Response("", { status: 401, headers: { "Semper-Run": run } }),
    });
    await page.open();
    const stop = watchSiteIcons();
    document.body.innerHTML = linkMarkHtml({ glyph: "link", site: "example.com" });
    const img = document.querySelector<HTMLImageElement>("img.site-icon")!;
    const first = img.getAttribute("src");
    expect(first).toBe(`/siteicons/example.com?pass=${filePass()}`);

    img.dispatchEvent(new Event("error"));
    expect(img.getAttribute("src")).toBe(first); // a site with no icon is not asked again

    run = "run-2";
    await page.fetch("/api/x");
    img.dispatchEvent(new Event("error"));
    expect(img.getAttribute("src")).toBe(`/siteicons/example.com?pass=${filePass()}`);
    expect(img.getAttribute("src")).not.toBe(first);
    stop();
  });
});
