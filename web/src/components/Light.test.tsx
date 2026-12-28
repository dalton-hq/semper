import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { Light } from "./Light";
import { LIGHT_STATES } from "../lib/lights";

const WORDS = {
  ran: "reported back",
  working: "working",
  quiet: "ended without a report",
  failed: "failed",
  missed: "missed a deadline",
  needs: "needs you",
} as const;

function shapeOf(container: HTMLElement): Element {
  const shape = container.querySelector("[data-shape]");
  if (!shape) throw new Error("no shape");
  return shape;
}

describe("Light", () => {
  it.each(LIGHT_STATES)("draws %s with its words next to it", (state) => {
    const { container } = render(<Light state={state} />);
    expect(screen.getByText(WORDS[state])).toBeTruthy();
    const shape = shapeOf(container);
    expect(shape.getAttribute("aria-hidden")).toBe("true");
    expect(container.querySelector("[data-state]")?.getAttribute("data-state")).toBe(state);
  });

  it("gives every state a shape of its own, so color is never the only signal", () => {
    const shapes = LIGHT_STATES.map((state) => {
      const { container, unmount } = render(<Light state={state} />);
      const s = shapeOf(container).getAttribute("data-shape");
      unmount();
      return s;
    });
    expect(new Set(shapes).size).toBe(LIGHT_STATES.length);
    expect(shapes).toEqual(["streak", "streak-dot", "streak-hollow", "streak-broken", "ring", "dot-ring"]);
  });

  it("takes other words, and can keep them for screen readers only", () => {
    render(<Light state="ran" label="last run reported back" hideLabel />);
    const words = screen.getByText("last run reported back");
    expect(words.className).toContain("sr-only");
  });
});
