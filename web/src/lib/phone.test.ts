import { describe, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import { forgetWhenUnpaired, linkToken, LINK_TOKEN_HEADER } from "./phone";

type Next = Parameters<ReturnType<typeof linkToken>>[0];

function run(interceptor: ReturnType<typeof linkToken>, next: Next) {
  const req = { header: new Headers() } as unknown as Parameters<Next>[0];
  return { req, call: interceptor(next)(req) };
}

describe("the phone's calls through the mirror", () => {
  it("carry this launch's key", async () => {
    const next = vi.fn(async () => ({}) as Awaited<ReturnType<Next>>);
    const { req, call } = run(linkToken("k1"), next as unknown as Next);
    await call;
    expect(req.header.get(LINK_TOKEN_HEADER)).toBe("k1");
  });

  it("forget the pairing once when the computer says this phone was unpaired, and only then", async () => {
    const onUnpaired = vi.fn();
    const forget = forgetWhenUnpaired(onUnpaired);
    const unpaired = new ConnectError("This device was unpaired. Pair it again from the computer.", Code.PermissionDenied, new Headers({ "Semper-Device": "unpaired" }));
    const elsewhere = new ConnectError("Do this on the computer that runs Semper.", Code.PermissionDenied);

    const other = run(forget, (async () => {
      throw elsewhere;
    }) as unknown as Next);
    await expect(other.call).rejects.toBe(elsewhere);
    expect(onUnpaired).not.toHaveBeenCalled();

    for (let i = 0; i < 2; i++) {
      const gone = run(forget, (async () => {
        throw unpaired;
      }) as unknown as Next);
      await expect(gone.call).rejects.toBe(unpaired);
    }
    expect(onUnpaired).toHaveBeenCalledTimes(1);
  });
});
