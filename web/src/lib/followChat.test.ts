import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { renderHook } from "@testing-library/react";
import { ChatKind, ChatSchema, type Chat } from "../gen/semper/v1/semper_pb";
import { useFollowNewChat } from "./followChat";

const chat = (id: string, kind = ChatKind.CHAT) => create(ChatSchema, { botKey: "semper:b1", id, kind });
const old = chat("old");

beforeEach(() => void vi.useFakeTimers({ now: new Date("2026-12-27T09:00:00Z") }));
afterEach(() => void vi.useRealTimers());

function follow(first: { on?: boolean; sending: boolean; chats: Chat[] }) {
  const open = vi.fn();
  const { rerender } = renderHook((p: { on?: boolean; sending: boolean; chats: Chat[] }) => useFollowNewChat(p.on ?? true, p.sending, p.chats, open), { initialProps: first });
  return { open, rerender };
}

describe("words written on a bot's page (DECISIONS 352)", () => {
  it("open the chat they started, once, also when it comes after they left", () => {
    const { open, rerender } = follow({ sending: false, chats: [old] });
    rerender({ sending: true, chats: [old] });
    rerender({ sending: false, chats: [old] });
    expect(open).not.toHaveBeenCalled();
    rerender({ sending: false, chats: [chat("new"), old] });
    rerender({ sending: false, chats: [chat("later"), chat("new"), old] });
    expect(open.mock.calls).toEqual([["new"]]);
  });

  it("do not move the page for a chat that was there, a scheduled job, or one that nobody here started", () => {
    const { open, rerender } = follow({ sending: false, chats: [old] });
    rerender({ sending: false, chats: [chat("elsewhere"), old] });
    rerender({ sending: true, chats: [chat("elsewhere"), old] });
    rerender({ sending: false, chats: [chat("job", ChatKind.JOB), chat("elsewhere"), old] });
    vi.advanceTimersByTime(31_000);
    rerender({ sending: false, chats: [chat("much later"), chat("elsewhere"), old] });
    expect(open).not.toHaveBeenCalled();
  });

  it("do not move a page where you do something else", () => {
    const { open, rerender } = follow({ sending: true, chats: [old] });
    rerender({ on: false, sending: false, chats: [chat("new"), old] });
    rerender({ on: true, sending: false, chats: [chat("new"), old] });
    expect(open).not.toHaveBeenCalled();
  });
});
