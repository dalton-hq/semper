// Files attached in a composer (DECISIONS 133): screenshots first. A file is
// kept on this computer by the daemon (UploadAttachment) as soon as it is
// attached, so its send can name it by id; nothing reaches an agent before the
// send's Undo window passed. One list per composer draft, kept while the tab is
// open, like drafts (lib/drafts.ts), so Undo can put the files back too.
import { useCallback, useSyncExternalStore } from "react";
import { create } from "@bufbuild/protobuf";
import { AttachmentSchema, type Attachment, type AttachmentLimits } from "../gen/semper/v1/semper_pb";
import { withPass } from "./session";

/** Semper's own caps (internal/attach): a provider can take less, never more. */
export const MAX_FILE_BYTES = 20 * 1024 * 1024;
export const MAX_FILES = 10;
export const MAX_TOTAL_BYTES = 25 * 1024 * 1024;

export const IMAGE_TYPES = ["image/png", "image/jpeg", "image/gif", "image/webp"] as const;
const TEXT_EXTENSIONS = [".txt", ".md", ".markdown", ".csv", ".json", ".log"];

/** What the file picker offers: the types Semper keeps. The daemon checks the bytes. */
export const ACCEPT = [...IMAGE_TYPES, "application/pdf", "text/plain", "text/markdown", "text/csv", "application/json", ...TEXT_EXTENSIONS].join(",");

/** The types Semper keeps, in one sentence. */
export const TYPES_WORDS = "Semper takes images (PNG, JPEG, GIF, WebP), PDFs and text files (.txt, .md, .csv, .json).";

export function isImage(mime: string): boolean {
  return (IMAGE_TYPES as readonly string[]).includes(mime);
}

/** A byte count in the daemon's words: binary units, so the caps read whole ("20 MB"). */
export function sizeWords(n: number | bigint): string {
  const b = Number(n);
  const kb = 1024;
  const mb = 1024 * 1024;
  if (b < kb) return `${b} bytes`;
  if (b < mb) return `${Math.round(b / kb)} KB`;
  if (b < 10 * mb) return `${(b / mb).toFixed(1).replace(/\.0$/, "")} MB`;
  return `${Math.round(b / mb)} MB`;
}

/** What kind of file it is, in a word or two. */
export function kindWords(mime: string): string {
  switch (mime) {
    case "image/png":
      return "PNG";
    case "image/jpeg":
      return "JPEG";
    case "image/gif":
      return "GIF";
    case "image/webp":
      return "WebP";
    case "application/pdf":
      return "PDF";
    case "text/markdown":
      return "Markdown";
    case "text/csv":
      return "CSV";
    case "application/json":
      return "JSON";
    case "text/plain":
      return "Text";
  }
  return mime.startsWith("image") ? "Image" : "File";
}

/** The name a file shows: its own, or what it is. */
export function fileTitle(a: { name: string; mimeType: string }): string {
  return a.name || (isImage(a.mimeType) || a.mimeType === "image" ? "Image" : kindWords(a.mimeType));
}

/**
 * The name a pasted screenshot gets. Browsers call every pasted image
 * "image.png"; macOS names a screenshot by when it was taken, so Semper does too.
 */
