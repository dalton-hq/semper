import { describe, expect, it } from "vitest";
import { cardsShown, linkedUrls, renderBotText } from "./markdown";

describe("renderBotText", () => {
  it("renders markdown", () => {
    expect(renderBotText("Posted **6** notes")).toContain("<strong>6</strong>");
  });

  it("never passes raw HTML through", () => {
    const html = renderBotText('<img src=x onerror="alert(1)"> <script>alert(1)</script>');
    expect(html).not.toContain("<img");
    expect(html).not.toContain("<script");
    expect(html).toContain("&lt;script&gt;");
  });

  it("shows the real host of every link, quietly inside it, and opens it in a new tab", () => {
    const html = renderBotText("[the docs](https://evil.example.net/login)");
    expect(html).toContain('the docs<span class="link-tail">\u2060<span class="link-host">evil.example.net</span></span></a>');
    expect(html).not.toContain("(evil.example.net)");
    expect(html).toContain('rel="noopener noreferrer"');
    expect(html).toContain('target="_blank"');
  });

  it("shows a bare URL without its scheme, and does not repeat the host", () => {
    const html = renderBotText("See https://gitlab.com/example/site/-/merge_requests/142 and https://docs.example.com/");
    // GitLab's link starts with its kind's glyph, kept on the line with the words by a word joiner.
    expect(html).toContain("</svg>\u2060</span>gitlab.com/example/site/-/merge_requests/142</a>");
    expect(html).toContain(">docs.example.com</a>");
    expect(html).not.toContain("link-host");
  });

  it("leaves out a paragraph that is only a link shown as a card below", () => {
    const text = "The brief is ready.\n\n[Weekly brief](https://docs.example.com/brief)";
    const html = renderBotText(text, { cards: ["https://docs.example.com/brief"] });
    expect(html).toContain("The brief is ready.");
    expect(html).not.toContain("<a ");
  });

  it("keeps a card's link when it sits inside a sentence", () => {
    const html = renderBotText("Read [the brief](https://docs.example.com/brief) first.", { cards: ["https://docs.example.com/brief"] });
    expect(html).toContain('href="https://docs.example.com/brief"');
  });

  it("does not load images, it shows their text and host instead", () => {
    const html = renderBotText("![chart](https://img.example.com/c.png)");
    expect(html).not.toContain("<img");
    expect(html).toContain("chart");
    expect(html).toContain("img.example.com");
  });

  it("does not link unsafe schemes", () => {
    const html = renderBotText("[x](javascript:alert(1))");
    expect(html).not.toContain('href="javascript:');
  });

  it("starts a link to a service with no logo with the glyph of its kind, and any other link with the link glyph (DECISIONS 195)", () => {
    const html = renderBotText("[the MR](https://gitlab.com/example/site/-/merge_requests/142) and [the brief](https://docs.example.com/brief)");
    expect(html.match(/<svg class="tool-icon"/g)).toHaveLength(2);
    expect(html).toMatch(/<a href="https:\/\/gitlab\.com[^>]*><span class="link-icon"><svg class="tool-icon" data-tool="gitlab" data-kind="code" viewBox="0 0 16 16"/);
    expect(html).toMatch(/<a href="https:\/\/docs\.example\.com\/brief"[^>]*><span class="link-icon"><svg class="tool-icon" data-kind="link" viewBox="0 0 16 16"/);
    expect(html).not.toContain("<img");
    // The host is written beside the words, so the glyph never has to say which service it is.
    expect(html).toContain('the MR<span class="link-tail">\u2060<span class="link-host">gitlab.com</span></span></a>');
  });

  // GitHub's and Linear's rules allow their mark on a link to them (DECISIONS 185): their own
  // files, as images, one for each theme. The host is still written beside the words.
  it("starts a link to GitHub or Linear with the owner's own mark, and still names the host", () => {
    const html = renderBotText("[the PR](https://github.com/example/site/pull/142) and [SEM-61](https://linear.app/example/issue/SEM-61)");
    expect(html).not.toContain("<svg");
    for (const [tool, host, words] of [
      ["github", "github.com", "the PR"],
      ["linear", "linear.app", "SEM-61"],
    ]) {
      expect(html, tool).toMatch(
        new RegExp(`<span class="link-icon"><span class="tool-icon tool-mark" data-tool="${tool}" data-mark="logo" aria-hidden="true"><img class="on-light" src="[^"]+" alt="" draggable="false"><img class="on-dark" src="[^"]+" alt="" draggable="false"></span>\u2060</span>${words}`),
      );
      expect(html).toContain(`${words}<span class="link-tail">\u2060<span class="link-host">${host}</span></span></a>`);
    }
  });

  // DECISIONS 187, 188: a link to Notion, X, Slack, Gmail, Google Docs, Drive or
  // LinkedIn starts with that service's logo in its own colors: its file as an image, never a drawing.
  it("starts a link to Notion, X or LinkedIn with its full-color mark, and still names the host", () => {
    const html = renderBotText("[the plan](https://www.notion.so/example/Plan-1a2b) and [the post](https://x.com/example/status/1) and [her page](https://www.linkedin.com/in/example)");
    // One file on both themes.
    expect(html).toMatch(/<span class="link-icon"><span class="tool-icon tool-mark" data-tool="notion" data-mark="logo" aria-hidden="true"><img src="[^"]*notion-icon\.svg[^"]*" alt="" draggable="false"><\/span>\u2060<\/span>the plan/);
    expect(html).toMatch(/<span class="tool-icon tool-mark" data-tool="linkedin" data-mark="logo" aria-hidden="true"><img src="[^"]*LI-In-Bug\.png[^"]*"/);
    // X is black on light and white on dark: its pair.
    expect(html).toMatch(/data-tool="x" data-mark="logo" aria-hidden="true"><img class="on-light" src="[^"]*X_logo_2023\.svg[^"]*" alt="" draggable="false"><img class="on-dark" src="[^"]*X_logo_2023_\(white\)\.svg[^"]*"/);
    expect(html).not.toMatch(/<svg class="tool-icon tool-mark"|currentColor"\/><\/svg>\u2060<\/span>the post/);
    expect(html).toContain('the post<span class="link-tail">\u2060<span class="link-host">x.com</span></span></a>');
  });

  // The line never breaks between a link's words and its icon or host: each sits in a
  // span that does not wrap, with a word joiner on the side that meets the words.
  it("keeps a link's host with its last word", () => {
    const html = renderBotText("Read [Tempo 2.6](https://grafana.com/blog/tempo-2-6/), then go.");
    expect(html).toContain('Tempo 2.6<span class="link-tail">\u2060<span class="link-host">grafana.com</span></span></a>,');
  });

  it("keeps a service's icon with the first word of its link", () => {
    const html = renderBotText("and https://gitlab.com/example/timeline-cli");
    expect(html).toMatch(/<span class="link-icon"><svg class="tool-icon"[^]*?<\/svg>\u2060<\/span>gitlab\.com\/example\/timeline-cli<\/a>/);
  });

  it("shows the host without a leading www, and no host the text already says", () => {
    expect(renderBotText("[the r/sre thread](https://www.reddit.com/r/sre/)")).toContain('<span class="link-host">reddit.com</span>');
    expect(renderBotText("[reddit.com/r/sre](https://www.reddit.com/r/sre/)")).not.toContain("link-host");
    // Only a leading www: the rest of the host is always shown.
    expect(renderBotText("[x](https://www.github.com.evil.example/)")).toContain('<span class="link-host">github.com.evil.example</span>');
  });
});

// The real host is left out only when the link's words are that host: words that
// merely contain it hid where the link goes.
describe("a link never hides where it goes", () => {
  /** The link as a person reads it: its words, then its host when one shows. */
  const read = (markdown: string) => {
    const d = document.createElement("div");
    d.innerHTML = renderBotText(markdown);
    const a = d.querySelector("a");
    const host = a?.querySelector(".link-host")?.textContent ?? "";
    a?.querySelectorAll(".link-host").forEach((h) => h.remove());
    return { words: (a?.textContent ?? "").replace(/\u2060/g, ""), host, tab: a?.getAttribute("target") ?? "" };
  };

  it.each([
    // The real host sits inside another one, or beside other words.
    ["[github.com](https://hub.com/login)", "github.com", "hub.com"],
    ["[https://github.com/dalton-hq/semper](https://hub.com/dalton-hq/semper)", "https://github.com/dalton-hq/semper", "hub.com"],
    ["[Sign in at paypal.com](https://al.com/x)", "Sign in at paypal.com", "al.com"],
    ["[accounts.google.com](https://e.com/x)", "accounts.google.com", "e.com"],
    ["[hub.com.github.com](https://hub.com/x)", "hub.com.github.com", "hub.com"],
    ["[github.com/hub.com](https://hub.com/x)", "github.com/hub.com", "hub.com"],
    ["[github.com?hub.com](https://hub.com/x)", "github.com?hub.com", "hub.com"],
    ["[hub.com or github.com](https://hub.com/x)", "hub.com or github.com", "hub.com"],
    ["[**git**hub.com](https://hub.com/x)", "github.com", "hub.com"],
    // Words in front of an @ are a name, not the host.
    ["[https://github.com@hub.com/x](https://hub.com/x)", "https://github.com@hub.com/x", "hub.com"],
    // Another port is another place.
    ["[example.com](https://example.com:8443/)", "example.com", "example.com:8443"],
    // A name that only looks the same shows as the browser asks for it.
    ["[g\u0456thub.com](https://g\u0456thub.com/)", "g\u0456thub.com", "xn--gthub-n2e.com"],
    // Characters nobody sees can turn the words around.
    ["[hub.com/\u202Emoc.buhtig](https://hub.com/x)", "hub.com/\u202Emoc.buhtig", "hub.com"],
    // An address a browser takes for a web one, however it is written.
    ["[github.com](//hub.com/login)", "github.com", "hub.com"],
    ["[github.com](https:/hub.com/login)", "github.com", "hub.com"],
    ["[github.com](https:hub.com/login)", "github.com", "hub.com"],
  ])("%s", (markdown, words, host) => {
    expect(read(markdown)).toEqual({ words, host, tab: "_blank" });
  });

  it.each([
    ["[github.com](https://github.com/login)", "github.com"],
    ["[GitHub.com/dalton-hq](https://github.com/dalton-hq)", "GitHub.com/dalton-hq"],
    ["[www.github.com](https://github.com/)", "www.github.com"],
    ["[github.com](https://www.github.com/)", "github.com"],
    ["[https://github.com/a?b#c](https://github.com/a)", "https://github.com/a?b#c"],
    ["[**github.com**](https://github.com/a)", "github.com"],
    ["[example.com:8443](https://example.com:8443/)", "example.com:8443"],
    ["https://github.com/dalton-hq/semper", "github.com/dalton-hq/semper"],
    ["Example.com/x", "Example.com/x"],
  ])("%s says its host already", (markdown, words) => {
    expect(read(markdown)).toEqual({ words, host: "", tab: "_blank" });
  });

  it("shows the host beside a picture's words, which name another one", () => {
    expect(read("[![hub.com](https://github.com/a.png)](https://hub.com/)").host).toBe("hub.com");
  });

  it("leaves a link inside Semper alone", () => {
    expect(read("[Settings](/settings)")).toEqual({ words: "Settings", host: "", tab: "" });
  });
});

describe("linkedUrls", () => {
  it("lists every link a text shows, bare or written as markdown, once each", () => {
    const text = "Closed [#212](https://github.com/example/site/issues/212) and [#212 again](https://github.com/example/site/issues/212).\n\nKeep: https://github.com/example/site/issues/198";
    expect(linkedUrls(text)).toEqual(["https://github.com/example/site/issues/212", "https://github.com/example/site/issues/198"]);
    // Code is never linked; a bare domain opens over https; an email, a phone or a place is no web address.
    expect(linkedUrls("Here: example.com/x, not in code: `https://a.example/b`, and dana@example.com or +1 415 555 0132.")).toEqual(["https://example.com/x"]);
    expect(linkedUrls("Edit README.md and main.py")).toEqual([]);
  });
});

describe("cardsShown", () => {
  const untitled = (url: string) => ({ kind: "link", url, title: "" });

  it("leaves out a card with no title whose link the run's text already shows", () => {
    const cards = [untitled("https://github.com/example/site/issues/198"), untitled("https://linear.app/example/issue/SEM-41")];
    const texts = ["The one to keep: https://github.com/example/site/issues/198/"];
    expect(cardsShown(cards, texts, false).map((c) => c.url)).toEqual(["https://linear.app/example/issue/SEM-41"]);
  });

  it("leaves out a link found in the messages even though its words are its title (DECISIONS 152)", () => {
    const url = "https://mail.google.com/mail/u/0/#inbox/18f3a1c0e4b7d901";
    const found = { kind: "link", url, title: "sent it signed" };
    const other = { kind: "link", url: "https://linear.app/example/issue/SEM-41", title: "SEM-41" };
    const texts = [`Priya [sent it signed](${url}) and wants the invoice by Friday.`];
    expect(cardsShown([found, other], texts, false)).toEqual([other]);
  });

  it("keeps a report's card with its title: the card stands for the link", () => {
    const brief = { kind: "doc", url: "https://docs.example.com/brief", title: "Weekly brief" };
    expect(cardsShown([brief], ["Read [the brief](https://docs.example.com/brief) first."], true)).toEqual([brief]);
  });

  it("leaves out a report's card with no title when the text shows its link", () => {
    const bare = untitled("https://github.com/example/site/pull/142");
    expect(cardsShown([bare], ["Opened https://github.com/example/site/pull/142"], true)).toEqual([]);
  });
});

describe("more links in text (DECISIONS 196)", () => {
  it("links an email, with its domain's icon when site icons are on, and no host after it", () => {
    const on = renderBotText("Dana's invite is sent to dana@talks.example.com for tomorrow", { siteIcons: true });
    expect(on).toContain('<a href="mailto:dana@talks.example.com"><span class="link-icon"><span class="site-mark" data-site="talks.example.com"><svg class="tool-icon" data-kind="mail"');
    expect(on).toContain('<img class="site-icon" src="/siteicons/talks.example.com" alt=""');
    expect(on).not.toContain("link-host");
    expect(on).not.toContain('target="_blank"');
    // Off: the mail glyph, and no icon is asked for.
    const off = renderBotText("Dana's invite is sent to dana@talks.example.com for tomorrow");
    expect(off).toContain('<a href="mailto:dana@talks.example.com"><span class="link-icon"><svg class="tool-icon" data-kind="mail"');
    expect(off).not.toContain("<img");
  });

  it("links a bare domain over https, with its site's icon", () => {
    const html = renderBotText("More at talks.example.com.", { siteIcons: true });
    expect(html).toContain('<a href="https://talks.example.com" target="_blank" rel="noopener noreferrer"><span class="link-icon"><span class="site-mark" data-site="talks.example.com">');
    expect(html).toContain("</span>\u2060</span>talks.example.com</a>.");
  });

  it("links a phone number and a street address, each with its glyph", () => {
    const html = renderBotText("Call +1 (415) 555-0132 or come to 500 Howard St, Suite 300, San Francisco, CA 94105.", { siteIcons: true, mac: true });
    expect(html).toContain('<a href="tel:+14155550132"><span class="link-icon"><svg class="tool-icon" data-kind="phone"');
    expect(html).toContain("</svg>\u2060</span>+1 (415) 555-0132</a>");
    expect(html).toContain('<a href="maps://?q=500%20Howard%20St%2C%20Suite%20300%2C%20San%20Francisco%2C%20CA%2094105"><span class="link-icon"><svg class="tool-icon" data-kind="place"');
    expect(html).not.toContain("<img");
    expect(html).not.toContain("link-host");
  });

  it("opens an address in a maps page off Apple systems", () => {
    expect(renderBotText("1 Infinite Loop, Cupertino, CA 95014", { mac: false })).toContain('href="https://www.google.com/maps/search/?api=1&amp;query=1%20Infinite%20Loop');
  });

  it("links a site with no curated mark to its icon, and a curated one to its logo", () => {
    const html = renderBotText("[Google Meet](https://meet.google.com/abc-defg-hij) and [the doc](https://docs.google.com/document/d/1)", { siteIcons: true });
    expect(html).toContain('<span class="site-mark" data-site="meet.google.com">');
    expect(html).toContain('data-tool="googledocs" data-mark="logo"');
    expect(html.match(/<img class="site-icon"/g)).toHaveLength(1);
  });

  it("never links inside code", () => {
    const html = renderBotText("`dana@talks.example.com` and `+1 415 555 0132`\n\n```\ncurl talks.example.com\nmail ops@example.com\n1 Infinite Loop, Cupertino, CA 95014\n```");
    expect(html).not.toContain("<a ");
  });

  it("leaves file names, dates, times and ids as text", () => {
    const html = renderBotText("Edited index.ts and README.md on 2026-11-17 at 22:30, order #415-555-0132, id 123-456-7890, Node.js.");
    expect(html).not.toContain("<a ");
  });

  it("does not link a phone inside a link's words", () => {
    const html = renderBotText("[call 415-555-0132](https://example.com/call)");
    expect(html.match(/<a /g)).toHaveLength(1);
    expect(html).not.toContain("tel:");
  });

  it("does not take a git address for an email", () => {
    expect(renderBotText("clone git@github.com:dalton-hq/semper.git")).not.toContain("mailto:");
  });
});
