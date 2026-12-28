// Settings, Usage (DESIGN 7.5, DECISIONS 183): every tool Semper uses or talks
// to, how, and how much since Semper started. Pure: the daemon's declarations
// and counts come in, words and rows go out. Nothing here is a fact of its own:
// each one is the daemon's, from a declaration beside the code that makes the call.
import { UsageSection, type GetUsageResponse, type UsageTool } from "../gen/semper/v1/semper_pb";
import { toDate } from "./proto";
import { ago, clock } from "./time";

/** "1 call", "1,204 calls". */
export function callsWords(n: number | bigint): string {
  const v = Number(n);
  return v === 1 ? "1 call" : `${v.toLocaleString("en-US")} calls`;
}

/** A tool's or a call's count since Semper started, and when the last one was. */
export function countLine(n: number | bigint, last: Date | undefined, now: Date): string {
  if (Number(n) === 0) return "No calls since Semper started.";
  return `${callsWords(n)} since Semper started.${last ? ` Last ${ago(last, now)}.` : ""}`;
}

/** The lead under the heading. */
export function leadLine(u: GetUsageResponse): string {
  const started = toDate(u.startedAt);
  const since = started ? ` since Semper started at ${clock(started)}` : " since Semper started";
  return `Every tool Semper uses or talks to, and how often${since}. Nothing here is kept: the counts start again when Semper does.`;
}

/**
 * What the demo says about its numbers: the mock daemon counts calls to its
 * fake servers; the in-page demo, which has no daemon, makes them up.
 */
export function demoLine(u: GetUsageResponse, inPage: boolean): string | undefined {
  if (inPage) return "Demo: the counts are made up.";
  if (u.demo) return "Demo: these are calls to Semper's fake servers on this computer. Nothing reaches Grok Bot, Hermes or Claude.";
  return undefined;
}

/** Where the page is shown: the desktop app or a browser, and on which system. */
export interface Here {
  desktop: boolean;
}

/** Whether a tool belongs on this page here: the desktop app's own only in the desktop app. */
export function shownHere(t: UsageTool, here: Here): boolean {
  return !t.desktopAppOnly || here.desktop;
}

/** The tools of one section, in the daemon's order. */
export function inSection(u: GetUsageResponse, section: UsageSection, here: Here): UsageTool[] {
  return u.tools.filter((t) => t.section === section && shownHere(t, here));
}

/** Whether a tool's call applies on this computer's system, in words when it does not. */
export function osLine(t: UsageTool, os: string): string | undefined {
  if (t.osOnly.length === 0) return undefined;
  const names: Record<string, string> = { darwin: "macOS", windows: "Windows", linux: "Linux" };
  const listed = t.osOnly.map((o) => names[o] ?? o).join(" and ");
  return t.osOnly.includes(os) ? `This happens on this computer (${names[os] ?? os}).` : `Only on ${listed}: not on this computer.`;
}

/** A keychain item, with the tool that uses it. */
export interface KeychainRow {
  tool: string;
  name: string;
  what: string;
}

/** Every keychain item a tool declares, by name: "semper / claude-api-key". Never a value. */
export function keychainRows(tools: readonly UsageTool[]): KeychainRow[] {
  return tools.flatMap((t) =>
    t.keychain.map((k) => ({ tool: t.name, name: k.item ? `${k.service} / ${k.item}` : k.service, what: k.what })),
  );
}

/** A file or folder, with the tool that reads or keeps it. */
export interface FileRow {
  tool: string;
  path: string;
  what: string;
}

/** The files and folders Semper only reads, by tool. */
export function readRows(tools: readonly UsageTool[]): FileRow[] {
  return tools.flatMap((t) => t.files.filter((f) => !f.kept).map((f) => ({ tool: t.name, path: f.path, what: f.what })));
}

/** What Semper keeps on this computer. */
export function keptRows(tools: readonly UsageTool[]): FileRow[] {
  return tools.flatMap((t) => t.files.filter((f) => f.kept).map((f) => ({ tool: t.name, path: f.path, what: f.what })));
}

/** Every way something calls Semper. */
export function inboundRows(tools: readonly UsageTool[]) {
  return tools.flatMap((t) => t.inbound.map((i) => ({ tool: t.name, ...i })));
}

/** "The semper program, Go: 21 packages." */
export function packagesLine(where: string, count: number): string {
  return `${where}: ${count === 1 ? "1 package" : `${count} packages`}.`;
}

/** A tool's name for an undescribed call: the declared name, else its id. */
export function toolName(u: GetUsageResponse, id: string): string {
  return u.tools.find((t) => t.id === id)?.name ?? id;
}
