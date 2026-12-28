// Cite (DECISIONS 155): select words in an agent's message, Cite, add a
// comment if you like, and the words wait in that agent's composer as a chip
// until the message goes, as quotes before your text.
import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type RefObject } from "react";
import { createPortal } from "react-dom";
import { useNavigate } from "@tanstack/react-router";
import { useSnapshot } from "../lib/data";
import { MAX_CITATIONS, addCitation, citeWords, removeCitation, splitQuotes, useCitations, type Citation, type Part } from "../lib/citations";
import { markCitation, pickedFrom, requestMark, type Picked } from "../lib/citeDom";
import { listBlocks, type ListBlock } from "../lib/lists";
import { AgentMark } from "./AgentMark";
import { CrossGlyph } from "./Icons";

/** The shortcut, as the app writes keys (⇧⌘O for New chat). Gmail and Slack quote with it. */
export const CITE_KEYS = "⇧⌘9";

function isCiteKey(e: globalThis.KeyboardEvent): boolean {
  return (e.metaKey || e.ctrlKey) && e.shiftKey && !e.altKey && (e.code === "Digit9" || e.key === "9" || e.key === "(");
}

interface Spot {
  left: number;
  top: number;
}

const GAP = 6;
const EDGE = 8;

/** Where the selection ends on screen: the end it was made toward. */
function endRect(p: Picked): DOMRect | undefined {
  const rects = typeof p.range.getClientRects === "function" ? [...p.range.getClientRects()].filter((r) => r.width > 0 || r.height > 0) : [];
  if (rects.length > 0) return p.backward ? rects[0] : rects.at(-1);
  return typeof p.el.getBoundingClientRect === "function" ? p.el.getBoundingClientRect() : undefined;
}

/** Below the end of the selection, kept on screen; above it when there is no room below. */
function place(p: Picked, width: number, height: number): Spot {
  const r = endRect(p);
  const vw = window.innerWidth || 1024;
  const vh = window.innerHeight || 768;
  if (!r) return { left: EDGE, top: EDGE };
  const x = p.backward ? r.left : r.right;
  const left = Math.max(EDGE, Math.min(x - width / 2, vw - width - EDGE));
  const below = r.bottom + GAP;
  const top = below + height + EDGE <= vh ? below : Math.max(EDGE, r.top - GAP - height);
  return { left, top };
}

function usePlace(p: Picked | undefined, ref: RefObject<HTMLElement | null>): CSSProperties | undefined {
  const [spot, setSpot] = useState<Spot>();
  useLayoutEffect(() => {
    if (!p) return;
    const update = () => {
      const el = ref.current;
      setSpot(place(p, el?.offsetWidth || 64, el?.offsetHeight || 28));
    };
    update();
    window.addEventListener("resize", update);
    document.addEventListener("scroll", update, true);
    return () => {
      window.removeEventListener("resize", update);
      document.removeEventListener("scroll", update, true);
    };
  }, [p, ref]);
  return spot ? { left: spot.left, top: spot.top } : undefined;
}

interface PopoverProps {
  picked: Picked;
  onCancel: () => void;
  onSave: (comment: string) => void;
}

function CitePopover({ picked, onCancel, onSave }: PopoverProps) {
  const ref = useRef<HTMLDivElement>(null);
  const style = usePlace(picked, ref);
  const [comment, setComment] = useState("");
  const list = useCitations(picked.key);
  const full = list.length >= MAX_CITATIONS && !list.some((c) => c.id === picked.citation.id);
  const id = useId();
  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      onCancel();
    } else if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing && e.target instanceof HTMLTextAreaElement) {
      e.preventDefault();
      if (!full) onSave(comment);
    }
  };
  return (
    <div
      ref={ref}
      className="cite-pop cite-float"
      role="dialog"
      aria-label="Cite the selected words"
      aria-describedby={`${id}-words`}
      style={style}
      data-placed={style ? true : undefined}
      onKeyDown={onKeyDown}
    >
      <p className="cite-pop-words" id={`${id}-words`}>
        {citeWords(picked.citation.text, 90)}
      </p>
      {full ? (
        <p className="cite-pop-full" role="alert">
          A message takes {MAX_CITATIONS} citations at most. Remove one from the box to cite this.
        </p>
      ) : (
        <textarea
          className="cite-pop-field"
          aria-label="Comment"
          placeholder="Add a comment (optional)"
          rows={2}
          maxLength={2000}
          value={comment}
          autoFocus
          onChange={(e) => setComment(e.target.value)}
        />
      )}
      <div className="cite-pop-actions">
        <button type="button" className="button button-quiet" onClick={onCancel} autoFocus={full}>
          Cancel
        </button>
        <button type="button" className="button" disabled={full} onClick={() => onSave(comment)}>
          Save
        </button>
      </div>
    </div>
  );
}

