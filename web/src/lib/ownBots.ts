// The person's own bots on this computer (DECISIONS 353): the exact line to
// copy for each kind, and when a new one said its first word. Pure.
import { ProviderHealth, type Bot, type Chat, type ProviderStatus } from "../gen/semper/v1/semper_pb";
import type { ConnectionView } from "./connections";
import { FIRST_WORDS } from "./connector";
import { toDate } from "./proto";

/** The provider id of the person's own bots (the daemon's connector.LocalID). */
export const LOCAL_PROVIDER = "local";

/** Where the semper command is, as the daemon says it (GetOwnBotSetup). */
export interface OwnCommand {
  command: string;
  home: string;
  windows: boolean;
  userHome: string;
}

export type OwnKind = "agent" | "script" | "app" | "talk" | "elsewhere";

export const OWN_KINDS: readonly { id: OwnKind; label: string }[] = [
  { id: "agent", label: "A coding agent" },
  { id: "app", label: "Your own code" },
  { id: "script", label: "A script" },
  { id: "talk", label: "A command to talk to" },
  { id: "elsewhere", label: "Elsewhere" },
];

/** What answers in "A command to talk to": each reads your words on its input and prints its answer. */
export const TALKERS: readonly { id: string; label: string; name: string; command: string }[] = [
  { id: "claude", label: "Claude Code", name: "claude", command: "claude -p" },
  { id: "codex", label: "Codex", name: "codex", command: "codex exec -" },
  { id: "ollama", label: "Ollama", name: "local", command: "ollama run llama3.2" },
  { id: "mine", label: "My own program", name: "helper", command: "./helper.sh" },
];

export const MAX_OWN_NAME = 48;

/** What a person types, as a name Semper keeps: "My Blog" is my-blog. */
export function ownName(typed: string, fallback: string): string {
  const slug = typed
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, MAX_OWN_NAME)
    .replace(/-+$/, "");
  return slug || fallback;
}

/** One word for a shell: as it is when that is safe, else in quotes. */
function word(s: string, windows: boolean): string {
  if (windows) return /^[\w.:\\/-]+$/.test(s) ? s : `"${s}"`;
  return /^[\w.:/@%+=,-]+$/.test(s) ? s : `'${s.replaceAll("'", `'\\''`)}'`;
}

/** A path for a shell, short when it is in the person's home: ~/.semper/bin/semper. */
function path(p: string, c: OwnCommand): string {
  const home = c.userHome.replace(/\/+$/, "");
  if (!c.windows && home !== "" && p.startsWith(`${home}/`)) {
    const rest = p.slice(home.length);
    if (/^[\w./-]+$/.test(rest)) return `~${rest}`;
  }
  return word(p, c.windows);
}

/** The semper command as a shell starts it, with its home when that is not the usual one. */
export function semperCommand(c: OwnCommand): string {
  if (c.home === "") return path(c.command, c);
  if (c.windows) return `set "SEMPER_HOME=${c.home}" && ${path(c.command, c)}`;
  return `SEMPER_HOME=${path(c.home, c)} ${path(c.command, c)}`;
}

/** What a person typed as a command, whole after "--": more than one command goes through a shell. */
export function asOneCommand(typed: string, windows: boolean): string {
  const t = typed.trim();
  if (!/[|&;<>`]|\$\(|^\w+=/.test(t)) return t;
  return windows ? `cmd /c "${t}"` : `sh -c '${t.replaceAll("'", `'\\''`)}'`;
}

export function runLine(c: OwnCommand, name: string, command: string): string {
  return `${semperCommand(c)} bot run ${ownName(name, "backup")} -- ${asOneCommand(command || "./backup.sh", c.windows)}`;
}

export function listenLine(c: OwnCommand, name: string, command: string): string {
  return `${semperCommand(c)} bot listen ${ownName(name, "helper")} --remember -- ${asOneCommand(command || "./helper.sh", c.windows)}`;
}

/** Inside a script `semper bot run` started, neither needs the bot's name. */
export function insideLines(c: OwnCommand): { report: string; ask: string } {
  const semper = path(c.command, c);
  return c.windows
    ? { report: `${semper} bot report "Copied 312 files"`, ask: `${semper} bot ask "Delete the old copies?" --option Yes --option No` }
    : { report: `${semper} bot report "Copied 312 files"`, ask: `answer=$(${semper} bot ask "Delete the old copies?" --option Yes --option No)` };
}

/**
 * One command for every coding agent here (DECISIONS 386): it finds them,
 * shows what it will run, and asks before it adds Semper to any.
 */
export function connectLine(c: OwnCommand): string {
  return `${semperCommand(c)} connect`;
}

/** The command that adds Semper to one agent, for a person who runs it themselves. */
export function agentLines(c: OwnCommand): readonly { id: string; label: string; line: string }[] {
  const semper = path(c.command, c);
  const env = c.home === "" ? "" : `SEMPER_HOME=${path(c.home, { ...c, userHome: "" })}`;
  return [
    { id: "claude", label: "Claude Code", line: `claude mcp add -s user semper ${env ? `-e ${env} ` : ""}-- ${semper} bot mcp` },
    { id: "codex", label: "Codex", line: `codex mcp add ${env ? `--env ${env} ` : ""}semper -- ${semper} bot mcp` },
  ];
}

/** The same for any other agent, as most keep it in their settings. */
export function agentJson(c: OwnCommand): string {
  const semper = { command: c.command, args: ["bot", "mcp"], ...(c.home === "" ? {} : { env: { SEMPER_HOME: c.home } }) };
  return JSON.stringify({ mcpServers: { semper } }, null, 2);
}

/** The message an agent sets itself up with. */
export function agentMessage(c: OwnCommand): string {
  const env = c.home === "" ? "" : ` with SEMPER_HOME=${c.home} in its environment,`;
  return `Connect yourself to Semper, the app on this computer where I follow my agents and answer them.

