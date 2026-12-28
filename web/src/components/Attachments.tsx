// Files with a message (DECISIONS 133, DESIGN 7.3): the clip button and the
// tray inside each composer, paste and drop, and the files a sent message
// shows in the thread. Images come only from Semper itself: a thumbnail this
// page made, or /attachments/<id> while the daemon keeps the file.
import { useCallback, useId, useRef, useState, type ClipboardEvent, type DragEvent } from "react";
import type { Attachment } from "../gen/semper/v1/semper_pb";
import {
  ACCEPT,
  addFiles,
  attachmentHref,
  attachmentSrc,
  fileTitle,
  isImage,
  kindWords,
  sizeWords,
  useFiles,
  type ComposerFile,
} from "../lib/attachments";
import { useKeepFile } from "../lib/data";
import { useFilePass } from "../lib/session";
import { ClipGlyph, CrossGlyph, FileGlyph } from "./Icons";
import { LightShape } from "./Light";

/** A composer's files, how to add them, and the last sentence about them. */
export function useComposerFiles(draftKey: string) {
  const [files, { remove, clear }] = useFiles(draftKey);
  const keep = useKeepFile();
  const [notice, setNotice] = useState("");
  const add = useCallback(
    (picked: readonly File[]) => {
      if (picked.length === 0) return;
      setNotice(addFiles(draftKey, picked, keep));
    },
    [draftKey, keep],
  );
  const failed = files.find((f) => f.state === "failed");
  return {
    files,
    add,
    remove: (key: string) => {
      remove(key);
      setNotice("");
    },
    clear: () => {
      clear();
      setNotice("");
    },
    /** What to say under the box: a file that could not be added or kept. */
    notice: notice || (failed ? failed.error || `Semper could not keep ${failed.name}.` : ""),
    setNotice,
    /** True while a file is still on its way to the daemon. */
    keeping: files.some((f) => f.state === "keeping"),
    failed: Boolean(failed),
  };
}

/** The files a paste carries. With files and no text, the paste is the files only. */
export function pastedFiles(e: ClipboardEvent): File[] {
  const list = e.clipboardData?.files;
  if (!list || list.length === 0) return [];
  const files = Array.from(list);
  if (!e.clipboardData.getData("text/plain")) e.preventDefault();
  return files;
}

