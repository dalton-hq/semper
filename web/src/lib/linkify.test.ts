import { describe, expect, it } from "vitest";
import { linksIn, mapsHref, telHref } from "./linkify";

/** What a text links, as [text, href] pairs. */
const found = (text: string, mac = true) => linksIn(text, { mac }).map((l) => [l.text, l.href]);

describe("linksIn: what becomes a link", () => {
  it.each([
    // Addresses on the web, with or without a scheme.
    ["https://meet.google.com/abc-defg-hij", "https://meet.google.com/abc-defg-hij", "https://meet.google.com/abc-defg-hij"],
    ["see talks.example.com for more", "talks.example.com", "https://talks.example.com"],
    ["Our site: semper.dev.", "semper.dev", "https://semper.dev"],
    ["try claude.ai", "claude.ai", "https://claude.ai"],
    ["www.example.org/docs", "www.example.org/docs", "https://www.example.org/docs"],
    ["notion.so/team/plan", "notion.so/team/plan", "https://notion.so/team/plan"],
    ["bun.sh/docs is good", "bun.sh/docs", "https://bun.sh/docs"],
    ["at linear.app", "linear.app", "https://linear.app"],
    // Email.
    ["Dana's invite is sent to dana@talks.example.com for tomorrow", "dana@talks.example.com", "mailto:dana@talks.example.com"],
    ["write to Ops.Team+alerts@example.co.uk.", "Ops.Team+alerts@example.co.uk", "mailto:Ops.Team+alerts@example.co.uk"],
    // Phones: an international number, or a North American one in a usual shape.
    ["call +1 (415) 555-0132 today", "+1 (415) 555-0132", "tel:+14155550132"],
    ["his cell is +44 20 7946 0958.", "+44 20 7946 0958", "tel:+442079460958"],
    ["+972-52-123-4567", "+972-52-123-4567", "tel:+972521234567"],
    ["ring +14155550132", "+14155550132", "tel:+14155550132"],
    ["Phone: (415) 555-0132", "(415) 555-0132", "tel:4155550132"],
    ["or 415-555-0132", "415-555-0132", "tel:4155550132"],
    ["or 415.555.0132", "415.555.0132", "tel:4155550132"],
    // Street addresses: a number, a street, a city, a state and a ZIP code.
    ["Meet at 1600 Amphitheatre Parkway, Mountain View, CA 94043 at noon", "1600 Amphitheatre Parkway, Mountain View, CA 94043", "maps://?q=1600%20Amphitheatre%20Parkway%2C%20Mountain%20View%2C%20CA%2094043"],
    ["350 5th Ave, New York, NY 10118", "350 5th Ave, New York, NY 10118", "maps://?q=350%205th%20Ave%2C%20New%20York%2C%20NY%2010118"],
    ["Office: 500 Howard St, Suite 300, San Francisco, CA 94105.", "500 Howard St, Suite 300, San Francisco, CA 94105", "maps://?q=500%20Howard%20St%2C%20Suite%20300%2C%20San%20Francisco%2C%20CA%2094105"],
    ["123 N. Main St., Springfield, IL 62701-1234", "123 N. Main St., Springfield, IL 62701-1234", "maps://?q=123%20N.%20Main%20St.%2C%20Springfield%2C%20IL%2062701-1234"],
    ["1585 Broadway, New York, NY 10036", "1585 Broadway, New York, NY 10036", "maps://?q=1585%20Broadway%2C%20New%20York%2C%20NY%2010036"],
  ])("%s", (text, shown, href) => {
    expect(found(text)).toEqual([[shown, href]]);
  });

  it("finds each kind in one text, in order", () => {
    const text = "Email dana@talks.example.com or call +1 415 555 0132, then go to 1 Infinite Loop, Cupertino, CA 95014 or talks.example.com.";
    expect(found(text).map(([t]) => t)).toEqual(["dana@talks.example.com", "+1 415 555 0132", "1 Infinite Loop, Cupertino, CA 95014", "talks.example.com"]);
    for (const l of linksIn(text, { mac: true })) expect(text.slice(l.start, l.end)).toBe(l.text);
  });

  it("says what kind each link is", () => {
    expect(linksIn("a.example.com, x@example.com, +1 415 555 0132, 1 Infinite Loop, Cupertino, CA 95014", { mac: true }).map((l) => l.kind)).toEqual([
      "url",
      "email",
      "phone",
      "address",
    ]);
  });
});

describe("linksIn: what stays text", () => {
  it.each([
    // File names and code, whose endings are also country domains.
    "edit index.ts and README.md",
    "run main.py, then install.sh",
    "see lib/main.rs and Makefile.am",
    "the build of app.so failed",
    "parse config.toml and package.json",
    "Node.js, Next.js and ASP.NET",
    "Vue.JS",
    "e.g. this, i.e. that",
    "version v1.2.3 or 1.2.3",
    "section 7.3 of DESIGN.md",
    "192.168.1.1",
    // An email in an scp-style address.
    "clone git@github.com:dalton-hq/semper.git",
    // Dates, times, ids and money.
    "2026-11-17",
    "on 21/10/2026 at 16:00 (9am ET)",
    "Tue 6 Oct, at 09:15 your time",
    "order #415-555-0132",
    "id 123-456-7890",
    "costs $415-555-0132",
    "ISBN 978-3-16-148410-0",
    "415-555-01323",
    "4155550132",
    "1700000000 seconds",
    "+5% this week, +20 points",
    "+1.5 and +12",
    "415 555 0132",
    "1.2.3.4 is an address",
    // Places without a state and a ZIP code, or with a word that is no street.
    "Meet me at 1600 Amphitheatre Parkway",
    "We moved to 12 Grand Street, Brooklyn",
    "3 Big Things, Foo, XX 12345",
    "In 2026 Main Street, Springfield, IL is quiet",
    "Room 12, Floor 3, CA 94043",
  ])("%s", (text) => {
    expect(found(text)).toEqual([]);
  });
});

describe("hrefs", () => {
  it("a phone keeps its + and digits only", () => {
    expect(telHref("+1 (415) 555-0132")).toBe("tel:+14155550132");
    expect(telHref("415.555.0132")).toBe("tel:4155550132");
  });

  it("an address opens Apple Maps on a Mac, a maps page elsewhere", () => {
    expect(mapsHref("1 Infinite Loop, Cupertino, CA 95014", true)).toBe("maps://?q=1%20Infinite%20Loop%2C%20Cupertino%2C%20CA%2095014");
    expect(mapsHref("1 Infinite Loop, Cupertino, CA 95014", false)).toBe(
      "https://www.google.com/maps/search/?api=1&query=1%20Infinite%20Loop%2C%20Cupertino%2C%20CA%2095014",
    );
    expect(found("1 Infinite Loop, Cupertino, CA 95014", false)[0]?.[1]).toMatch(/^https:\/\/www\.google\.com\/maps\/search\//);
  });
});
