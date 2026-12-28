// A browser's tabs, faked: one set of channels and one lock manager per origin.
import type { ChannelLike, LockManagerLike } from "../lib/liveShare";

/** BroadcastChannel: a message reaches every other open channel of the name, later, as a copy. */
export class Channels {
  private open = new Set<{ name: string; onMessage: (m: unknown) => void; frozen: () => boolean }>();
  /** Every message posted, by kind. */
  posted: string[] = [];

  opener(frozen: () => boolean = () => false) {
    return (name: string, onMessage: (m: unknown) => void): ChannelLike => {
      const me = { name, onMessage, frozen };
      this.open.add(me);
      return {
        post: (m) => {
          this.posted.push((m as { kind: string }).kind);
          const copy = structuredClone(m);
          for (const other of [...this.open]) {
            if (other === me || other.name !== name) continue;
            setTimeout(() => {
              // A frozen page gets nothing; a closed channel neither.
              if (this.open.has(other) && !other.frozen()) other.onMessage(structuredClone(copy));
            }, 0);
          }
        },
        close: () => this.open.delete(me),
      };
    };
  }
}

/** Web Locks, exclusive: one holder, a queue, abort while queued, steal. */
export class Locks implements LockManagerLike {
  private held: { reject: (e: unknown) => void } | null = null;
  private queue: { grant: () => void; reject: (e: unknown) => void }[] = [];
  stolen = 0;

  request(_name: string, options: { signal?: AbortSignal; steal?: boolean }, callback: () => Promise<void>): Promise<void> {
    return new Promise((resolve, reject) => {
      const abort = () => reject(new DOMException("The request was aborted.", "AbortError"));
      if (options.signal?.aborted) return abort();
      const entry = {
        reject,
        grant: () => {
          this.held = entry;
          void Promise.resolve()
            .then(callback)
            .then(
              () => this.release(entry, () => resolve()),
              (e) => this.release(entry, () => reject(e)),
            );
        },
      };
      if (options.steal) {
        if (this.held) {
          this.stolen++;
          this.held.reject(new DOMException("The lock was stolen.", "AbortError"));
        }
        entry.grant();
        return;
      }
      if (!this.held) return entry.grant();
      this.queue.push(entry);
      options.signal?.addEventListener("abort", () => {
        const i = this.queue.indexOf(entry);
        if (i >= 0) {
          this.queue.splice(i, 1);
          abort();
        }
      });
    });
  }

  private release(entry: { reject: (e: unknown) => void }, done: () => void) {
    done();
    if (this.held !== entry) return; // stolen: the thief holds it now
    this.held = null;
    this.queue.shift()?.grant();
  }
}
