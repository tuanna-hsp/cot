import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { get, post, type AuthStatus, type Harness, type Session, type Snapshot } from "../lib/api";
import { Button, Empty, ErrorText, inputCls, Spinner } from "../components/ui";

const remember = {
  get: (k: string) => localStorage.getItem(`twinbox.${k}`) ?? "",
  set: (k: string, v: string) => localStorage.setItem(`twinbox.${k}`, v),
};

// The home page: say what you want done; Twinbox prepares a private copy of
// the environment for it.
export function NewSessionPage() {
  const qc = useQueryClient();
  const nav = useNavigate();
  const snaps = useQuery({ queryKey: ["snapshots"], queryFn: () => get<Snapshot[]>("/snapshots") });
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const auth = useQuery({ queryKey: ["auth"], queryFn: () => get<AuthStatus[]>("/auth") });
  const [prompt, setPrompt] = useState("");
  const [envPick, setEnv] = useState(remember.get("environment"));
  const [agentPick, setAgent] = useState(remember.get("agent"));

  // One entry per template; sessions use its latest snapshot.
  const envs = [...new Set((snaps.data ?? []).map((s) => s.template))].sort();
  const env = envs.includes(envPick) ? envPick : envs[0];
  const agents = (harnesses.data ?? []).filter((h) => h.acp_command?.length);
  const connected = (h: Harness) => h.strategy !== "env_token" || !!auth.data?.find((a) => a.id === h.id)?.connection;
  const agent = agents.find((h) => h.id === agentPick) ?? agents.find((h) => h.id === "claude") ?? agents[0];
  const ready = !!env && !!agent && connected(agent);

  const start = useMutation({
    mutationFn: () => post<Session>("/sessions", { template: env, harness: agent!.id, prompt: prompt.trim() || undefined }),
    onSuccess: (s) => {
      remember.set("environment", env!);
      remember.set("agent", agent!.id);
      qc.setQueryData(["session", s.id], s);
      qc.invalidateQueries({ queryKey: ["sessions"] });
      nav(`/sessions/${s.id}`, { state: { prompt: prompt.trim() } });
    },
  });
  const submit = () => ready && !start.isPending && start.mutate();

  if (snaps.isLoading || harnesses.isLoading || auth.isLoading) return <div className="p-6"><Spinner /></div>;
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto flex min-h-full max-w-2xl flex-col justify-center px-6 py-10">
        <h1 className="text-xl font-semibold text-slate-100">What should the agent work on?</h1>
        <p className="mb-5 mt-1 text-sm text-slate-400">Each session gets its own private copy of the environment, so sessions never affect each other.</p>
        <ErrorText error={snaps.error ?? harnesses.error ?? auth.error} />
        {snaps.data && envs.length === 0 ? (
          <Empty title="Set up an environment first">
            Create a template, install what your project needs in its terminal, then take a snapshot.
            <div className="mt-4"><Link to="/templates"><Button variant="primary">Go to Templates</Button></Link></div>
          </Empty>
        ) : (
          <form
            className="space-y-3"
            onSubmit={(e) => {
              e.preventDefault();
              submit();
            }}
          >
            <textarea
              aria-label="First message"
              className={`${inputCls} min-h-32 resize-y text-[15px]`}
              placeholder="Describe a task, or leave this empty to start with a blank session"
              value={prompt}
              autoFocus
              disabled={start.isPending}
              onChange={(e) => setPrompt(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  submit();
                }
              }}
            />
            <div className="flex flex-wrap items-end gap-3">
              <label className="min-w-40 flex-1 text-xs text-slate-400">
                Environment
                <select className={`${inputCls} mt-1`} value={env ?? ""} onChange={(e) => setEnv(e.target.value)}>
                  {envs.map((t) => <option key={t}>{t}</option>)}
                </select>
              </label>
              <label className="min-w-40 flex-1 text-xs text-slate-400">
                Agent
                <select className={`${inputCls} mt-1`} value={agent?.id ?? ""} onChange={(e) => setAgent(e.target.value)}>
                  {agents.map((h) => (
                    <option key={h.id} value={h.id}>
                      {h.display_name}{connected(h) ? "" : " (not connected)"}
                    </option>
                  ))}
                </select>
              </label>
              <Button type="submit" variant="primary" busy={start.isPending} disabled={!ready}>
                {start.isPending ? "Preparing…" : "Start session"}
              </Button>
            </div>
            {agent && !connected(agent) && (
              <p className="text-sm text-amber-300">
                {agent.display_name} is not connected. <Link className="underline" to="/credentials">Add your token</Link> first.
              </p>
            )}
            {agent?.strategy === "dir_mount_rw" && <p className="text-xs text-slate-500">First time with {agent.display_name}? {agent.login_hint}</p>}
            <ErrorText error={start.error} />
          </form>
        )}
      </div>
    </div>
  );
}
