import { useEffect, useId, useState } from "react";
import { ConnectError } from "@connectrpc/connect";
import { MemberState, type Group } from "../gen/semper/v1/semper_pb";
import { useArchiveGroup, useSaveGroup, type SaveGroupInit } from "../lib/data";
import { MAX_GROUP } from "../lib/groups";
import { everyRow, type SidebarAgent, type SidebarGroups } from "../lib/sidebar";
import { AgentMark } from "./AgentMark";
import { LightShape } from "./Light";

interface Props {
  group: Group;
  agents: SidebarGroups;
  onClose: () => void;
}

/** What a group is now, as SaveGroup takes it. */
function asSave(g: Group): SaveGroupInit {
  return { groupId: g.id, name: g.name, memberBotKeys: g.members.map((m) => m.botKey), note: g.note, copiedFrom: g.copiedFrom, baseVersion: g.version };
}

function refusal(e: unknown): string {
  return e ? ConnectError.from(e).rawMessage : "";
}

/**
 * A group's details, in a panel beside its page: the name, the
 * members with their lights and state, Remove and Add agents, the note, and
 * Archive. Each change saves at once with the version on screen, so an edit
 * made on another device in between is refused; Undo puts the last change back.
 */
export function GroupDetails({ group, agents, onClose }: Props) {
  const id = useId();
  const save = useSaveGroup();
  const archive = useArchiveGroup();
  const [name, setName] = useState(group.name);
  const [note, setNote] = useState(group.note);
  const [adding, setAdding] = useState(false);
  const [confirming, setConfirming] = useState(false);
  // The group before the last change, for Undo.
  const [before, setBefore] = useState<SaveGroupInit | undefined>(undefined);
  // A save here, an Undo or another device changed it: show what it is now.
  useEffect(() => {
    setName(group.name);
    setNote(group.note);
  }, [group.version, group.name, group.note]);
  const byKey = new Map<string, SidebarAgent>(everyRow(agents).map((a) => [a.bot.botKey, a]));
  const keys = group.members.map((m) => m.botKey);
  const candidates = [...agents.agents, ...agents.hidden].filter((a) => !a.bot.isGroup && !a.bot.gone && !keys.includes(a.bot.botKey));

  const change = (next: Partial<SaveGroupInit>) => {
    const was = asSave(group);
    save.mutate({ ...was, ...next }, { onSuccess: () => setBefore(was) });
  };
  const undo = () => {
    if (!before) return;
    save.mutate({ ...before, baseVersion: group.version }, { onSuccess: () => setBefore(undefined) });
  };
  const error = refusal(save.error) || refusal(archive.error);

  return (
    <aside className="about" aria-label={`${group.name} details`}>
      <header className="about-head">
        <div className="about-who">
          <h2>{group.name}</h2>
          <p>{group.members.length === 1 ? "Saved group of 1 agent" : `Saved group of ${group.members.length} agents`}</p>
        </div>
        <button type="button" className="button button-quiet" aria-label="Close details" onClick={onClose}>
          Close
        </button>
      </header>

      <div className="about-body">
        {error ? (
          <p className="field-error" role="alert">
            {error}
          </p>
        ) : before && !save.isPending ? (
          <p className="group-saved" role="status">
            Saved.{" "}
            <button type="button" className="text-action" onClick={undo}>
              Undo
            </button>
          </p>
        ) : null}

        <section className="about-section">
          <div className="field">
            <label htmlFor={`${id}-name`}>Name</label>
            <input
              id={`${id}-name`}
              className="input"
              value={name}
              maxLength={60}
              disabled={group.archived}
              onChange={(e) => setName(e.target.value)}
              onBlur={() => name.trim() !== group.name && name.trim() !== "" && change({ name: name.trim() })}
            />
          </div>
        </section>

        <section className="about-section">
          <h3>Agents</h3>
          <ul className="group-members" aria-label="Agents">
            {group.members.map((m) => {
              const a = byKey.get(m.botKey);
              const label = a?.bot.name ?? m.botKey.split(":").pop() ?? m.botKey;
              return (
                <li key={m.botKey} className="group-member" data-state={m.state === MemberState.GONE ? "gone" : undefined}>
                  <span className="light-slot">{a ? <LightShape state={a.light} /> : null}</span>
                  <span className="group-member-name">
                    {a ? <AgentMark bot={a.bot} members={a.members} /> : null}
                    {label}
                  </span>
                  <span className="group-member-why">{m.why || a?.lightWords || ""}</span>
                  {!group.archived ? (
                    <button
                      type="button"
                      className="text-action"
                      aria-label={`Remove ${label}`}
                      disabled={group.members.length <= 1 || save.isPending}
                      onClick={() => change({ memberBotKeys: keys.filter((k) => k !== m.botKey) })}
                    >
                      Remove
                    </button>
                  ) : null}
                </li>
              );
            })}
          </ul>
          {!group.archived ? (
            adding ? (
              <div className="group-add">
                {keys.length >= MAX_GROUP ? (
                  <p className="about-empty">A group holds at most {MAX_GROUP} agents. Remove one to add another.</p>
                ) : candidates.length === 0 ? (
                  <p className="about-empty">Every agent Semper can message is in this group.</p>
                ) : (
                  <ul className="group-add-list" aria-label="Agents to add">
                    {candidates.map((a) => (
                      <li key={a.bot.botKey}>
                        <button
                          type="button"
                          className="group-add-option"
                          aria-label={`Add ${a.bot.name}`}
                          disabled={save.isPending}
                          onClick={() => change({ memberBotKeys: [...keys, a.bot.botKey] })}
                        >
                          <span className="light-slot">
                            <LightShape state={a.light} />
                          </span>
                          <AgentMark bot={a.bot} members={a.members} />
                          {a.bot.name}
                        </button>
                      </li>
                    ))}
                  </ul>
                )}
                <button type="button" className="button button-quiet" onClick={() => setAdding(false)}>
                  Done
                </button>
              </div>
            ) : (
              <button type="button" className="button" onClick={() => setAdding(true)}>
                Add agents
              </button>
            )
          ) : null}
        </section>

        <section className="about-section">
          <div className="field">
            <label htmlFor={`${id}-note`}>Note</label>
            <textarea
              id={`${id}-note`}
              className="input group-note-input"
              value={note}
              rows={3}
              maxLength={2000}
              disabled={group.archived}
              placeholder="Goes above each message sent to the group"
              onChange={(e) => setNote(e.target.value)}
              onBlur={() => note !== group.note && change({ note })}
            />
          </div>
          <p className="about-note">Each agent sees it above your message. You can leave it out of one send.</p>
          {group.copiedFrom.startsWith("batch:") ? <p className="about-note">Saved from a message to several agents.</p> : null}
        </section>

        <section className="about-section">
          {group.archived ? (
            <p className="about-note">Archived. Past sends keep its name.</p>
          ) : confirming ? (
            <div className="deadline-confirm">
              <p>Archive {group.name}? Past sends keep its name.</p>
              <div className="deadline-actions">
                <button
                  type="button"
                  className="button"
                  disabled={archive.isPending}
                  onClick={() => archive.mutate({ groupId: group.id, archived: true }, { onSuccess: () => setConfirming(false) })}
                >
                  Archive it
                </button>
                <button type="button" className="button button-quiet" onClick={() => setConfirming(false)}>
                  Keep it
                </button>
              </div>
            </div>
          ) : (
            <button type="button" className="button button-quiet" onClick={() => setConfirming(true)}>
              Archive
            </button>
          )}
        </section>
      </div>
    </aside>
  );
}
