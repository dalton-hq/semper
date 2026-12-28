import type { ReactNode } from "react";

/** A key hint, like "A" next to Approve. */
export function Kbd({ children }: { children: ReactNode }) {
  return <kbd className="kbd">{children}</kbd>;
}
