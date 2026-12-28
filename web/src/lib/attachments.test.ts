import { afterEach, describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { AttachmentLimitsSchema, AttachmentSchema } from "../gen/semper/v1/semper_pb";
import {
  addFiles,
  attachmentSrc,
  checkAdding,
  getFiles,
  limitsWords,
  pastedName,
  readyAttachments,
  rememberPreview,
  resetFiles,
  restoreFiles,
  sizeWords,
} from "./attachments";

afterEach(() => resetFiles());

describe("words", () => {
  it("says sizes in the daemon's binary units, so the caps read whole", () => {
    expect(sizeWords(12)).toBe("12 bytes");
    expect(sizeWords(2048)).toBe("2 KB");
    expect(sizeWords(3_500_000)).toBe("3.3 MB");
    expect(sizeWords(4 * 1024 * 1024)).toBe("4 MB");
    expect(sizeWords(20 * 1024 * 1024)).toBe("20 MB");
    expect(sizeWords(3_932_160n)).toBe("3.8 MB");
  });

  it("names a pasted screenshot by when it was taken, as macOS does", () => {
    const at = new Date(2026, 10, 16, 9, 12, 5);
    expect(pastedName("image.png", "image/png", at)).toBe("Screenshot 2026-11-16 at 09.12.05.png");
    expect(pastedName("", "image/jpeg", at)).toBe("Screenshot 2026-11-16 at 09.12.05.jpg");
    expect(pastedName("Q3 plan.pdf", "application/pdf", at)).toBe("Q3 plan.pdf");
    expect(pastedName("Screen Shot.png", "image/png", at)).toBe("Screen Shot.png");
  });
});

describe("checkAdding", () => {
  const f = (name: string, size: number, type: string) => ({ name, size, type });
  it("takes what Semper keeps and refuses the rest in one sentence", () => {
    expect(checkAdding([], [f("a.png", 10, "image/png"), f("r.pdf", 10, "application/pdf"), f("n.md", 3, "")])).toBe("");
    expect(checkAdding([], [f("page.html", 10, "text/html")])).toMatch(/^Semper cannot send page\.html\. Semper takes images/);
    expect(checkAdding([], [f("logo.svg", 10, "image/svg+xml")])).toMatch(/^Semper cannot send logo\.svg/);
    expect(checkAdding([], [f("a.zip", 10, "application/zip")])).toMatch(/^Semper cannot send a\.zip/);
    expect(checkAdding([], [f("big.png", 21 * 1024 * 1024, "image/png")])).toBe("big.png is over 20 MB, the most Semper takes for one file.");
    expect(checkAdding([], [f("empty.txt", 0, "text/plain")])).toBe("empty.txt is empty.");
    expect(checkAdding([], Array.from({ length: 11 }, (_, i) => f(`${i}.png`, 1, "image/png")))).toBe("Semper sends at most 10 files with one message.");
    expect(checkAdding([], [f("a.pdf", 13 * 1024 * 1024, "application/pdf"), f("b.pdf", 13 * 1024 * 1024, "application/pdf")])).toBe(
      "These files add up to 26 MB; Semper sends up to 25 MB with one message.",
    );
  });
});

describe("limitsWords", () => {
  const claude = create(AttachmentLimitsSchema, {
    images: true,
    files: true,
    maxFiles: 10,
    maxImageBytes: 3_932_160n,
    maxFileBytes: 10n * 1024n * 1024n,
    maxTotalBytes: 20n * 1024n * 1024n,
    mimeTypes: ["image/png", "application/pdf"],
  });
  it("says in the provider's words when it cannot take the files", () => {
    const shot = { name: "shot.png", mime: "image/png", size: 1000 };
    expect(limitsWords([], undefined, "Hermes")).toBe("");
    expect(limitsWords([shot], create(AttachmentLimitsSchema, { whyNot: "Hermes takes text only through its API." }), "Hermes")).toBe(
      "Hermes takes text only through its API.",
    );
    expect(limitsWords([shot], undefined, "Hermes")).toBe("Hermes takes text only, so Semper cannot send it files.");
    expect(limitsWords([shot], claude, "Claude")).toBe("");
    expect(limitsWords([{ ...shot, size: 5 * 1024 * 1024 }], claude, "Claude")).toBe("shot.png is 5 MB; Claude takes images up to 3.8 MB.");
    expect(limitsWords([{ name: "n.md", mime: "text/markdown", size: 3 }], claude, "Claude")).toBe("Claude cannot take n.md.");
  });

  it("names the model a bot of your own thinks with, and what works instead", () => {
    const small = create(AttachmentLimitsSchema, {
      images: true,
      files: true,
      name: "small:4b",
      mimeTypes: ["image/png", "text/plain"],
      maxTextBytes: 100n * 1024n,
      maxImageSide: 8000,
      whyNot: "For a PDF, attach screenshots of its pages.",
    });
    const say = (f: Parameters<typeof limitsWords>[0][number]) => limitsWords([f], small, "Semper");
    expect(say({ name: "bill.pdf", mime: "application/pdf", size: 9 })).toBe("small:4b cannot take bill.pdf. For a PDF, attach screenshots of its pages.");
    expect(say({ name: "a.log", mime: "text/plain", size: 200 * 1024 })).toBe("a.log is 200 KB; small:4b takes text files up to 100 KB.");
    expect(say({ name: "a.png", mime: "image/png", size: 9, attachment: { width: 9000, height: 20 } })).toBe("a.png is 9000 by 20 pixels; small:4b takes images up to 8000 on a side.");
    expect(say({ name: "a.png", mime: "image/png", size: 9 })).toBe("");
  });
});

describe("a composer's files", () => {
  const png = () => new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47, 1, 2, 3])], "image.png", { type: "image/png" });

  it("keeps each file, shows its thumbnail, and has its id once kept", async () => {
    let n = 0;
    const why = addFiles("k", [png()], async (req) => create(AttachmentSchema, { id: `id-${++n}`, name: req.name, mimeType: "image/png", sizeBytes: 7n, kept: true }), new Date(2026, 10, 16, 9, 0, 0));
    expect(why).toBe("");
    expect(getFiles("k")[0]!.state).toBe("keeping");
    expect(readyAttachments(getFiles("k"))).toBeUndefined();
    await expect.poll(() => getFiles("k")[0]!.state).toBe("ready");
    const f = getFiles("k")[0]!;
    expect(f.name).toBe("Screenshot 2026-11-16 at 09.00.00.png");
    expect(f.preview).toMatch(/^data:image\/png;base64,/);
    expect(readyAttachments(getFiles("k"))!.map((a) => a.id)).toEqual(["id-1"]);
    // The thread shows it from the thumbnail this page has, never from elsewhere.
    expect(attachmentSrc(f.attachment!)).toBe(f.preview);
  });

  it("says why a file was not kept, and keeps none of it", async () => {
    addFiles("k2", [png()], async () => {
      throw Object.assign(new Error("x"), { rawMessage: "Semper cannot send image.png: it is not a kind of file Semper takes." });
    });
    await expect.poll(() => getFiles("k2")[0]!.state).toBe("failed");
    expect(getFiles("k2")[0]!.error).toMatch(/not a kind of file/);
    expect(readyAttachments(getFiles("k2"))).toBeUndefined();
  });

  it("puts an undone message's files back first", () => {
    rememberPreview("abc", "data:image/png;base64,AAAA");
    restoreFiles("k3", [create(AttachmentSchema, { id: "abc", name: "shot.png", mimeType: "image/png", sizeBytes: 4n, kept: true })]);
    const [f] = getFiles("k3");
    expect(f!.state).toBe("ready");
    expect(f!.preview).toBe("data:image/png;base64,AAAA");
  });

  it("serves a kept file from Semper's own address only", () => {
    const a = create(AttachmentSchema, { id: "f".repeat(64), name: "Q3 plan.pdf", mimeType: "application/pdf", kept: true });
    expect(attachmentSrc(a)).toBe(`/attachments/${"f".repeat(64)}?name=Q3%20plan.pdf`);
    expect(attachmentSrc(create(AttachmentSchema, { ...a, kept: false }))).toBeUndefined();
  });
});