export function pastedName(name: string, mime: string, now: Date): string {
  if (name && name !== "image.png" && name !== "image.jpeg" && name !== "image.jpg") return name;
  if (!mime.startsWith("image/")) return name;
  const pad = (n: number) => String(n).padStart(2, "0");
  const ext = mime === "image/jpeg" ? "jpg" : (mime.split("/")[1] ?? "png");
  const day = `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
  return `Screenshot ${day} at ${pad(now.getHours())}.${pad(now.getMinutes())}.${pad(now.getSeconds())}.${ext}`;
}

/** One file in a composer. */
export interface ComposerFile {
  key: string;
  name: string;
  mime: string;
  size: number;
  /** A data: URL of an image, for its thumbnail before and after it is sent. */
  preview?: string;
  /** keeping: the daemon is keeping it; ready: it has an id; failed: error says why. */
  state: "keeping" | "ready" | "failed";
  error?: string;
  attachment?: Attachment;
}

/**
 * Why these files cannot be added, in one sentence, or "". The daemon checks
 * again, against the bytes.
 */
export function checkAdding(current: readonly ComposerFile[], adding: readonly { name: string; size: number; type: string }[]): string {
  if (current.length + adding.length > MAX_FILES) return `Semper sends at most ${MAX_FILES} files with one message.`;
  for (const f of adding) {
    const called = f.name || "This file";
    if (f.size === 0) return `${called} is empty.`;
    if (f.size > MAX_FILE_BYTES) return `${called} is over ${sizeWords(MAX_FILE_BYTES)}, the most Semper takes for one file.`;
    const ext = f.name.includes(".") ? f.name.slice(f.name.lastIndexOf(".")).toLowerCase() : "";
    const known = isImage(f.type) || f.type === "application/pdf" || f.type.startsWith("text/") || f.type === "application/json" || TEXT_EXTENSIONS.includes(ext);
    if (!known || f.type === "image/svg+xml" || f.type === "text/html" || ext === ".svg" || ext === ".html" || ext === ".htm") {
      return `Semper cannot send ${f.name || "this kind of file"}. ${TYPES_WORDS}`;
    }
  }
  const total = [...current.map((f) => f.size), ...adding.map((f) => f.size)].reduce((a, b) => a + b, 0);
  if (total > MAX_TOTAL_BYTES) return `These files add up to ${sizeWords(total)}; Semper sends up to ${sizeWords(MAX_TOTAL_BYTES)} with one message.`;
  return "";
}

/**
 * Why a provider cannot take these files, in its own words, or "". The
 * provider's limits come from ProviderStatus.attachments; none known means
 * text only.
 */
export function limitsWords(
  files: readonly { name: string; mime: string; size: number; attachment?: Pick<Attachment, "width" | "height"> }[],
  limits: AttachmentLimits | undefined,
  provider: string,
): string {
  if (files.length === 0) return "";
  const who = limits?.name || provider;
  const types = limits?.mimeTypes ?? [];
  if (types.length === 0) return limits?.whyNot || `${provider} takes text only, so Semper cannot send it files.`;
  if (limits && limits.maxFiles > 0 && files.length > limits.maxFiles) return `${who} takes at most ${limits.maxFiles} files with one message.`;
  let total = 0;
  for (const f of files) {
    const image = isImage(f.mime);
    const called = f.name || (image ? "This image" : "This file");
    if (!types.includes(f.mime)) return `${who} cannot take ${f.name || (image ? "this image" : "this file")}.${limits?.whyNot ? ` ${limits.whyNot}` : ""}`;
    const cap = Number(image ? (limits?.maxImageBytes ?? 0n) : (limits?.maxFileBytes ?? 0n));
    if (cap > 0 && f.size > cap) return `${called} is ${sizeWords(f.size)}; ${who} takes ${image ? "images" : "files"} up to ${sizeWords(cap)}.`;
    const textCap = image || f.mime === "application/pdf" ? 0 : Number(limits?.maxTextBytes ?? 0n);
    if (textCap > 0 && f.size > textCap) return `${called} is ${sizeWords(f.size)}; ${who} takes text files up to ${sizeWords(textCap)}.`;
    const [w, h] = [f.attachment?.width ?? 0, f.attachment?.height ?? 0];
    const side = image ? (limits?.maxImageSide ?? 0) : 0;
    if (side > 0 && Math.max(w, h) > side) return `${called} is ${w} by ${h} pixels; ${who} takes images up to ${side} on a side.`;
    total += f.size;
  }
  const max = Number(limits?.maxTotalBytes ?? 0n);
  if (max > 0 && total > max) return `These files add up to ${sizeWords(total)}; ${who} takes up to ${sizeWords(max)} with one message.`;
  return "";
}

// ---------- thumbnails ----------

const previews = new Map<string, string>();

/** Keeps a file's data: URL by its id, so its thumbnail shows at once, here and in the thread. */
export function rememberPreview(id: string, url: string): void {
  if (id && url) previews.set(id, url);
}

/**
 * Where an image comes from: the thumbnail this page already has, else
 * Semper's own address while it keeps the file. Never a provider's URL.
 */
export function attachmentSrc(a: Attachment): string | undefined {
  const local = previews.get(a.id);
  if (local) return local;
  if (!a.kept || !a.id) return undefined;
  return attachmentHref(a);
}

/** The file at Semper's own address, named for a download, with the pass that opens it (lib/session.ts). */
export function attachmentHref(a: Attachment): string {
  return withPass(`/attachments/${a.id}?name=${encodeURIComponent(a.name || "file")}`);
}

// ---------- the composers' files ----------

const lists = new Map<string, ComposerFile[]>();
const listeners = new Set<() => void>();
const EMPTY: ComposerFile[] = [];
let seq = 0;

function notify(): void {
  for (const l of [...listeners]) l();
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

export function getFiles(key: string): ComposerFile[] {
  return lists.get(key) ?? EMPTY;
}

function setFiles(key: string, files: ComposerFile[]): void {
  if (files.length === 0) lists.delete(key);
  else lists.set(key, files);
  notify();
}

function update(key: string, fileKey: string, change: Partial<ComposerFile>): void {
  const list = getFiles(key);
  if (!list.some((f) => f.key === fileKey)) return; // removed while it was kept
  setFiles(
    key,
    list.map((f) => (f.key === fileKey ? { ...f, ...change } : f)),
  );
}

export function removeFile(key: string, fileKey: string): void {
  setFiles(
    key,
    getFiles(key).filter((f) => f.key !== fileKey),
  );
}

export function clearFiles(key: string): void {
  if (lists.has(key)) setFiles(key, []);
}

/** Forgets every composer's files. For tests. */
export function resetFiles(): void {
  lists.clear();
  previews.clear();
  notify();
}

/** The files a send carries: every one kept, else undefined while one is still on its way or failed. */
export function readyAttachments(files: readonly ComposerFile[]): Attachment[] | undefined {
  if (files.some((f) => f.state !== "ready" || !f.attachment)) return undefined;
  return files.map((f) => f.attachment!);
}

/** Puts the files of an undone message back in its composer, before any added since. */
export function restoreFiles(key: string, attachments: readonly Attachment[] | undefined): void {
  if (!attachments || attachments.length === 0) return;
  const back = attachments.map(
    (a): ComposerFile => ({
      key: `file-${++seq}`,
      name: a.name,
      mime: a.mimeType,
      size: Number(a.sizeBytes),
      preview: previews.get(a.id),
      state: "ready",
      attachment: a,
    }),
  );
  setFiles(key, [...back, ...getFiles(key)]);
}

/** What keeps a file: UploadAttachment on the data source. */
export type Keep = (req: { name: string; mimeType: string; data: Uint8Array }) => Promise<Attachment>;

function dataUrl(mime: string, bytes: Uint8Array): string {
  let s = "";
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return `data:${mime};base64,${btoa(s)}`;
}

function reason(e: unknown): string {
  if (e && typeof e === "object" && "rawMessage" in e && typeof e.rawMessage === "string") return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "Semper could not keep this file.";
}

/**
 * Adds files to a composer and has the daemon keep each. Returns why they
 * cannot be added, in one sentence, or "" when they were.
 */
export function addFiles(key: string, picked: readonly File[], keep: Keep, now: Date = new Date()): string {
  if (picked.length === 0) return "";
  const named = picked.map((f) => ({ file: f, name: pastedName(f.name, f.type, now) }));
  const why = checkAdding(
    getFiles(key),
    named.map((n) => ({ name: n.name, size: n.file.size, type: n.file.type })),
  );
  if (why) return why;
  const made = named.map(
    (n): ComposerFile => ({ key: `file-${++seq}`, name: n.name, mime: n.file.type, size: n.file.size, state: "keeping" }),
  );
  setFiles(key, [...getFiles(key), ...made]);
  made.forEach((f, i) => {
    const file = named[i]!.file;
    void (async () => {
      try {
        const bytes = new Uint8Array(await file.arrayBuffer());
        const preview = isImage(file.type) ? dataUrl(file.type, bytes) : undefined;
        if (preview) update(key, f.key, { preview });
        const a = create(AttachmentSchema, await keep({ name: f.name, mimeType: file.type, data: bytes }));
        if (preview && isImage(a.mimeType)) rememberPreview(a.id, preview);
        update(key, f.key, { state: "ready", attachment: a, mime: a.mimeType, name: a.name || f.name });
      } catch (e) {
        update(key, f.key, { state: "failed", error: reason(e) });
      }
    })();
  });
  return "";
}

/** A composer's files and its setters. */
export function useFiles(key: string): [ComposerFile[], { remove: (fileKey: string) => void; clear: () => void }] {
  const files = useSyncExternalStore(
    subscribe,
    () => getFiles(key),
    () => getFiles(key),
  );
  const remove = useCallback((fileKey: string) => removeFile(key, fileKey), [key]);
  const clear = useCallback(() => clearFiles(key), [key]);
  return [files, { remove, clear }];
}
