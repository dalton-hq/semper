import { useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import type { Message } from "../gen/semper/v1/semper_pb";
import { MAX_CITATIONS, addCitation, useCitations } from "../lib/citations";
import { citedElement, type CiteSource } from "../lib/citeDom";
import { useSnapshot } from "../lib/data";
import { handoffFor, providerOf, workspaceOf } from "../lib/handoff";
import { copyText } from "../lib/clipboard";
import { setReplyTo } from "../lib/replies";
import type { SendSource } from "../lib/sendTo";
import { MoreGlyph, ReplyGlyph } from "./Icons";
import { SendToDialog } from "./SendTo";
import { COMPOSER_ID } from "./Thread";

interface Props {
  m: Message;
  runId: string;
  /** This thread's agent. */
  botKey: string;
  /** The draft Reply and Cite go to, when it is not the agent's own: its chat's (DECISIONS 334). */
  boxKey?: string;
  botName: string;
  /** Who wrote it, as Reply says it: "you", the member in a group chat, or the agent. */
  author: string;
  /** The agent can get a message here. */
  canReply: boolean;
  /** A message you sent. */
  mine?: boolean;
  /** An agent's message: its words can be cited (DECISIONS 155). */
  cite?: CiteSource;
  /** An agent that reports to Semper: its id in Grok Bot, for Open in Grok Bot. */
  appBotId?: string;
  /** An agent's message: Send to… hands it to another agent (DECISIONS 210). */
  sendTo?: SendSource;
}

interface Item {
  label: string;
  /** A link: Open in the provider. */
  href?: string;
  run?: () => void;
  disabled?: string;
}

/**
 * A message's actions (DECISIONS 194): on hover or keyboard focus, a small
 * group beside it, Reply (a curved back arrow) and More ("..."), each a
 * rounded square with a soft fill; on a touch screen, under the message.
 * More opens a menu of what else the message offers: Cite and Send to… (an
 * agent's words only), Copy text, and Open in the provider where it has a link.
 */
export function MessageActions({ m, runId, botKey, boxKey = botKey, botName, author, canReply, mine = false, cite, appBotId, sendTo }: Props) {
  const snap = useSnapshot();
  const cites = useCitations(boxKey);
  const [open, setOpen] = useState(false);
  const [handing, setHanding] = useState(false);
  const [at, setAt] = useState(0);
  const menuId = useId();
  const group = useRef<HTMLDivElement>(null);
  const moreRef = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);

  const words = m.text.trim();
  const reply = canReply && m.entryId !== "" && words !== "";
  const provider = providerOf(botKey);
  const handoff = m.entryId ? handoffFor(botKey, botName, m.entryId, workspaceOf(snap.data?.providers, provider), appBotId) : undefined;

  const close = (back: boolean) => {
    setOpen(false);
    if (back) moreRef.current?.focus();
  };

  const items: Item[] = [];
  if (cite && words) {
    items.push({
      label: "Cite",
      disabled: cites.length >= MAX_CITATIONS ? `A message takes ${MAX_CITATIONS} quotes at most.` : undefined,
      run: () => {
        citeAll(cite, m.text, snap.data?.bots);
        close(false);
        document.getElementById(COMPOSER_ID)?.focus();
      },
    });
  }
  if (sendTo && words) {
    items.push({
      label: "Send to…",
      run: () => {
        close(false);
        setHanding(true);
      },
    });
  }
  if (words) {
    items.push({
      label: "Copy text",
      run: () => {
        void copyText(m.text);
        close(true);
      },
    });
  }
  if (handoff?.href) items.push({ label: handoff.label, href: handoff.href });

  // Opening the menu puts the focus on an item, as a menu button does.
  useEffect(() => {
    if (!open) return;
    menu.current?.querySelectorAll<HTMLElement>("[role=menuitem]")[at]?.focus();
  }, [open, at]);

  // A press outside the group closes the menu, as a click outside a menu does.
  useEffect(() => {
    if (!open) return;
    const onDown = (e: Event) => {
      if (e.target instanceof Node && group.current?.contains(e.target)) return;
      setOpen(false);
    };
    document.addEventListener("pointerdown", onDown, true);
    document.addEventListener("mousedown", onDown, true);
    return () => {
      document.removeEventListener("pointerdown", onDown, true);
      document.removeEventListener("mousedown", onDown, true);
    };
  }, [open]);

  if (!reply && items.length === 0) return null;
  const dialog = handing && sendTo ? <SendToDialog source={sendTo} onClose={() => {
    setHanding(false);
    moreRef.current?.focus();
  }} /> : null;

  const openAt = (i: number) => {
    setAt((i + items.length) % items.length);
    setOpen(true);
  };

  const onMoreKey = (e: KeyboardEvent<HTMLButtonElement>) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      openAt(e.key === "ArrowDown" ? 0 : -1);
    }
  };

  const onMenuKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const moves: Record<string, number> = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: items.length - 1 };
    if (e.key in moves) {
      e.preventDefault();
      setAt((moves[e.key]! + items.length) % items.length);
    } else if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      close(true);
    } else if (e.key === "Tab") {
      setOpen(false);
    }
  };

  return (
    <div className="msg-actions" role="group" aria-label="Message actions" ref={group} data-open={open || undefined}>
      {reply ? (
        <button
          type="button"
          className="msg-action"
          aria-label="Reply"
          title="Reply"
          onClick={() => {
            setReplyTo(boxKey, { entryId: m.entryId, runId, text: m.text, author, authorBotKey: m.authorBotKey || undefined, ...(mine ? { mine } : {}) });
            document.getElementById(COMPOSER_ID)?.focus();
          }}
        >
          <ReplyGlyph />
        </button>
      ) : null}
      {items.length > 0 ? (
        <button
          ref={moreRef}
          type="button"
          className="msg-action"
          aria-label="More"
          title="More"
          aria-haspopup="menu"
          aria-expanded={open}
          aria-controls={open ? menuId : undefined}
          onClick={() => (open ? close(false) : openAt(0))}
          onKeyDown={onMoreKey}
        >
          <MoreGlyph />
        </button>
      ) : null}
      {open ? (
        <div className="msg-menu" role="menu" id={menuId} aria-label="More actions" ref={menu} onKeyDown={onMenuKey}>
          {items.map((it, i) => {
            const focus = () => setAt(i);
            if (it.href) {
              const outside = it.href.startsWith("https://");
              return (
                <a
                  key={it.label}
                  role="menuitem"
                  tabIndex={-1}
                  className="msg-menu-item"
                  href={it.href}
                  target={outside ? "_blank" : undefined}
                  rel={outside ? "noopener noreferrer" : undefined}
                  onFocus={focus}
                  onClick={() => close(false)}
                >
                  {it.label}
                </a>
              );
            }
            return (
              <button
                key={it.label}
                type="button"
                role="menuitem"
                tabIndex={-1}
                className="msg-menu-item"
                aria-disabled={it.disabled ? true : undefined}
                title={it.disabled}
                onFocus={focus}
                onClick={() => (it.disabled ? undefined : it.run?.())}
              >
                {it.label}
              </button>
            );
          })}
        </div>
      ) : null}
      {dialog}
    </div>
  );
}

/**
 * The whole message as a citation, as if every word of it were selected:
 * its words as the page shows them, so the chip marks them again.
 */
function citeAll(src: CiteSource, text: string, bots: readonly { botKey: string; name: string }[] | undefined): void {
  const el = citedElement(src.id);
  const full = el?.textContent ?? "";
  const start = full.length - full.trimStart().length;
  const end = full.trimEnd().length;
  const words = el && end > start ? full.slice(start, end) : text.trim();
  const member = src.authorBotKey ? bots?.find((b) => b.botKey === src.authorBotKey) : undefined;
  const author = member?.name.trim() || src.author;
  addCitation(src.key, {
    id: `${src.id}@${el ? start : 0}-${el ? end : 0}`,
    source: src.id,
    runId: src.runId,
    text: words,
    comment: "",
    ...(author ? { author } : {}),
    ...(src.authorBotKey ? { authorBotKey: src.authorBotKey } : {}),
    start: el ? start : 0,
    end: el ? end : 0,
  });
}
