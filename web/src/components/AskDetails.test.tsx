import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DetailSchema } from "../gen/semper/v1/semper_pb";
import { AskDetails } from "./AskDetails";

const what = [create(DetailSchema, { key: "what", value: "To: dana@example.com\n\nHi Dana" })];

/** The page's layout, which the test's browser does not do: how tall the text is, and how much of it shows. */
function layout(text: number, shown: number) {
  vi.spyOn(Element.prototype, "scrollHeight", "get").mockReturnValue(text);
  vi.spyOn(Element.prototype, "clientHeight", "get").mockReturnValue(shown);
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("what an approval would do", () => {
  it("says when there is more than fits, and shows it all on a click", () => {
    layout(900, 320);
    const { container } = render(<AskDetails details={what} />);
    const box = container.querySelector(".ask-details")!;
    expect(box.hasAttribute("data-all")).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "There is more. Show all of it" }));
    expect(box.hasAttribute("data-all")).toBe(true);
    expect(screen.queryByRole("button")).toBeNull();
    expect(box.textContent).toContain("Hi Dana");
  });

  it("says nothing when it all shows", () => {
    layout(120, 120);
    render(<AskDetails details={what} />);
    expect(screen.queryByRole("button")).toBeNull();
  });
});
