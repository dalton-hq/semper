// The desktop app updating itself (DECISIONS 406). The daemon says that a newer
// Semper is out; the app downloads it and restarts into it when the person
// clicks. A browser and the phone have no such app.
import { useEffect } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { desktopBridge, type AppUpdate } from "./desktop";

const KEY = ["app-update"] as const;

export interface AppUpdating {
  /** Undefined where the app does not update itself: a browser, Homebrew's copy, a development build. */
  state?: AppUpdate;
  retry(): void;
  restart(): void;
}

/** Where the update stands, as the app says it. */
export function useAppUpdate(): AppUpdating {
  const client = useQueryClient();
  const bridge = desktopBridge()?.update;
  const read = useQuery({ queryKey: KEY, queryFn: () => bridge!.get(), enabled: !!bridge, staleTime: Infinity, retry: false });
  useEffect(() => bridge?.onChange((s) => client.setQueryData(KEY, s)), [bridge, client]);
  return {
    state: read.data ?? undefined,
    retry: () => void bridge?.retry(),
    restart: () => void bridge?.restart(),
  };
}

/**
 * Hands the app the version the daemon heard of, on every read of it: the app
 * downloads it once, and tries a failed download again after an hour.
 */
export function useFollowNewer(version: string | undefined, readAt: number): void {
  const bridge = desktopBridge()?.update;
  useEffect(() => {
    if (version) void bridge?.look(version);
  }, [bridge, version, readAt]);
}