Add an MCP server named "semper" to your own settings, for all my projects. It runs over stdio,${env} with this command:

${word(c.command, c.windows)} bot mcp

It needs no key and no sign-in. If its tools show up only after a restart, tell me so. Then:

${FIRST_WORDS}`;
}

/** The person's own bots, those that listen now first. */
export function ownBotsOf(bots: readonly Bot[]): Bot[] {
  return bots.filter((b) => b.provider === LOCAL_PROVIDER && !b.gone);
}

/** The bot that said something since the person began: a new one before one that was here. */
export function firstWord(bots: readonly Bot[], known: ReadonlySet<string>, since: Date): Bot | undefined {
  const spoke = ownBotsOf(bots).filter((b) => (toDate(b.lastActivityAt)?.getTime() ?? 0) > since.getTime() || !known.has(b.botKey));
  return spoke.find((b) => !known.has(b.botKey)) ?? spoke[0];
}

/**
 * True for a bot that only reports and asks, such as a script: none of its
 * chats takes a message, so words written to it would wait for nobody.
 */
export function onlyReports(bot: Pick<Bot, "provider" | "route">, chats: readonly Pick<Chat, "writable">[]): boolean {
  return bot.provider === LOCAL_PROVIDER && bot.route !== "listening" && chats.length > 0 && chats.every((c) => !c.writable);
}

/** The row in Settings, Connections: there is nothing to turn on, so it is ready from the start. */
export function ownConnection(status: ProviderStatus | undefined, bots: readonly Bot[]): ConnectionView {
  const own = ownBotsOf(bots);
  const action = { kind: "guide", label: own.length === 0 ? "Connect one" : "Connect another", disabled: false } as const;
  if (status?.health === ProviderHealth.STOPPED) return { light: "failed", state: "Stopped", line: status.reason, action };
  if (own.length === 0) return { light: "quiet", state: "Ready", line: "An agent, a script, a cron job or your own code on this computer. One line, no key.", action };
  const listening = own.filter((b) => b.route === "listening").length;
  const line = own.length === 1 ? `${own[0]!.name} reports to Semper.` : `${own.length} bots report to Semper.`;
  const hears = listening === 0 ? "" : listening === 1 && own.length === 1 ? " It listens now." : listening === 1 ? " 1 listens now." : ` ${listening} listen now.`;
  return { light: "ran", state: "On", line: line + hears, action };
}
