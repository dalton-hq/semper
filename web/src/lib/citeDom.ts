// Where citations meet the page (DECISIONS 155): an agent's message says it
// can be cited with data attributes, a selection inside one message becomes a
// citation, and a citation finds and marks its words again.
import type { Citation } from "./citations";

/** What a citable message says about itself. */
export interface CiteSource {
  /** "m:<entry id>", or "r:<run id>" for a run's report. */
  id: string;
  /** The draft the citation goes to: the thread's agent or group chat. */
  key: string;
  runId: string;
  /** A group chat member's name and agent, as the message carries them. */
  author?: string;
  authorBotKey?: string;
}

/** The attributes that make an element a citable message. Nothing for none. */
export function citeAttrs(src: CiteSource | undefined): Record<string, string> {
  if (!src) return {};
  const out: Record<string, string> = { "data-cite-id": src.id, "data-cite-key": src.key, "data-cite-run": src.runId };
  if (src.author) out["data-cite-author"] = src.author;
  if (src.authorBotKey) out["data-cite-author-key"] = src.authorBotKey;
  return out;
}

function sourceOf(node: Node | null): HTMLElement | null {
  const el = node instanceof Element ? node : (node?.parentElement ?? null);
  return el?.closest<HTMLElement>("[data-cite-id]") ?? null;
}

/** A selection that can be cited: the draft it goes to, the citation without its comment, and where it is. */
export interface Picked {
  key: string;
  citation: Citation;
  range: Range;
  el: HTMLElement;
  /** The end the selection was made toward: where the Cite button goes. */
  backward: boolean;
}

/** Text length from the start of `el` to a point in it, counted in its text nodes. */
function offsetIn(el: HTMLElement, node: Node, offset: number): number {
  const r = el.ownerDocument.createRange();
  r.selectNodeContents(el);
  r.setEnd(node, offset);
  return r.toString().length;
}

/** The part of `range` inside `node`, as text. */
function textWithin(range: Range, node: Element): string {
  const r = node.ownerDocument.createRange();
  r.selectNodeContents(node);
  if (range.compareBoundaryPoints(Range.START_TO_START, r) > 0) r.setStart(range.startContainer, range.startOffset);
  if (range.compareBoundaryPoints(Range.END_TO_END, r) < 0) r.setEnd(range.endContainer, range.endOffset);
  return r.toString();
}

/** Words of another message in `part`: another agent message's, or your own. Times and names around a message are not words of one. */
function crossesAnother(part: Range, el: HTMLElement): boolean {
  const doc = el.ownerDocument;
  return [...doc.querySelectorAll("[data-cite-id], .bubble")].some((m) => m !== el && !el.contains(m) && part.intersectsNode(m) && textWithin(part, m).trim() !== "");
}

/**
 * The selection as a citation, when its words lie inside one agent message.
 * A selection that runs on past the message without taking words of another
 * (a triple-click ends at the start of the next block) is cut to the
 * message; one that takes words of two messages, or of your own, is none.
 */
