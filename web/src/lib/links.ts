// Links as Semper shows them (DESIGN 7.3): the real host, without a leading
// "www.", and a readable name from the path. Pure.

/** The URL's host, or "" when it is not a URL. */
export function hostOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return "";
  }
}

/** The host as shown: only a leading "www." goes, the rest is always there. */
export function shownHost(url: string): string {
  return hostOf(url).replace(/^www\./i, "");
}

/**
 * The web address a browser opens for a link's href, or "" when it opens none
 * (a mail address, a phone, a page of Semper's own). A browser takes
 * "//hub.com" and "https:hub.com" for web addresses too, so they count.
 */
export function webAddress(href: string): string {
  if (/^https?:\/\//i.test(href)) return href;
  const own = "http://semper.invalid";
  for (const base of [undefined, own]) {
    try {
      const u = new URL(href, base);
      return (u.protocol === "https:" || u.protocol === "http:") && u.origin !== own ? u.href : "";
    } catch {
      // Not an address on its own: read it as the page would.
    }
  }
  return "";
}

/**
 * True when a link's words already say where it goes: they are its address,
 * and their whole host is the link's own, a leading "www." aside. Words that
 * only contain the host, with others beside it, a name before an "@" or a
 * character nobody sees, do not count: the real host then shows after them.
 */
export function saysHost(words: string, url: string): boolean {
  const host = shownHost(url).toLowerCase();
  if (host === "" || /[\s\p{C}]/u.test(words)) return false;
  const said = words.replace(/^https?:\/\//i, "").split(/[/?#]/, 1)[0] ?? "";
  return said.replace(/^www\./i, "").toLowerCase() === host;
}

/** The same address with or without a trailing slash. */
export function sameUrl(url: string): string {
  return url.replace(/\/+$/, "");
}

/** "https://github.com/example/site/pull/142/" as "example/site/pull/142"; "" when it has no path. */
export function pathWords(url: string): string {
  let path = "";
  try {
    const u = new URL(url);
    path = `${u.pathname}${u.search}`;
  } catch {
    return "";
  }
  path = path.replace(/^\/+|\/+$/g, "");
  try {
    return decodeURI(path);
  } catch {
    return path;
  }
}
