// Files on the demo source (DECISIONS 133): UploadAttachment keeps them in
// memory, the way the daemon keeps them on disk, and each made-up provider
// takes what the real one takes. Nothing leaves the page.
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  AttachmentLimitsSchema,
  AttachmentSchema,
  UploadAttachmentRequestSchema,
  UploadAttachmentResponseSchema,
  type Attachment,
  type AttachmentLimits,
  type UploadAttachmentRequest,
  type UploadAttachmentResponse,
} from "../gen/semper/v1/semper_pb";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { MAX_FILE_BYTES, TYPES_WORDS, limitsWords, rememberPreview } from "../lib/attachments";
import { providerName } from "../lib/proto";

const ALL = ["image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf", "text/plain", "text/markdown", "text/csv", "application/json"];
const MiB = 1024n * 1024n;

/** What each provider takes, as its adapter says (DECISIONS 135). */
export const DEMO_LIMITS: Record<string, AttachmentLimits> = {
  claude: create(AttachmentLimitsSchema, { images: true, files: true, maxFiles: 10, maxImageBytes: 3_932_160n, maxFileBytes: 10n * MiB, maxTotalBytes: 20n * MiB, mimeTypes: ALL }),
  // Semper's own bots, with a Claude model (DECISIONS 382).
  semper: create(AttachmentLimitsSchema, {
    images: true,
    files: true,
    name: "Claude",
    maxFiles: 10,
    maxImageBytes: 7n * MiB,
    maxImageSide: 8000,
    maxFileBytes: 20n * MiB,
    maxTextBytes: 400n * 1024n,
    maxTotalBytes: 20n * MiB,
    mimeTypes: ALL,
  }),
  hermes: create(AttachmentLimitsSchema, {
    whyNot: "Hermes takes text only through its API, so Semper cannot send it files. Paste the words instead, or send the file in Hermes's own chat.",
  }),
  "claude-desktop": create(AttachmentLimitsSchema, { whyNot: "Claude Desktop starts this task on its own; Semper cannot send it anything." }),
};

function startsWith(b: Uint8Array, ...sig: number[]): boolean {
  return sig.every((x, i) => b[i] === x);
}

/** What the bytes are, as the daemon reads them (internal/attach): the name only tells text files apart. */
function sniff(name: string, claimed: string, b: Uint8Array): string {
  if (startsWith(b, 0x89, 0x50, 0x4e, 0x47)) return "image/png";
  if (startsWith(b, 0xff, 0xd8, 0xff)) return "image/jpeg";
  if (startsWith(b, 0x47, 0x49, 0x46, 0x38)) return "image/gif";
  if (startsWith(b, 0x52, 0x49, 0x46, 0x46) && String.fromCharCode(...b.subarray(8, 12)) === "WEBP") return "image/webp";
  if (startsWith(b, 0x25, 0x50, 0x44, 0x46)) return "application/pdf";
  let text: string;
  try {
    text = new TextDecoder("utf-8", { fatal: true }).decode(b);
  } catch {
    return "";
  }
  if (text.includes("\0") || /^\s*</.test(text)) return "";
  const ext = name.includes(".") ? name.slice(name.lastIndexOf(".")).toLowerCase() : "";
  if (ext === ".md" || ext === ".markdown" || (!ext && claimed === "text/markdown")) return "text/markdown";
  if (ext === ".csv" || (!ext && claimed === "text/csv")) return "text/csv";
  if (ext === ".json" || (!ext && claimed === "application/json")) {
    try {
      JSON.parse(text);
      return "application/json";
    } catch {
      return "";
    }
  }
  if (ext === ".txt" || ext === ".log" || (!ext && (claimed === "text/plain" || claimed === ""))) return "text/plain";
  return "";
}

async function sha256(b: Uint8Array): Promise<string> {
  const d = new Uint8Array(await crypto.subtle.digest("SHA-256", b.slice().buffer));
  return [...d].map((x) => x.toString(16).padStart(2, "0")).join("");
}

/** The demo's file keeper. */
export function demoFiles() {
  const kept = new Map<string, Attachment>();
  return {
    methods: {
      async uploadAttachment(req: MessageInitShape<typeof UploadAttachmentRequestSchema>): Promise<UploadAttachmentResponse> {
        const r: UploadAttachmentRequest = create(UploadAttachmentRequestSchema, req);
        const name = r.name.replace(/^.*[\\/]/, "").trim();
        const called = name || "This file";
        if (r.data.length === 0) throw new ConnectError(`${called} is empty.`, Code.InvalidArgument);
        if (r.data.length > MAX_FILE_BYTES) throw new ConnectError(`${called} is over 20 MB, the most Semper takes for one file.`, Code.InvalidArgument);
        const mime = sniff(name, r.mimeType, r.data);
        if (!mime) throw new ConnectError(name ? `Semper cannot send ${name}: it is not a kind of file Semper takes. ${TYPES_WORDS}` : `Semper cannot send this kind of file. ${TYPES_WORDS}`, Code.InvalidArgument);
        const id = await sha256(r.data);
        const a = create(AttachmentSchema, { id, name, mimeType: mime, sizeBytes: BigInt(r.data.length), kept: true });
        kept.set(id, a);
        return create(UploadAttachmentResponseSchema, { attachment: a });
      },
    },
    /** The files a send names, as the daemon records them, or why not in one sentence. */
    check(provider: string, files: readonly Attachment[]): Attachment[] {
      const out: Attachment[] = [];
      for (const f of files) {
        const a = kept.get(f.id);
        if (!a) throw new ConnectError(`Semper no longer has ${f.name || "a file"}. Attach it again.`, Code.FailedPrecondition);
        out.push(create(AttachmentSchema, { ...a, name: f.name || a.name }));
      }
      const why = limitsWords(
        out.map((a) => ({ name: a.name, mime: a.mimeType, size: Number(a.sizeBytes) })),
        DEMO_LIMITS[provider],
        providerName(provider),
      );
      if (why) throw new ConnectError(why, Code.FailedPrecondition);
      return out;
    },
    /** A file the demo night starts with, shown from a data: URL as if Semper kept it. */
    seed(a: Attachment, url: string): Attachment {
      kept.set(a.id, a);
      rememberPreview(a.id, url);
      return a;
    },
  };
}
