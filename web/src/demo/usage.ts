// Settings, Usage on the in-page demo (DECISIONS 183): the daemon's own
// declarations, from testdata/golden/usage/demo.json (written by the daemon's
// test, so it cannot drift from the code), with made-up counts. The page says
// the counts are made up.
import { create, fromJson, type JsonValue } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  GetUsageResponseSchema,
  UsageCallSchema,
  UsageSection,
  UsageToolSchema,
  type GetUsageResponse,
  type ProviderStatus,
  type UsageCall,
  type UsageTool,
  type VersionStatus,
} from "../gen/semper/v1/semper_pb";
import type { DemoRelay } from "./connector";
import golden from "../../../testdata/golden/usage/demo.json";

const declared = fromJson(GetUsageResponseSchema, golden as unknown as JsonValue);

/** A made-up count for a read: about one per cadence since the demo started, never the same for two reads. */
function madeUp(c: UsageCall, i: number, elapsedS: number, now: Date): UsageCall {
  if (c.off || c.uncounted) return c;
  const n = BigInt(3 + i * 5 + Math.floor(elapsedS / (15 + i * 4)));
  return create(UsageCallSchema, { ...c, count: n, lastAt: timestampFromDate(new Date(now.getTime() - (2 + i * 3) * 1000)) });
}

/**
 * The demo's answer to GetUsage: which tools are on comes from the demo's
 * own providers, version check and model; the counts grow with the time
 * since the page opened.
 */
export function demoUsage(started: Date, now: Date, providers: readonly ProviderStatus[], version: VersionStatus, relay?: DemoRelay): GetUsageResponse {
  const running = new Map(providers.map((p) => [p.provider, p]));
  const elapsedS = Math.max(0, (now.getTime() - started.getTime()) / 1000);
  const tools = declared.tools.map((t) => {
    const p = running.get(t.provider);
    let active = false;
    let whyOff = "";
    if (t.section === UsageSection.PLATFORM) active = p !== undefined && p.credentialSource !== "";
    else if (t.id === "version-check" || t.id === "app-update") {
      active = version.checkEnabled && version.whyNot === "";
      whyOff = version.whyNot || (version.checkEnabled ? "" : "Off in Settings, Version.");
    } else if (t.id === "spellcheck" || t.id === "this-computer") active = true;
    else if (t.id === "relay" && relay) return relayTool(t, relay);
    const reads = active && t.section === UsageSection.PLATFORM ? t.reads.map((c, i) => madeUp(c, i, elapsedS, now)) : t.reads;
    const calls = reads.reduce((sum, c) => sum + c.count, 0n);
    const last = reads.map((c) => c.lastAt).find((x) => x !== undefined);
    return create(UsageToolSchema, {
      ...t,
      active,
      whyOff,
      reads,
      calls,
      lastCallAt: last,
      address: p?.address ?? "",
    });
  });
  return create(GetUsageResponseSchema, { ...declared, tools, startedAt: timestampFromDate(started), demo: true, os: "darwin" });
}

/**
 * The relay's row, as the daemon's relayState draws it: in use while the
 * demo's connector is on with the relay as its door, off with why when the
 * door is your own Funnel (DECISIONS 274) or your own address (281). Nothing
 * is dialed.
 */
function relayTool(t: UsageTool, r: DemoRelay): UsageTool {
  const ready = r.relay.state === "ready";
  return create(UsageToolSchema, {
    ...t,
    relay: r.relay,
    active: ready || r.relay.state === "connecting",
    address: ready && r.relay.host ? `https://${r.relay.host}` : "",
    whyOff:
      ready || r.door === "relay"
        ? ""
        : r.door === "funnel"
          ? "Off: the Semper connector uses your own Tailscale Funnel."
          : `Off: the Semper connector uses your own address, ${r.address}.`,
  });
}