/** Drop files anywhere on a composer. */
export function useFileDrop(onFiles: (files: File[]) => void) {
  const [dragging, setDragging] = useState(false);
  const depth = useRef(0);
  const carriesFiles = (e: DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes("Files");
  return {
    dragging,
    dropProps: {
      onDragEnter: (e: DragEvent) => {
        if (!carriesFiles(e)) return;
        e.preventDefault();
        depth.current += 1;
        setDragging(true);
      },
      onDragOver: (e: DragEvent) => {
        if (!carriesFiles(e)) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = "copy";
      },
      onDragLeave: (e: DragEvent) => {
        if (!carriesFiles(e)) return;
        depth.current = Math.max(0, depth.current - 1);
        if (depth.current === 0) setDragging(false);
      },
      onDrop: (e: DragEvent) => {
        if (!carriesFiles(e)) return;
        e.preventDefault();
        depth.current = 0;
        setDragging(false);
        onFiles(Array.from(e.dataTransfer.files));
      },
    },
  };
}

interface ButtonProps {
  onPick: (files: File[]) => void;
  /** Set when the agents here take no files: a click says this instead of opening the picker. */
  blocked?: () => void;
}

/** The clip: opens the file picker. */
export function AttachButton({ onPick, blocked }: ButtonProps) {
  const input = useRef<HTMLInputElement>(null);
  return (
    <>
      <button
        type="button"
        className="attach-button"
        aria-label="Attach files"
        title="Attach files. You can also paste a screenshot or drop files here"
        onClick={() => (blocked ? blocked() : input.current?.click())}
      >
        <ClipGlyph />
      </button>
      <input
        ref={input}
        type="file"
        multiple
        accept={ACCEPT}
        hidden
        tabIndex={-1}
        onChange={(e) => {
          const picked = Array.from(e.currentTarget.files ?? []);
          e.currentTarget.value = ""; // the same file again is a new pick
          onPick(picked);
        }}
      />
    </>
  );
}

function fileLine(f: { mime: string; size: number }): string {
  return `${kindWords(f.mime)}, ${sizeWords(f.size)}`;
}

/** The files waiting in a composer: thumbnails for images, chips for the rest, each with Remove. */
export function AttachmentTray({ files, onRemove }: { files: readonly ComposerFile[]; onRemove: (key: string) => void }) {
  const id = useId();
  if (files.length === 0) return null;
  return (
    <ul className="att-tray" aria-label="Files to send">
      {files.map((f) => {
        const image = isImage(f.mime) && f.preview;
        const name = f.name || "Pasted image";
        const status = f.state === "keeping" ? "Keeping" : f.state === "failed" ? "Not kept" : "";
        return (
          <li key={f.key} className={image ? "att att-image" : "att att-file"} data-state={f.state}>
            {image ? (
              <img src={f.preview} alt={name} />
            ) : (
              <>
                <span className="att-glyph">
                  <FileGlyph />
                </span>
                <span className="att-text">
                  <span className="att-name">{name}</span>
                  <span className="att-meta">{fileLine(f)}</span>
                </span>
              </>
            )}
            {status ? (
              <span className="att-state" title={status}>
                <LightShape state={f.state === "failed" ? "failed" : "working"} />
                <span className="sr-only" id={`${id}-${f.key}`}>
                  {status} {name}
                </span>
              </span>
            ) : null}
            <button type="button" className="att-remove" aria-label={`Remove ${name}`} onClick={() => onRemove(f.key)}>
              <CrossGlyph />
            </button>
          </li>
        );
      })}
    </ul>
  );
}

/** The files a message carries, in the thread: images as pictures, the rest as rows that download. */
export function MessageFiles({ files }: { files: readonly Attachment[] }) {
  useFilePass(); // the files' addresses change with it
  if (files.length === 0) return null;
  const images = files.filter((a) => isImage(a.mimeType) && attachmentSrc(a));
  const others = files.filter((a) => !images.includes(a));
  return (
    <div className="msg-files" data-count={images.length}>
      {images.length > 0 ? (
        <ul className="msg-images" aria-label={images.length === 1 ? "Image" : `${images.length} images`}>
          {images.map((a) => {
            const src = attachmentSrc(a)!;
            const img = <img src={src} alt={fileTitle(a)} loading="lazy" width={a.width || undefined} height={a.height || undefined} />;
            return (
              <li key={a.id}>
                {/* The full image from Semper's own address, in a tab of its own, also while the page shows the picture it had when it was sent. */}
                {a.kept && a.id ? (
                  <a href={attachmentHref(a)} target="_blank" rel="noopener noreferrer" aria-label={`Open ${fileTitle(a)}`}>
                    {img}
                  </a>
                ) : (
                  img
                )}
              </li>
            );
          })}
        </ul>
      ) : null}
      {others.map((a, i) => {
        const body = (
          <>
            <span className="att-glyph">
              <FileGlyph />
            </span>
            <span className="att-text">
              <span className="att-name">{fileTitle(a)}</span>
              <span className="att-meta">{a.sizeBytes > 0n ? fileLine({ mime: a.mimeType, size: Number(a.sizeBytes) }) : kindWords(a.mimeType)}</span>
            </span>
          </>
        );
        return a.kept && a.id ? (
          <a key={a.id || i} className="msg-file" href={attachmentHref(a)} download={a.name || undefined}>
            {body}
          </a>
        ) : (
          <span key={a.id || i} className="msg-file">
            {body}
          </span>
        );
      })}
    </div>
  );
}
