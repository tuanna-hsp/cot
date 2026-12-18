import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Link, useNavigate } from "react-router";
import { defaultEnvironment, get, installable, post, type AuthStatus, type Environment, type Harness, type HarnessOptions, type RepoPick, type Session } from "../lib/api";
import { useDraft } from "../lib/draft";
import { useImages } from "../lib/images";
import { AttachButton, Attachments } from "../components/Attachments";
import { choosable, OptionSelects } from "../components/Options";
import { RepoPicker } from "../components/RepoPicker";
import { Button, cx, ErrorText, Inline, pillSelectCls, quietPillCls, quietSelectCls, Spinner } from "../components/ui";
import { environmentLink } from "./Environments";
import { settingsLink } from "./Settings";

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

// The home page: say what you want done; Cot prepares a private sandbox from
// the environment for it, and installs the agent there if needed.
export function NewSessionPage() {
  const qc = useQueryClient();
  const nav = useNavigate();
  const environments = useQuery({ queryKey: ["environments"], queryFn: () => get<Environment[]>("/environments") });
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const auth = useQuery({ queryKey: ["auth"], queryFn: () => get<AuthStatus[]>("/auth") });
  const [prompt, setPrompt] = useDraft("new", "");
  const img = useImages();
  const [envPick, setEnv] = useState(remember.get("environment"));
  const [agentPick, setAgent] = useState(remember.get("agent"));

  const envs = (environments.data ?? []).map((t) => t.name);
  const env = envs.includes(envPick) ? envPick : envs.includes(defaultEnvironment) ? defaultEnvironment : envs[0];
  const agents = (harnesses.data ?? []).filter((h) => h.acp_command?.length);
  const connected = (h: Harness) => h.strategy !== "env_token" || h.optional || !!auth.data?.find((a) => a.id === h.id)?.connection;
  const agent = agents.find((h) => h.id === agentPick) ?? agents.find((h) => h.id === "claude") ?? agents.find(installable) ?? agents[0];

  const [repos, setRepos] = useState<RepoPick[]>([]);
  useEffect(() => { if (env) setRepos(rememberedRepos(env)); }, [env]);

  const ready = !!env && !!agent && connected(agent);

  // The agent says what it offers when it starts. Before the first session,
  // cotd starts it once on the side to ask. Model and effort start as last
  // used; the permission mode does not.
  const [learning, setLearning] = useState<Record<string, boolean>>({});
  const known = useQuery({
    queryKey: ["harness-options"], queryFn: () => get<HarnessOptions>("/harness-options"), staleTime: 0,
    refetchInterval: (q) => (agent && learning[agent.id] && !q.state.data?.[agent.id] ? 2000 : false),
  });
  const options = agent && known.data?.[agent.id];
  const unknown = ready && known.isSuccess && !options;
  useEffect(() => {
    if (!unknown || !agent) return;
    const id = agent.id;
    let stop: number | undefined;
    // Not known yet is the usual state: a failure only means no picker.
    post(`/harness-options/${id}`, { environment: env }).then(() => {
      setLearning((l) => ({ ...l, [id]: true }));
      // The first sandbox may install the agent; give up after cotd does.
      stop = window.setTimeout(() => setLearning((l) => ({ ...l, [id]: false })), 5 * 60_000);
    }, () => {});
    return () => window.clearTimeout(stop);
  }, [unknown, agent?.id, env]); // eslint-disable-line react-hooks/exhaustive-deps
  const [config, setConfig] = useState<Record<string, string>>({});
  const [mode, setMode] = useState("");
  useEffect(() => { setConfig({}); setMode(""); }, [agent?.id]);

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
    <option key={h.id} value={h.id}>
      {h.display_name.replace(/ \(test agent, no AI\)$/, " (no AI)")}{connected(h) ? "" : " (not connected)"}
    </option>
  );

  if (harnesses.isLoading || auth.isLoading || environments.isLoading) return <div className="h-full p-7 text-ink-soft md:railless:pt-14"><Spinner /></div>;
  return (
    <div className="h-full overflow-y-auto">
      <div data-tauri-drag-region className="mx-auto flex min-h-full max-w-2xl flex-col justify-center px-5 py-10 sm:px-7">
        <>
            <h1 className="mb-7 text-display text-balance">What should the agent work on?</h1>
            <ErrorText error={environments.error ?? harnesses.error ?? auth.error} />
            <form
              className="space-y-3"
              onSubmit={(e) => {
                e.preventDefault();
                submit();
              }}
            >
              {/* Where it works: the environment, and the repositories. */}
              <div className="relative flex flex-wrap items-center gap-2">
                {envs.length > 1 && (
                  <label className="flex items-center gap-1.5 text-caption text-ink-soft">
                    Environment
                    <select className={cx(pillSelectCls, "text-label")} value={env ?? ""} onChange={(e) => setEnv(e.target.value)}>
                      {envs.map((t) => <option key={t}>{t}</option>)}
                    </select>
                  </label>
                )}
                {envs.length === 1 && env && <Link to={environmentLink(env)} className="text-caption text-ink-soft hover:text-ink">Environment {env}</Link>}
                <RepoPicker value={repos} onChange={setRepos} github={!!auth.data?.find((a) => a.id === "gh")?.connection} inRow />
              </div>
              <div className="rounded-tile bg-raised p-2 shadow-edge has-[textarea:focus-visible]:outline-1 has-[textarea:focus-visible]:-outline-offset-1 has-[textarea:focus-visible]:outline-ink-soft" {...img.drop}>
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
                    <select aria-label="Agent" className={quietSelectCls} value={agent?.id ?? ""} onChange={(e) => setAgent(e.target.value)}>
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
                    {!options && agent && learning[agent.id] && (
                      <span role="status" className={cx(quietPillCls, "text-ink-soft")}><Spinner className="size-3.5" />Loading models…</span>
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
      </div>
    </div>
  );
}
