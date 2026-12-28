import { useId, useMemo, useState, type FormEvent } from "react";
import { ConnectError } from "@connectrpc/connect";
import { useNavigate } from "@tanstack/react-router";
import { AgentMark } from "../components/AgentMark";
import { LightShape } from "../components/Light";
import { Topbar } from "../components/Topbar";
import { useSaveGroup, useSnapshot } from "../lib/data";
import { MAX_GROUP } from "../lib/groups";
import { sidebarAgents } from "../lib/sidebar";
import { LoadError, Loading } from "./Loading";

/**
 * /groups/new: a name, the agents picked one by one (up to 10, from any
 * provider), and an optional note that goes above each message sent to it.
 */
export function NewGroup() {
  const snap = useSnapshot();
  const save = useSaveGroup();
  const navigate = useNavigate();
  const id = useId();
  const [name, setName] = useState("");
  const [note, setNote] = useState("");
  const [picked, setPicked] = useState<string[]>([]);
  const agents = useMemo(() => {
    if (!snap.data) return [];
    const all = sidebarAgents(snap.data);
    return [...all.agents, ...all.hidden].filter((a) => !a.bot.isGroup && !a.bot.gone);
  }, [snap.data]);

  if (snap.isPending) return <Loading />;
  if (snap.isError || !snap.data) return <LoadError error={snap.error} />;

  const full = picked.length >= MAX_GROUP;
  const toggle = (k: string) => setPicked((cur) => (cur.includes(k) ? cur.filter((x) => x !== k) : [...cur, k]));
  const canSave = name.trim() !== "" && picked.length > 0 && !save.isPending;
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!canSave) return;
    save.mutate(
      { name: name.trim(), memberBotKeys: picked, note },
      { onSuccess: (g) => g && void navigate({ to: "/group/$groupId", params: { groupId: g.id } }) },
    );
  };

  return (
    <>
      <Topbar>
        <div className="topbar-name">
          <h1>New group</h1>
        </div>
      </Topbar>
      <div className="view-scroll">
        <form className="column page group-new" onSubmit={onSubmit}>
          <p className="calm">A group is a name for agents you message together. Each agent still gets the message on its own, in its own thread.</p>
          <div className="field">
            <label htmlFor={`${id}-name`}>Name</label>
            <input id={`${id}-name`} className="input" value={name} maxLength={60} placeholder="Launch team" autoFocus onChange={(e) => setName(e.target.value)} />
          </div>
          <fieldset className="field">
            <legend>Agents, up to {MAX_GROUP}</legend>
            <ul className="group-new-agents" aria-label="Agents">
              {agents.map((a) => {
                const on = picked.includes(a.bot.botKey);
                return (
                  <li key={a.bot.botKey}>
                    <label className="group-new-agent">
                      <input type="checkbox" checked={on} disabled={!on && full} onChange={() => toggle(a.bot.botKey)} />
                      <span className="light-slot">
                        <LightShape state={a.light} />
                      </span>
                      <AgentMark bot={a.bot} members={a.members} />
                      {a.bot.name}
                    </label>
                  </li>
                );
              })}
            </ul>
            {full ? <p className="field-note">A group holds at most {MAX_GROUP} agents.</p> : null}
          </fieldset>
          <div className="field">
            <label htmlFor={`${id}-note`}>Note (optional)</label>
            <textarea
              id={`${id}-note`}
              className="input group-note-input"
              rows={3}
              maxLength={2000}
              value={note}
              placeholder="Goes above each message sent to the group"
              onChange={(e) => setNote(e.target.value)}
            />
          </div>
          {save.error ? (
            <p className="field-error" role="alert">
              {ConnectError.from(save.error).rawMessage}
            </p>
          ) : null}
          <div className="deadline-form-actions">
            <button type="submit" className="button button-primary" disabled={!canSave}>
              Save the group
            </button>
          </div>
        </form>
      </div>
    </>
  );
}
