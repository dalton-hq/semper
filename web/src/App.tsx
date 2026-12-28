import { useMemo } from "react";
import { RouterProvider, type RouterHistory } from "@tanstack/react-router";
import { SemperProvider, type SemperData } from "./lib/data";
import { NowProvider } from "./lib/now";
import { ActingProvider } from "./lib/acting";
import { AnswersProvider } from "./lib/answers";
import { SendsProvider } from "./lib/sends";
import { SetAsideProvider } from "./lib/setaside";
import { createAppRouter } from "./router";
import type { PhoneSigner } from "./lib/deviceAnswer";

interface Props {
  data: SemperData;
  /** Start of the snapshot: how far back the sidebar and the Inbox look. */
  since: Date;
  /** True when data is the demo source. */
  demo?: boolean;
  /** A fixed time, for tests. */
  now?: Date;
  /** Browser history by default; tests pass a memory history. */
  history?: RouterHistory;
  /** How long a typed message waits with Undo; Settings decides when unset. Tests pass 0 to send at once. */
  sendHoldMs?: number;
  /** On a paired phone: signs each answer (DECISIONS 223). */
  signer?: PhoneSigner;
}

export function App({ data, since, demo, now, history, sendHoldMs, signer }: Props) {
  const router = useMemo(() => createAppRouter(history), [history]);
  return (
    <NowProvider now={now}>
      <SemperProvider data={data} since={since} demo={demo}>
        {/* Sends, answers, Not now, Dismiss and the verbs live above the routes: a held one survives leaving its thread. */}
        <SendsProvider holdMs={sendHoldMs}>
          <AnswersProvider holdMs={sendHoldMs} signer={signer}>
            <SetAsideProvider holdMs={sendHoldMs}>
              <ActingProvider holdMs={sendHoldMs}>
                <RouterProvider router={router} />
              </ActingProvider>
            </SetAsideProvider>
          </AnswersProvider>
        </SendsProvider>
      </SemperProvider>
    </NowProvider>
  );
}
