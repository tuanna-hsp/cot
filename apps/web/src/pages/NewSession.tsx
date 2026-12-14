import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Link, useNavigate } from "react-router";
import { get, installable, post, type AuthStatus, type Harness, type HarnessOptions, type RepoPick, type Session, type Snapshot, type Environment } from "../lib/api";
import { useDraft } from "../lib/draft";
import { useImages } from "../lib/images";
import { AttachButton, Attachments } from "../components/Attachments";
import { choosable, OptionSelects } from "../components/Options";
import { RepoPicker } from "../components/RepoPicker";
import { Button, cx, ErrorText, Inline, pillSelectCls, Spinner } from "../components/ui";
import { settingsLink } from "./Settings";
import { tip } from "../lib/keys";

const remember = {
  get: (k: string) => localStorage.getItem(`cot.${k}`) ?? "",
  set: (k: string, v: string) => localStorage.setItem(`cot.${k}`, v),
};

function rememberedRepos(env: string): RepoPick[] {
  try {
    const v = JSON.parse(remember.get(`repos.${env}`) || "[]");
    return Array.isArray(v) ? v : [];
  } catch {
    return [];
  }
}

// The agent's own default comes first. It stays "" so that the agent decides,
// also when its settings change.
export function modeChoices(m: NonNullable<HarnessOptions[string]["modes"]>) {
  const usual = m.availableModes.find((x) => x.id === m.currentModeId);
  return [{ id: "", name: usual ? usual.name : "Default mode" }, ...m.availableModes.filter((x) => x !== usual)];
}

// Sessions start from an environment's snapshot, so a new server needs both first.
function SetUpFirst({ envs }: { envs: Environment[] }) {
  const none = envs.length === 0;
  if (envs.some((t) => t.status === "creating")) {
    return (
      <>
        <h1 className="text-display text-balance">Your environment is being created</h1>
        <p className="mt-3 text-pretty text-ink-soft">This takes a minute or two. You can start sessions here as soon as it is ready.</p>
      </>
    );
  }
  return (
    <>
      <h1 className="text-display text-balance">{none ? "Create an environment first" : "Take a snapshot first"}</h1>
      <p className="mt-3 mb-7 text-pretty text-ink-soft">
        {none
          ? "Sessions start from an environment: a Linux setup with your agents and your project's tools."
          : `Sessions start from a snapshot, and ${envs.length === 1 ? `${envs[0].name} has` : "your environments have"} none yet. Install what your project needs in its shell, then take one.`}
      </p>
      <Link to={none ? "/settings/environments?new" : "/settings/environments"} className="inline-flex h-8 self-start items-center rounded-pill bg-ink px-3.5 text-label text-on-ink">
        {none ? "New environment" : "Go to Environments"}
      </Link>
    </>
  );
}