function CiteButton({ picked, onOpen }: { picked: Picked; onOpen: () => void }) {
  const ref = useRef<HTMLButtonElement>(null);
  const style = usePlace(picked, ref);
  return (
    <button
      ref={ref}
      type="button"
      className="cite-button cite-float"
      style={style}
      data-placed={style ? true : undefined}
      aria-label="Cite the selected words"
      aria-keyshortcuts="Meta+Shift+9 Control+Shift+9"
      title={`Cite (${CITE_KEYS})`}
      // Keep the selection: a press would clear it before the click.
      onPointerDown={(e) => e.preventDefault()}
      onMouseDown={(e) => e.preventDefault()}
      onClick={onOpen}
    >
      Cite
    </button>
  );
}

interface LayerProps {
  /** After Save, with the draft the citation went to: the thread focuses its composer. */
  onSaved?: (key: string) => void;
}

/**
 * Watches the page's selection. A selection inside one agent message (an
 * element with data-cite-id, lib/citeDom.ts) shows a quiet Cite button near
 * its end; Cite or ⇧⌘9 opens a small popover for an optional comment; Save
 * adds the words to that agent's draft. Anything else shows nothing.
 */
export function CiteLayer({ onSaved }: LayerProps) {
  const snap = useSnapshot();
  const [picked, setPicked] = useState<Picked>();
  const [open, setOpen] = useState(false);
  const pressing = useRef(false);
  const openRef = useRef(false);
  openRef.current = open;
  const pickedRef = useRef<Picked | undefined>(undefined);
  pickedRef.current = picked;
  const returnTo = useRef<HTMLElement | null>(null);

  const read = useCallback(() => {
    if (openRef.current) return;
    setPicked(pressing.current ? undefined : pickedFrom(document.getSelection()));
  }, []);

  const openPopover = useCallback(() => {
    if (!pickedRef.current) return;
    returnTo.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setOpen(true);
  }, []);

  const close = useCallback(() => {
    setOpen(false);
    setPicked(undefined);
  }, []);

  const cancel = () => {
    close();
    returnTo.current?.focus?.();
  };
  const cancelRef = useRef(cancel);
  cancelRef.current = cancel;

  useEffect(() => {
    const inside = (t: EventTarget | null) => t instanceof Element && t.closest(".cite-float") !== null;
    const onDown = (e: Event) => {
      if (inside(e.target)) return;
      // A press outside the popover closes it, as a click outside a menu does.
      if (openRef.current) close();
      pressing.current = true;
      setPicked(undefined);
    };
    const onUp = () => {
      if (!pressing.current) return;
      pressing.current = false;
      read();
    };
    const onKey = (e: globalThis.KeyboardEvent) => {
      // Escape closes the popover wherever the focus went.
      if (e.key === "Escape" && openRef.current && !e.defaultPrevented) {
        e.preventDefault();
        cancelRef.current();
        return;
      }
      if (!isCiteKey(e) || openRef.current || !pickedRef.current) return;
      e.preventDefault();
      openPopover();
    };
    document.addEventListener("selectionchange", read);
    document.addEventListener("pointerdown", onDown, true);
    document.addEventListener("pointerup", onUp, true);
    document.addEventListener("mousedown", onDown, true);
    document.addEventListener("mouseup", onUp, true);
    window.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("selectionchange", read);
      document.removeEventListener("pointerdown", onDown, true);
      document.removeEventListener("pointerup", onUp, true);
      document.removeEventListener("mousedown", onDown, true);
      document.removeEventListener("mouseup", onUp, true);
      window.removeEventListener("keydown", onKey);
    };
  }, [read, openPopover, close]);


  const save = (comment: string) => {
    if (!picked) return;
    const c = picked.citation;
    // A member's name as Semper knows it now, so the quote says who wrote it.
    const member = c.authorBotKey ? snap.data?.bots.find((b) => b.botKey === c.authorBotKey) : undefined;
    const author = member?.name.trim() || c.author;
    addCitation(picked.key, { ...c, comment: comment.trim(), ...(author ? { author } : {}) });
    document.getSelection()?.removeAllRanges();
    close();
    if (onSaved) onSaved(picked.key);
    else returnTo.current?.focus?.();
  };

  return createPortal(
    <>
      {picked && !open ? <CiteButton picked={picked} onOpen={openPopover} /> : null}
      {picked && open ? <CitePopover picked={picked} onCancel={cancel} onSave={save} /> : null}
      <span className="sr-only" role="status">
        {picked && !open ? `Cite the selected words with ${CITE_KEYS}.` : ""}
      </span>
    </>,
    document.body,
  );
}

