import { describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import { UserText } from "./Cite";

function bubble(text: string): HTMLElement {
  const { container } = render(
    <div className="bubble">
      <UserText text={text} />
    </div>,
  );
  return container.querySelector(".bubble") as HTMLElement;
}

describe("UserText", () => {
  it("shows plain words exactly as written", () => {
    const b = bubble("Raise the limits.\nThen tell me.");
    expect(b.textContent).toBe("Raise the limits.\nThen tell me.");
    expect(b.querySelector("ul, ol, p")).toBeNull();
  });

  it("shows dash lines as a list (DECISIONS 191)", () => {
    const b = bubble('- lets keep to "the first two or three"\n- for the ones with a price ');
    const items = [...b.querySelectorAll("ul.bubble-list > li")].map((li) => li.textContent);
    expect(items).toEqual(['lets keep to "the first two or three"', "for the ones with a price"]);
  });

  it("keeps the words around a list, in order", () => {
    const b = bubble("Plan:\n1. Draft\n2. Send\nThanks");
    expect([...b.children].map((c) => c.tagName)).toEqual(["P", "OL", "P"]);
    expect(b.querySelector("ol")?.getAttribute("start")).toBeNull();
  });

  it("starts a numbered list at its first number", () => {
    const b = bubble("3. Third\n4. Fourth");
    expect(b.querySelector("ol.bubble-list")?.getAttribute("start")).toBe("3");
  });

  it("shows a list inside your words next to a quote", () => {
    const b = bubble("research wrote:\n> both from memory limits\n\n- raise them\n- page me");
    expect(b.querySelector(".bubble-quote")?.textContent).toBe("both from memory limits");
    expect([...b.querySelectorAll("ul.bubble-list > li")].map((li) => li.textContent)).toEqual(["raise them", "page me"]);
  });
});
