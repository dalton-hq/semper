// Whether Semper opens when the person logs in (DECISIONS 327). The desktop
// app asks the system; a browser and the phone have no such setting.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { desktopBridge, type LoginState } from "./desktop";

const KEY = ["open-at-login"] as const;

export interface OpenAtLoginSetting {
  /** Undefined where there is nothing to set: a browser, Linux, an app that did not answer. */
  state?: LoginState;
  changing: boolean;
  set(on: boolean): void;
}

export function useOpenAtLogin(): OpenAtLoginSetting {
  const client = useQueryClient();
  const bridge = desktopBridge()?.openAtLogin;
  // The person can change it in the system's settings meanwhile: ask again on every look.
  const read = useQuery({ queryKey: KEY, queryFn: () => bridge!.get(), enabled: !!bridge, staleTime: 0, retry: false });
  const change = useMutation({
    mutationFn: (on: boolean) => bridge!.set(on),
    onSuccess: (s) => client.setQueryData(KEY, s),
    onError: () => void client.invalidateQueries({ queryKey: KEY }),
  });
  return { state: read.data ?? undefined, changing: change.isPending, set: change.mutate };
}

/** The line under the switch: what it means now, or what is left to do. */
export function loginLine(s: LoginState): string {
  switch (s.note) {
    case "needs_ok":
      return "Your computer still blocks it. Allow Semper in System Settings, General, Login Items.";
    case "move_first":
      return "Move Semper to the Applications folder and open it from there first.";
    case "refused":
      return "Your computer did not take the change. Add or remove Semper in System Settings, General, Login Items.";
  }
  return s.on ? "Semper starts in the menu bar, with no window, so your agents can reach it." : "After a restart, agents cannot reach Semper until you open it.";
}
