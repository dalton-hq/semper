import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { DraftSchema } from "../gen/semper/v1/semper_pb";
import { editDraft, getDraftEdits } from "../lib/draftEdits";
import { DraftCard } from "./AskCard";

const email = create(DraftSchema, {
  platform: "email",
  from: "robin@example.com",
  fromChoices: ["robin@example.com", "team@example.com"],
  to: ["dana.lee@example.org"],
  subject: "Re: Follow up from the meetup",
  body: "Hi Dana,",
  signature: "Best Regards,\nRobin Hale\n<b>not a tag</b>",
});

describe("DraftCard", () => {
  it("offers every address Grok Bot verified as From, and keeps your pick as an edit", () => {
    render(<DraftCard draft={email} sendable provider="Grok Bot" edit={{ interruptId: "i1", hash: "v1", locked: false }} />);
    const from = screen.getByLabelText("From") as HTMLSelectElement;
    expect([...from.options].map((o) => o.value)).toEqual(["robin@example.com", "team@example.com"]);
    fireEvent.change(from, { target: { value: "team@example.com" } });
    expect(getDraftEdits("i1")?.fields.from).toBe("team@example.com");
    expect(screen.getByText("Edited")).toBeTruthy();
  });

  it("shows the signature as text, whatever it holds", () => {
    render(<DraftCard draft={email} sendable provider="Grok Bot" edit={{ interruptId: "i2", hash: "v1", locked: false }} />);
    const sig = screen.getByRole("group", { name: "Signature" });
    expect(sig.textContent).toBe("Best Regards,\nRobin Hale\n<b>not a tag</b>");
    expect(sig.querySelector("b")).toBeNull();
  });

  it("says so when Grok Bot changed the draft after you edited it", () => {
    editDraft("i3", "v1", "body", "Hi Dana, great to meet you.");
    render(<DraftCard draft={email} sendable provider="Grok Bot" edit={{ interruptId: "i3", hash: "v2", locked: false }} />);
    expect(screen.getByText("Grok Bot changed this draft after you edited it. Undo edits to see its new version.")).toBeTruthy();
  });

  it("shows a draft Semper cannot send, or one that is not an email, as text only", () => {
    const slack = create(DraftSchema, { platform: "slack", to: ["#team"], body: "Notes are up." });
    const { container } = render(<DraftCard draft={slack} sendable={false} provider="Grok Bot" />);
    const card = within(container).getByRole("group", { name: "The draft" });
    expect(within(card).getByText("Slack")).toBeTruthy();
    expect(within(card).getByText("#team")).toBeTruthy();
    expect(within(card).queryByRole("textbox")).toBeNull();
    expect(within(card).queryByText("Send sends what you see here.")).toBeNull();
  });

  it("while your answer waits: shown, not changed, and no Undo edits", () => {
    editDraft("i4", "v1", "cc", "sam@example.org");
    render(<DraftCard draft={email} sendable provider="Grok Bot" edit={{ interruptId: "i4", hash: "v1", locked: true }} />);
    expect((screen.getByRole("textbox", { name: "Cc" }) as HTMLInputElement).disabled).toBe(true);
    expect(screen.getByText("Edited")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Undo edits" })).toBeNull();
  });
});
