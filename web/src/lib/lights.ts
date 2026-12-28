// The six lights of DESIGN 8.2. Every light has a shape of its own and words.

export type LightState = "ran" | "working" | "quiet" | "failed" | "missed" | "needs";

export const LIGHT_STATES: readonly LightState[] = ["ran", "working", "quiet", "failed", "missed", "needs"];

/** The default words next to each light. */
export const LIGHT_WORDS: Record<LightState, string> = {
  ran: "reported back",
  working: "working",
  quiet: "ended without a report",
  failed: "failed",
  missed: "missed a deadline",
  needs: "needs you",
};

/**
 * The shape of each light. The interim system draws every state in black or
 * white (DESIGN 8.3), so the shape alone has to tell them apart:
 * streak (solid bar), streak-dot (bar with a dot ahead: still going),
 * streak-hollow (outlined bar), streak-broken (bar with a break),
 * ring (hollow circle), dot-ring (solid dot inside a ring).
 */
export const LIGHT_SHAPES: Record<LightState, string> = {
  ran: "streak",
  working: "streak-dot",
  quiet: "streak-hollow",
  failed: "streak-broken",
  missed: "ring",
  needs: "dot-ring",
};
