import { useSearch } from "@tanstack/react-router";
import { Launcher } from "../components/Launcher";
import { Topbar } from "../components/Topbar";
import { useSnapshot } from "../lib/data";
import { LoadError, Loading } from "./Loading";

/** /new: start a chat with any agent from one large box. */
export function NewChat() {
  const snap = useSnapshot();
  // From Groups' "Quick group": the picker opens, to add agents (DECISIONS 146).
  const several = useSearch({ strict: false, select: (s: { several?: 1 }) => s.several === 1 });
  let content;
  if (snap.isPending) content = <Loading />;
  else if (snap.isError) content = <LoadError error={snap.error} />;
  else
    content = (
      <div className="launcher-center column">
        <h2 className="launcher-title">Ask an agent</h2>
        <Launcher variant="full" startPicking={several} />
      </div>
    );
  return (
    <>
      <Topbar>
        <div className="topbar-name">
          <h1>New chat</h1>
        </div>
      </Topbar>
      <div className="view-scroll launcher-view">{content}</div>
    </>
  );
}
