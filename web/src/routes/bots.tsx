import { useEffect, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import type { ListSemperBotsResponse, SemperBot } from "../gen/semper/v1/semper_pb";
import { BotForm } from "../components/BotForm";
import { ConnectOwnBot } from "../components/OwnBots";
import { Topbar } from "../components/Topbar";
import { queryKeys, useSemperBots, useSnapshot } from "../lib/data";
import { LoadError, Loading } from "./Loading";

/** How often New bot looks for the bot among the agents, once it is kept. */
const LOOK_EVERY = 400;

/** What a Semper without bots of its own says, or a read that failed. */
function Failed({ title, error }: { title: string; error: unknown }) {
  const none = error instanceof ConnectError && error.code === Code.Unimplemented;
  if (!none) return <LoadError error={error} />;
  return (
    <>
      <Head title={title} />
      <div className="state-line">
        <p>This Semper has no bots of its own.</p>
        <p>
          <Link to="/">Go to the Inbox</Link>
        </p>
      </div>
    </>
  );
}

function Head({ title }: { title: string }) {
  return (
    <Topbar>
      <div className="topbar-name">
        <h1>{title}</h1>
      </div>
    </Topbar>
  );
}

/** Goes to a bot's page as soon as the agents have it: a new one takes a moment to show. */
function useGoToBot(): [string | undefined, (b: SemperBot) => void] {
  const [key, setKey] = useState<string | undefined>(undefined);
  const snap = useSnapshot();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const there = key !== undefined && (snap.data?.bots ?? []).some((b) => b.botKey === key);
  useEffect(() => {
    if (key === undefined) return;
    if (there) {
      void navigate({ to: "/agent/$botKey", params: { botKey: key } });
      return;
    }
    const t = setInterval(() => void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }), LOOK_EVERY);
    return () => clearInterval(t);
  }, [key, there, navigate, queryClient]);
  return [key, (b) => setKey(b.botKey)];
}

/** /bots/new: a bot of your own (DECISIONS 339). */
export function NewBot() {
  const setup = useSemperBots();
  const [going, go] = useGoToBot();
  if (setup.isPending) return <Loading />;
  if (setup.isError) return <Failed title="New bot" error={setup.error} />;
  return (
    <>
      <Head title="New bot" />
      <div className="view-scroll">
        <p className="column bot-have">
          Have a bot already? <Link to="/bots/connect">Connect one you have</Link>
        </p>
        <BotForm setup={setup.data} onSaved={go} leaving={going !== undefined} />
      </div>
    </>
  );
}

/** /bots/connect: a bot the person has already, on this computer (DECISIONS 353). */
export function ConnectBot() {
  return (
    <>
      <Head title="Connect your own bot" />
      <div className="view-scroll">
        <div className="column page group-new bot-form">
          <p className="settings-lead">
            Anything that runs on this computer. One line connects it: no key, no sign-in, nothing to turn on. Its work, its questions and your answers are then
            here with all the others.
          </p>
          <ConnectOwnBot />
        </div>
      </div>
    </>
  );
}

/** /agent/$botKey/edit: a Semper bot's settings. */
export function EditBot() {
  const { botKey } = useParams({ from: "/agent/$botKey/edit" });
  const setup = useSemperBots();
  if (setup.isPending) return <Loading />;
  if (setup.isError) return <Failed title="Edit a bot" error={setup.error} />;
  const bot = setup.data.bots.find((b) => b.botKey === botKey);
  if (!bot) {
    return (
      <>
        <Head title="Edit a bot" />
        <div className="state-line">
          <p>This is not a bot Semper runs, so its settings are in its own app.</p>
          <p>
            <Link to="/agent/$botKey" params={{ botKey }}>
              Go to its page
            </Link>
          </p>
        </div>
      </>
    );
  }
  return <Editing key={bot.id} bot={bot} setup={setup.data} />;
}

function Editing({ bot, setup }: { bot: SemperBot; setup: ListSemperBotsResponse }) {
  const navigate = useNavigate();
  // The form keeps the version it started from: a change made elsewhere since is refused, not overwritten.
  const [start] = useState(bot);
  const back = { to: "/agent/$botKey", params: { botKey: bot.botKey } } as const;
  return (
    <>
      <Head title={`Edit ${bot.name}`} />
      <div className="view-scroll">
        <BotForm setup={setup} bot={start} onSaved={() => void navigate(back)}>
          <Link {...back} className="button button-quiet">
            Cancel
          </Link>
        </BotForm>
      </div>
    </>
  );
}
