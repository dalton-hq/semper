// The few glyphs where a word cannot do the job: the sidebar toggle, search
// (the jump list), send, the favorite star, the box's mode button, the fold
// on a docked ask, an email draft, attaching a file, a file, making a group,
// and a message's Reply and More (DECISIONS 194).
// Inline, 16 px, drawn in currentColor. No icon library.
//
// The shapes and the weight are Semper's own (DECISIONS 176): a 16 px grid,
// 1.5 px strokes (the needs-you ring's weight, so a glyph and a light are
// drawn with one pen), round caps and joins, 2 px corners, the drawing about
// 13 to 14 px across. Icons.test.tsx checks every glyph.

const STROKE = { stroke: "currentColor", strokeWidth: 1.5, strokeLinecap: "round", strokeLinejoin: "round" } as const;

export function SidebarGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <rect x="1.625" y="2.625" width="12.75" height="10.75" rx="2" {...STROKE} />
      <path d="M6 3v10" {...STROKE} />
    </svg>
  );
}

/** A script of your own, on this computer: a terminal, waiting for a line (DECISIONS 404). */
export function TerminalGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <rect x="1.625" y="2.625" width="12.75" height="10.75" rx="2" {...STROKE} />
      <path d="M4.75 6l2 2-2 2M8.75 10.25h2.5" {...STROKE} />
    </svg>
  );
}

export function SearchGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <circle cx="7" cy="7" r="4.75" {...STROKE} />
      <path d="m10.5 10.5 3.5 3.5" {...STROKE} />
    </svg>
  );
}

export function SendGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <path d="M8 13.25V2.75M3.5 7.25 8 2.75l4.5 4.5" {...STROKE} />
    </svg>
  );
}

/**
 * The favorite star (DECISIONS 114): a tool icon, never a state. Filled when
 * starred, an outline when not, always in currentColor.
 */
export function StarGlyph({ filled }: { filled: boolean }) {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false" data-filled={filled || undefined}>
      <path
        d="M8 1.9l1.83 3.71 4.1.6-2.97 2.89.7 4.08L8 11.25l-3.66 1.93.7-4.08-2.97-2.89 4.1-.6z"
        fill={filled ? "currentColor" : "none"}
        {...STROKE}
      />
    </svg>
  );
}

/** The box's mode button: a slash in a square, like the slash words the menu lists. */
export function ModeGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <rect x="2" y="2" width="12" height="12" rx="2" {...STROKE} />
      <path d="M9.6 5.25 6.4 10.75" {...STROKE} />
    </svg>
  );
}

/** A fold: points down while open (it folds up), and right while folded. */
export function ChevronGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <path d="M4.5 6.25 8 9.75l3.5-3.5" {...STROKE} />
    </svg>
  );
}

/** An email draft: an envelope, beside the word Mail. A tool icon, never a state. */
export function MailGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <rect x="1.75" y="3.25" width="12.5" height="9.5" rx="2" {...STROKE} />
      <path d="m2.5 4.75 5.5 4 5.5-4" {...STROKE} />
    </svg>
  );
}

/** A paired phone in Settings, Devices (DECISIONS 222). A tool icon, never a state. */
export function PhoneGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <rect x="4.25" y="1.75" width="7.5" height="12.5" rx="2" {...STROKE} />
      <path d="M7 12h2" {...STROKE} />
    </svg>
  );
}

/** Attach a file (DECISIONS 133): a paper clip. A tool icon, never a state. */
export function ClipGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <path d="M10.75 5.25 6.1 9.9a1.25 1.25 0 0 0 1.77 1.77l5.3-5.3a2.75 2.75 0 0 0-3.9-3.89l-5.3 5.3a4.25 4.25 0 0 0 6.01 6.01l4.27-4.27" {...STROKE} />
    </svg>
  );
}

/** A file sent with a message: a sheet with a folded corner. A tool icon, never a state. */
export function FileGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <path d="M4.5 1.75h4.75l3.25 3.25v7.25a2 2 0 0 1-2 2h-6a2 2 0 0 1-2-2v-8.5a2 2 0 0 1 2-2z" {...STROKE} />
      <path d="M9.25 1.75V4a1 1 0 0 0 1 1h2.25" {...STROKE} />
    </svg>
  );
}

/** Take one out: a small cross. */
export function CrossGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <path d="m4.75 4.75 6.5 6.5m0-6.5-6.5 6.5" {...STROKE} />
    </svg>
  );
}

/** Make one: a small plus. */
export function PlusGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <path d="M8 3.25v9.5M3.25 8h9.5" {...STROKE} />
    </svg>
  );
}

/** Reply on a message (DECISIONS 194): a curved arrow that turns back, as mail and chat apps draw it. */
export function ReplyGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <path d="M6.25 3.75 2.75 7.25l3.5 3.5" {...STROKE} />
      <path d="M2.75 7.25h6.5a4 4 0 0 1 4 4v1" {...STROKE} />
    </svg>
  );
}

/** More on a message (DECISIONS 194): three dots, for a menu of what else it offers. */
export function MoreGlyph() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" focusable="false">
      <circle cx="3.5" cy="8" r="0.6" fill="currentColor" {...STROKE} />
      <circle cx="8" cy="8" r="0.6" fill="currentColor" {...STROKE} />
      <circle cx="12.5" cy="8" r="0.6" fill="currentColor" {...STROKE} />
    </svg>
  );
}