export function pickedFrom(sel: Selection | null): Picked | undefined {
  if (!sel || sel.rangeCount === 0 || sel.isCollapsed) return undefined;
  const range = sel.getRangeAt(0).cloneRange();
  const el = sourceOf(range.startContainer) ?? sourceOf(range.endContainer);
  if (!el) return undefined;
  const doc = el.ownerDocument;
  let cut = false;
  if (!el.contains(range.startContainer)) {
    const head = doc.createRange();
    head.setStart(range.startContainer, range.startOffset);
    head.setEnd(el, 0);
    if (crossesAnother(head, el)) return undefined;
    range.setStart(el, 0);
    cut = true;
  }
  if (!el.contains(range.endContainer)) {
    const tail = doc.createRange();
    tail.setStart(el, el.childNodes.length);
    tail.setEnd(range.endContainer, range.endOffset);
    if (crossesAnother(tail, el)) return undefined;
    range.setEnd(el, el.childNodes.length);
    cut = true;
  }
  // The selection's own words keep its line breaks; a cut one is read from the message's text.
  const text = (cut ? range.toString() : sel.toString()).trim();
  if (!text) return undefined;
  const start = offsetIn(el, range.startContainer, range.startOffset);
  const end = start + range.toString().length;
  const d = el.dataset;
  const source = d.citeId ?? "";
  // Made toward its start: the focus comes before the anchor.
  const way = doc.createRange();
  if (sel.anchorNode && sel.focusNode) {
    way.setStart(sel.anchorNode, sel.anchorOffset);
    way.setEnd(sel.focusNode, sel.focusOffset);
  }
  const backward = way.collapsed && !(sel.anchorNode === sel.focusNode && sel.anchorOffset === sel.focusOffset);
  return {
    key: d.citeKey ?? "",
    el,
    range,
    backward,
    citation: {
      id: `${source}@${start}-${end}`,
      source,
      runId: d.citeRun ?? "",
      text,
      comment: "",
      ...(d.citeAuthor ? { author: d.citeAuthor } : {}),
      ...(d.citeAuthorKey ? { authorBotKey: d.citeAuthorKey } : {}),
      start,
      end,
    },
  };
}

/** The element of a cited message, when it is on the page. */
export function citedElement(source: string, root: ParentNode = document): HTMLElement | undefined {
  return [...root.querySelectorAll<HTMLElement>("[data-cite-id]")].find((e) => e.dataset.citeId === source);
}

/** The range of text-node characters [start, end) in `el`; undefined when the text is shorter. */
export function rangeIn(el: HTMLElement, start: number, end: number): Range | undefined {
  const doc = el.ownerDocument;
  const walk = doc.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  const r = doc.createRange();
  let at = 0;
  let started = false;
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    const len = (n as Text).data.length;
    if (!started && start <= at + len) {
      r.setStart(n, start - at);
      started = true;
    }
    if (started && end <= at + len) {
      r.setEnd(n, end - at);
      return r;
    }
    at += len;
  }
  return undefined;
}

const squash = (s: string) => s.replace(/\s+/g, "");

const MARK_MS = 2_400;
let unmark: (() => void) | undefined;

interface HighlightRegistryLike {
  set: (name: string, h: unknown) => void;
  delete: (name: string) => void;
}

/**
 * Brings a cited message into view and marks its words for a moment: the
 * words themselves where the browser can mark a range (CSS highlights) and
 * they are still where they were, else the whole message. False when the
 * message is not on the page.
 */
export function markCitation(c: Citation): boolean {
  const el = citedElement(c.source);
  if (!el) return false;
  unmark?.();
  el.scrollIntoView?.({ block: "center" });
  const range = rangeIn(el, c.start, c.end);
  const exact = range !== undefined && squash(range.toString()) === squash(c.text);
  const registry = (globalThis.CSS as unknown as { highlights?: HighlightRegistryLike } | undefined)?.highlights;
  const HighlightCtor = (globalThis as unknown as { Highlight?: new (...r: Range[]) => unknown }).Highlight;
  const words = exact && registry !== undefined && HighlightCtor !== undefined;
  if (words) registry.set("semper-cite", new HighlightCtor(range));
  el.setAttribute("data-cite-marked", words ? "words" : "message");
  const t = setTimeout(() => unmark?.(), MARK_MS);
  unmark = () => {
    clearTimeout(t);
    if (words) registry.delete("semper-cite");
    el.removeAttribute("data-cite-marked");
    unmark = undefined;
  };
  return true;
}

let pending: Citation | undefined;

/** Marks it once its message is on the page: the thread calls flushMark as it loads. */
export function requestMark(c: Citation): void {
  pending = c;
}

/** Marks the waiting citation if its message is on the page now. */
export function flushMark(): void {
  if (pending && markCitation(pending)) pending = undefined;
}