// The home page: say what you want done; Cot prepares a private copy of
// the environment for it.
export function NewSessionPage() {
  const qc = useQueryClient();
  const nav = useNavigate();
  const snaps = useQuery({ queryKey: ["snapshots"], queryFn: () => get<Snapshot[]>("/snapshots"), refetchInterval: (q) => (q.state.data?.length === 0 ? 3000 : false) });
  const noSnapshots = snaps.data?.length === 0;
  const environments = useQuery({ queryKey: ["environments"], queryFn: () => get<Environment[]>("/environments"), enabled: noSnapshots, refetchInterval: 3000 });
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const auth = useQuery({ queryKey: ["auth"], queryFn: () => get<AuthStatus[]>("/auth") });
  const [prompt, setPrompt] = useDraft("new", "");
  const img = useImages();
  const [envPick, setEnv] = useState(remember.get("environment"));
  const [agentPick, setAgent] = useState(remember.get("agent"));

  // One entry per environment; sessions use its latest snapshot.
  const envs = [...new Set((snaps.data ?? []).map((s) => s.environment))].sort();
  const env = envs.includes(envPick) ? envPick : envs[0];
  const agents = (harnesses.data ?? []).filter((h) => h.acp_command?.length);
  const connected = (h: Harness) => h.strategy !== "env_token" || h.optional || !!auth.data?.find((a) => a.id === h.id)?.connection;
  const snap = (snaps.data ?? []).filter((s) => s.environment === env).sort((a, b) => b.created_at.localeCompare(a.created_at))[0];
  const present = (h: Harness) => !installable(h) || !snap?.agents || snap.agents.includes(h.id);
  const usable = agents.filter(present);
  const agent = usable.find((h) => h.id === agentPick) ?? usable.find((h) => h.id === "claude") ?? usable.find(installable) ?? usable[0];

  const [repos, setRepos] = useState<RepoPick[]>([]);
  useEffect(() => { if (env) setRepos(rememberedRepos(env)); }, [env]);

  // The agent's options are known after its first session. Model and effort
  // start as last used; the permission mode does not.
  const known = useQuery({ queryKey: ["harness-options"], queryFn: () => get<HarnessOptions>("/harness-options"), staleTime: 0 });
  const options = agent && known.data?.[agent.id];
  const [config, setConfig] = useState<Record<string, string>>({});
  const [mode, setMode] = useState("");
  useEffect(() => { setConfig({}); setMode(""); }, [agent?.id]);

  const ready = !!env && !!agent && connected(agent);

  const start = useMutation({
    mutationFn: () =>
      post<Session>("/sessions", {
        environment: env,
        harness: agent!.id,
        prompt: prompt.trim() || undefined,
        images: img.images,
        repos,
        mode_id: mode || undefined,
        config: Object.fromEntries(choosable(options?.config).map((o) => [o.id, config[o.id] ?? o.currentValue])),
      }),
    onSuccess: (s) => {
      setPrompt("");
      remember.set("environment", env!);
      remember.set("agent", agent!.id);
      remember.set(`repos.${env}`, JSON.stringify(repos));
      qc.setQueryData(["session", s.id], s);
      qc.invalidateQueries({ queryKey: ["sessions"] });
      nav(`/sessions/${s.id}`);
    },
  });
  const submit = () => ready && !start.isPending && start.mutate();
  const agentOption = (h: Harness) => (
    <option key={h.id} value={h.id} disabled={!present(h)}>
      {h.display_name.replace(/ \(test agent, no AI\)$/, " (no AI)")}{!present(h) ? " (not in this environment)" : connected(h) ? "" : " (not connected)"}
    </option>
  );

  if (snaps.isLoading || harnesses.isLoading || auth.isLoading || environments.isLoading) return <div className="h-full p-7 text-ink-soft md:railless:pt-14"><Spinner /></div>;
  return (
    <div className="h-full overflow-y-auto">
      <div data-tauri-drag-region className="mx-auto flex min-h-full max-w-2xl flex-col justify-center px-5 py-10 sm:px-7">
        {noSnapshots ? (
          <>
            <ErrorText error={environments.error} />
            {environments.data && <SetUpFirst envs={environments.data} />}
          </>
        ) : (
          <>
            <h1 className="mb-7 text-display text-balance">What should the agent work on?</h1>
            <ErrorText error={snaps.error ?? harnesses.error ?? auth.error} />
            <form
              className="space-y-3"
              onSubmit={(e) => {
                e.preventDefault();
                submit();
              }}
            >
              {/* Where it works: the environment, and the repositories in it. */}
              <div className="relative flex flex-wrap items-center gap-2">
                <label className="flex items-center gap-1.5 text-caption text-ink-soft">
                  Environment
                  <select className={cx(pillSelectCls, "text-label font-normal")} value={env ?? ""} onChange={(e) => setEnv(e.target.value)}>
                    {envs.map((t) => <option key={t}>{t}</option>)}
                  </select>
                </label>
                <RepoPicker env={snap?.repos ?? []} value={repos} onChange={setRepos} github={!!auth.data?.find((a) => a.id === "gh")?.connection} inRow />
              </div>
              <div className="rounded-tile bg-raised p-2 shadow-hairline has-[textarea:focus-visible]:outline-1 has-[textarea:focus-visible]:-outline-offset-1 has-[textarea:focus-visible]:outline-ink-soft" {...img.drop}>
                <Attachments images={img.images} onRemove={img.remove} />
                <textarea
                  aria-label="First message"
                  className="min-h-28 w-full resize-y px-2 py-1.5 text-prose outline-none"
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
                <div className="flex items-end gap-2">
                  <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1">
                    <AttachButton onFiles={img.add} />
                    {/* Who works and how: the agent, then its model and mode. */}
                    <select aria-label="Agent" className={pillSelectCls} value={agent?.id ?? ""} onChange={(e) => setAgent(e.target.value)} {...tip("Agent")}>
                      {agents.filter((h) => h.strategy !== "none").map(agentOption)}
                      {agents.some((h) => h.strategy === "none") && <optgroup label="For testing">{agents.filter((h) => h.strategy === "none").map(agentOption)}</optgroup>}
                    </select>
                    {options && (
                      <OptionSelects
                        config={options.config}
                        values={config}
                        modes={options.modes && modeChoices(options.modes)}
                        mode={mode}
                        onConfig={(id, value) => setConfig((c) => ({ ...c, [id]: value }))}
                        onMode={setMode}
                      />
                    )}
                  </div>
                  <Button type="submit" variant="primary" busy={start.isPending} disabled={!ready}>
                    {start.isPending ? "Preparing…" : "Start session"}
                  </Button>
                </div>
              </div>
              {agent && !connected(agent) && (
                <p className="px-1 text-warning-text">
                  {agent.display_name} is not connected. <Link className="underline underline-offset-2" to={settingsLink("credentials")}>Connect it</Link> first.
                </p>
              )}
              {agent?.strategy === "dir_mount_rw" && !auth.data?.find((a) => a.id === agent.id)?.connection && <p className="px-1 text-ink-soft">First time with {agent.display_name}? <Inline text={agent.login_hint ?? ""} /></p>}
              <ErrorText error={start.error ?? img.error} />
            </form>
          </>
        )}
      </div>
    </div>
  );
}
