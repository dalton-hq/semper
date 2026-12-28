import { describe, expect, it } from "vitest";
import { saysHost, webAddress } from "./links";

describe("saysHost: the words are the link's own host, and nothing else", () => {
  it.each([
    ["github.com", "https://github.com/login", true],
    ["www.github.com/a", "https://github.com/a", true],
    ["https://github.com", "https://www.github.com/a", true],
    ["github.com", "https://hub.com/login", false],
    ["hub.com", "https://github.com/login", false],
    ["see hub.com", "https://hub.com/", false],
    ["hub.com@github.com", "https://hub.com/", false],
    ["hub.com\\github.com", "https://hub.com/", false],
    ["hub.com:444", "https://hub.com/", false],
    ["", "https://hub.com/", false],
    ["Settings", "/settings", false],
  ])("%s for %s", (words, url, want) => {
    expect(saysHost(words, url)).toBe(want);
  });
});

describe("webAddress: what a browser takes for a web address", () => {
  it.each([
    ["https://github.com/a", "https://github.com/a"],
    ["//hub.com/a", "http://hub.com/a"],
    ["https:hub.com/a", "https://hub.com/a"],
    ["https:/hub.com/a", "https://hub.com/a"],
    ["/settings", ""],
    ["agent/1", ""],
    ["#top", ""],
    ["", ""],
    ["mailto:gio@example.com", ""],
    ["tel:+14155550132", ""],
    ["maps://?q=1", ""],
  ])("%s", (href, want) => {
    expect(webAddress(href)).toBe(want);
  });
});