/** Shows a citation's words in the thread: marks them, or opens the thread at their run first. */
function useShowCitation(): (c: Citation) => void {
  const navigate = useNavigate();
  return useCallback(
    (c: Citation) => {
      if (markCitation(c) || !c.runId) return;
      requestMark(c);
      void navigate({ to: "/run/$runId", params: { runId: c.runId } });
    },
    [navigate],
  );
}

/**
 * The citations waiting in a draft, as chips above the text field: the
 * first words, who wrote them in a group chat, the comment, and Remove.
 * A chip shows its words in the thread. Words handed over from another agent
 * (DECISIONS 210) say where they came from, and show them there.
 */
export function CitationTray({ draftKey, citations }: { draftKey: string; citations: readonly Citation[] }) {
  const snap = useSnapshot();
  const show = useShowCitation();
  const roster = snap.data?.bots ?? [];
  return (
    <ul className="cite-tray" aria-label="Cited in this message">
      {citations.map((c) => {
        const words = citeWords(c.text, 48);
        const markKey = c.from?.botKey ?? c.authorBotKey;
        const bot = markKey ? roster.find((b) => b.botKey === markKey) : undefined;
        const who = c.from ? c.from.line : bot?.name.trim() || c.author;
        const where = c.from ? "Show where it came from" : "Show in the thread";
        return (
          <li key={c.id} className="cite-chip" data-from={c.from ? true : undefined}>
            <button
              type="button"
              className="cite-chip-show"
              aria-label={`${where}: ${who ? `${who}, ` : ""}${words}${c.comment ? `. Your comment: ${c.comment}` : ""}`}
              title={citeWords(c.text, 240)}
              onClick={() => show(c)}
            >
              {who ? (
                <span className="cite-chip-who">
                  {bot ? <AgentMark bot={bot} /> : null}
                  <span>{who}</span>
                </span>
              ) : null}
              <span className="cite-chip-words">{words}</span>
              {c.comment ? <span className="cite-chip-comment">{c.comment}</span> : null}
            </button>
            <button type="button" className="cite-chip-remove" aria-label={`Remove the citation ${words}`} onClick={() => removeCitation(draftKey, c.id)}>
              <CrossGlyph />
            </button>
          </li>
        );
      })}
    </ul>
  );
}

/**
 * Your message's words in its bubble: a quote you sent shows as a quote, and
 * the lines of a list as a list (DECISIONS 191). Nothing else is read as markdown.
 */
export function UserText({ text }: { text: string }) {
  const parts = splitQuotes(text).flatMap((p): (Part | ListBlock)[] => (p.kind === "quote" ? [p] : listBlocks(p.text)));
  if (parts.length === 1 && parts[0]!.kind === "text") return <>{text}</>;
  return (
    <>
      {parts.map((p, i) => {
        if (p.kind === "quote") {
          return (
            <blockquote key={i} className="bubble-quote">
              {p.text}
            </blockquote>
          );
        }
        if (p.kind === "list") {
          const items = p.items.map((item, j) => <li key={j}>{item}</li>);
          return p.ordered ? (
            <ol key={i} className="bubble-list" start={p.start === 1 ? undefined : p.start}>
              {items}
            </ol>
          ) : (
            <ul key={i} className="bubble-list">
              {items}
            </ul>
          );
        }
        return (
          <p key={i} className="bubble-text">
            {p.text}
          </p>
        );
      })}
    </>
  );
}
