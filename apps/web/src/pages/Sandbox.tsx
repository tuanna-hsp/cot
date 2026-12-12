import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link, NavLink, useLocation, useNavigate, useParams } from "react-router";
import { del, get, post, type Harness, type Session } from "../lib/api";
import { Badge, Button, cx, Empty, ErrorText, Field, inputCls, Modal, Spinner, timeAgo, useToast } from "../components/ui";
import { Thread } from "../components/Thread";
import { Terminal } from "../components/Terminal";
import { SandboxActions, useSandboxes } from "./Sandboxes";

function NewSessionModal({ sandbox, onClose }: { sandbox: string; onClose: () => void }) {
  const qc = useQueryClient();
  const nav = useNavigate();
  const hs = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const agents = (hs.data ?? []).filter((h) => h.acp_command?.length);
  const [harness, setHarness] = useState("");
  const [cwd, setCwd] = useState("/home/dev");
  const create = useMutation({
    mutationFn: () => post<Session>(`/sandboxes/${sandbox}/sessions`, { harness: harness || agents[0]?.id, cwd }),
    onSuccess: (s) => {
      qc.invalidateQueries({ queryKey: ["sessions", sandbox] });
      onClose();
      nav(`/sandboxes/${sandbox}/sessions/${s.id}`);
    },
  });
  const chosen = agents.find((h) => h.id === (harness || agents[0]?.id));
  return (
    <Modal title="New agent session" onClose={onClose}>
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault();
          create.mutate();
        }}
      >
        <Field label="Agent" hint={chosen?.install_hint ? <>The template needs its adapter: <code>{chosen.install_hint}</code></> : undefined}>
          <select className={inputCls} value={harness || agents[0]?.id || ""} onChange={(e) => setHarness(e.target.value)}>
            {agents.map((h) => (
              <option key={h.id} value={h.id}>
                {h.display_name}
              </option>
            ))}
          </select>
        </Field>
        <Field label="Working directory">
          <input className={cx(inputCls, "font-mono")} value={cwd} onChange={(e) => setCwd(e.target.value)} />
        </Field>
        <ErrorText error={create.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" variant="primary" busy={create.isPending}>
            Start session
          </Button>
        </div>
      </form>
    </Modal>
  );
}

function SessionItem({ s, sandbox }: { s: Session; sandbox: string }) {
  const qc = useQueryClient();
  const toast = useToast();
  const nav = useNavigate();
  const { sid } = useParams();
  const remove = useMutation({
    mutationFn: () => del(`/sessions/${s.id}`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["sessions", sandbox] });
      if (sid === s.id) nav(`/sandboxes/${sandbox}`);
    },
    onError: (e) => toast((e as Error).message, "error"),
  });
  return (
    <NavLink
      to={`/sandboxes/${sandbox}/sessions/${s.id}`}
      className={({ isActive }) =>
        cx("group block rounded-md px-3 py-2", isActive ? "bg-slate-800" : "hover:bg-slate-800/50")
      }
    >
      <div className="flex items-center gap-2">
        <span className="min-w-0 flex-1 truncate text-sm text-slate-200">{s.title || "New conversation"}</span>
        <button
          className="hidden text-xs text-slate-500 hover:text-rose-300 group-hover:block"
          title="Delete session"
          onClick={(e) => {
            e.preventDefault();
            if (confirm("Delete this conversation and its history?")) remove.mutate();
          }}
        >
          ✕
        </button>
      </div>
      <div className="mt-0.5 flex items-center gap-2 text-xs text-slate-500">
        <span>{s.harness}</span>
        <span>·</span>
        <span>{timeAgo(s.updated_at)}</span>
        {s.status !== "ended" && s.status !== "idle" && <Badge status={s.status} />}
      </div>
    </NavLink>
  );
}

export function SandboxPage() {
  const { name = "", sid } = useParams();
  const loc = useLocation();
  const terminal = loc.pathname.endsWith("/terminal");
  const sbx = useSandboxes();
  const x = sbx.data?.find((s) => s.name === name);
  const sessions = useQuery({
    queryKey: ["sessions", name],
    queryFn: () => get<Session[]>(`/sandboxes/${name}/sessions`),
    refetchInterval: 5000,
    enabled: !!x,
  });
  const [newOpen, setNewOpen] = useState(false);

  if (sbx.isLoading) return <div className="p-6"><Spinner /></div>;
  if (!x)
    return (
      <div className="p-6">
        <Empty title={`No sandbox named ${name}`}>
          <Link className="text-sky-300" to="/sandboxes">Back to sandboxes</Link>
        </Empty>
      </div>
    );
  const running = x.status === "running";
  return (
    <div className="flex h-full flex-col">
      <div className="flex flex-wrap items-center gap-3 border-b border-slate-800 px-5 py-3">
        <Link to="/sandboxes" className="text-sm text-slate-500 hover:text-slate-300">Sandboxes /</Link>
        <h1 className="text-base font-semibold">{x.name}</h1>
        <Badge status={x.status} />
        <span className="text-xs text-slate-500">from <span className="font-mono">{x.snapshot}</span></span>
        <div className="ml-auto"><SandboxActions x={x} compact /></div>
      </div>
      <div className="flex min-h-0 flex-1">
        <div className="flex w-64 shrink-0 flex-col border-r border-slate-800">
          <div className="flex flex-col gap-1 p-2">
            <Button variant="primary" size="sm" onClick={() => setNewOpen(true)} disabled={!running}>
              New session
            </Button>
            <NavLink
              to={`/sandboxes/${name}/terminal`}
              className={({ isActive }) =>
                cx("rounded-md px-3 py-2 text-sm", isActive ? "bg-slate-800 text-slate-100" : "text-slate-300 hover:bg-slate-800/50",
                  !running && "pointer-events-none opacity-50")
              }
            >
              ▸_ Terminal
            </NavLink>
          </div>
          <div className="px-4 pb-1 pt-2 text-[10px] font-semibold uppercase tracking-wider text-slate-500">Sessions</div>
          <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2" data-testid="session-list">
            {sessions.data?.length === 0 && <p className="px-3 py-2 text-xs text-slate-500">No sessions yet.</p>}
            {sessions.data?.map((s) => <SessionItem key={s.id} s={s} sandbox={name} />)}
          </div>
        </div>
        <div className="min-w-0 flex-1">
          {terminal ? (
            running ? <Terminal kind="sandboxes" name={name} /> : <Stopped />
          ) : sid ? (
            <Thread key={sid} id={sid} />
          ) : (
            <div className="flex h-full items-center justify-center p-6">
              <div className="max-w-md text-center">
                <h2 className="text-base font-medium text-slate-200">Start working in {x.name}</h2>
                <p className="mt-2 text-sm text-slate-400">
                  Start an agent session to chat with a coding agent that works inside this sandbox, or open a terminal.
                </p>
                {!running && <p className="mt-2 text-sm text-amber-300">The sandbox is {x.status}. Start it first.</p>}
                <div className="mt-4 flex justify-center gap-2">
                  <Button variant="primary" onClick={() => setNewOpen(true)} disabled={!running}>New session</Button>
                  <Link to={`/sandboxes/${name}/terminal`}><Button disabled={!running}>Open terminal</Button></Link>
                </div>
              </div>
            </div>
          )}
        </div>
      </div>
      {newOpen && <NewSessionModal sandbox={name} onClose={() => setNewOpen(false)} />}
    </div>
  );
}

function Stopped() {
  return <div className="flex h-full items-center justify-center text-sm text-slate-400">The sandbox is not running.</div>;
}
