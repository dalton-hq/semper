import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { DraftSchema } from "../gen/semper/v1/semper_pb";
import { draftProblem, editOf, isEdited, isEmailAddress, onScreen, splitAddresses } from "./email";

const draft = create(DraftSchema, {
  platform: "email",
  from: "robin@example.com",
  to: ["dana.lee@example.org"],
  cc: [],
  subject: "Re: Follow up from the meetup",
  body: "Hi Dana,\nThanks for the chat.",
  signature: "Best Regards,\nRobin Hale",
});

describe("isEmailAddress", () => {
  it("takes a plain address, as Grok Bot's app does, and nothing with a name or a space", () => {
    for (const ok of ["dana.lee@example.org", "a+tag@sub.example.co.uk", "user@bücher.de", "user@xn--bcher-kva.de"]) {
      expect(isEmailAddress(ok), ok).toBe(true);
    }
    for (const bad of ["dana@", "@example.com", "dana", "dana@example", "dana@example.c", "dana@-x.com", "da na@example.com", "Dana <dana@example.com>", "a@@b.com", "dana@example..com", "dana\u200e@example.com", `${"a".repeat(250)}@ab.com`]) {
      expect(isEmailAddress(bad), bad).toBe(false);
    }
  });
});

describe("splitAddresses", () => {
  it("splits on commas, trims, and drops the empty ones", () => {
    expect(splitAddresses(" a@x.com, ,b@y.com ,")).toEqual(["a@x.com", "b@y.com"]);
    expect(splitAddresses("")).toEqual([]);
  });
});

describe("An email on screen", () => {
  it("is the draft until you change a field, and an edit only when a field differs", () => {
    expect(onScreen(draft, undefined)).toEqual({ from: "robin@example.com", to: "dana.lee@example.org", cc: "", subject: "Re: Follow up from the meetup", body: "Hi Dana,\nThanks for the chat." });
    expect(isEdited(draft, undefined)).toBe(false);
    expect(isEdited(draft, { hash: "v1", fields: { subject: "Re: Follow up from the meetup" } })).toBe(false);
    expect(isEdited(draft, { hash: "v1", fields: { cc: "sam@example.org" } })).toBe(true);
  });

  it("goes out whole: every field as it stands, addresses split", () => {
    const edits = { hash: "v1", fields: { cc: "sam@example.org, ", body: "Hi Dana,\nGreat to meet you." } };
    expect(editOf(draft, edits)).toEqual({
      from: "robin@example.com",
      to: ["dana.lee@example.org"],
      cc: ["sam@example.org"],
      subject: "Re: Follow up from the meetup",
      body: "Hi Dana,\nGreat to meet you.",
    });
  });

  it("says what stops a send, one plain sentence, only once you edited it", () => {
    const problem = (fields: Record<string, string>) => draftProblem(draft, { hash: "v1", fields });
    expect(draftProblem(draft, undefined)).toBe("");
    expect(problem({ to: "" })).toBe("Add at least one address in To.");
    expect(problem({ to: "dana@" })).toBe('"dana@" is not an email address.');
    expect(problem({ cc: "lee at example.com" })).toBe('"lee at example.com" is not an email address.');
    expect(problem({ body: "  \n" })).toBe("Write something in the message.");
    expect(problem({ cc: "lee@example.com" })).toBe("");
  });
});
