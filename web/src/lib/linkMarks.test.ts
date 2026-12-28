import { describe, expect, it } from "vitest";
import { linkMarkFor, siteIconUrl } from "./linkMarks";

describe("linkMarkFor: the mark before a link, in order", () => {
  it.each([
    // 1. A service with a curated mark: its logo, whatever the switch says.
    ["https://github.com/dalton-hq/semper/pull/142", true, { logo: "github", glyph: "code", tool: "github" }],
    ["https://github.com/dalton-hq/semper/pull/142", false, { logo: "github", glyph: "code", tool: "github" }],
    ["https://docs.google.com/document/d/1", true, { logo: "googledocs", glyph: "document", tool: "googledocs" }],
    ["mailto:someone@gmail.com", true, { logo: "gmail", glyph: "mail", tool: "gmail" }],
    // 2. Any other site: its own icon, over its kind's glyph until it loads.
    ["https://talks.example.com/talks", true, { glyph: "link", site: "talks.example.com" }],
    ["https://www.youtube.com/watch?v=1", true, { glyph: "page", tool: "youtube", site: "www.youtube.com" }],
    ["https://meet.google.com/abc-defg-hij", true, { glyph: "link", site: "meet.google.com" }],
    ["mailto:dana@talks.example.com", true, { glyph: "mail", site: "talks.example.com" }],
    ["mailto:Dana@Talks.Example.com?subject=Hi", true, { glyph: "mail", site: "talks.example.com" }],
    // 3. The switch off: the glyph, and no icon is asked for.
    ["https://talks.example.com/talks", false, { glyph: "link" }],
    ["https://www.youtube.com/watch?v=1", false, { glyph: "page", tool: "youtube" }],
    ["mailto:dana@talks.example.com", false, { glyph: "mail" }],
    // Phones and places: their own glyph, never an icon.
    ["tel:+14155550132", true, { glyph: "phone" }],
    ["maps://?q=1%20Infinite%20Loop", true, { glyph: "place" }],
    ["https://www.google.com/maps/search/?api=1&query=1%20Infinite%20Loop", true, { glyph: "place" }],
    // Never an icon from this computer, an address, or a name that is no site.
    ["http://127.0.0.1:7723/attachments/a", true, { glyph: "link" }],
    ["http://localhost:5173/", true, { glyph: "link" }],
    ["https://[::1]/", true, { glyph: "link" }],
    ["https://printer.local/", true, { glyph: "link" }],
    ["hermes://agent/1", true, { glyph: "link" }],
    ["not a link", true, { glyph: "link" }],
  ] as const)("%s, site icons %s", (href, on, want) => {
    expect(linkMarkFor(href, on)).toEqual(want);
  });
});

describe("siteIconUrl", () => {
  it("asks the daemon, never a favicon service", () => {
    expect(siteIconUrl("talks.example.com")).toBe("/siteicons/talks.example.com");
  });
});
