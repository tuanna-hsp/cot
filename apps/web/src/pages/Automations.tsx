import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { del, get, installable, post, put, type AuthStatus, type Automation, type AutomationRun, type AutomationSpec, type GitHubTrigger, type Harness, type HarnessOptions, type RepoPick, type SlackTrigger, type Snapshot, type Trigger } from "../lib/api";
import { days, defaultPick, describe, fromCron, localZone, runTime, toCron, type Every, type Pick } from "../lib/schedule";
import { choosable, OptionSelects } from "../components/Options";
import { RepoPicker } from "../components/RepoPicker";
import { Badge, Button, Card, Caution, ConfirmModal, CopyButton, cx, Empty, ErrorText, Field, inputCls, textareaCls, Page, Spinner, timeAgo, useToast } from "../components/ui";
import { settingsLink } from "./Settings";
import { modeChoices } from "./NewSession";

type Req = {
  name: string; trigger: Trigger; schedule: string; timezone: string; enabled: boolean; spec: AutomationSpec;
  github?: GitHubTrigger; slack?: SlackTrigger;
  // Empty keeps the saved ones.
  slack_signing_secret?: string; slack_bot_token?: string;
};
// For controls that are as wide as their content.
const boxCls = inputCls.replace("w-full", "w-auto");

const reqOf = (a: Automation, enabled = a.enabled): Req => ({
  name: a.name, trigger: a.trigger, schedule: a.schedule, timezone: a.timezone, enabled, spec: a.spec,
  github: a.trigger_config.github, slack: a.trigger_config.slack,
});

// The GitHub events a trigger can start on, in the order shown.
const githubEvents: [string, string][] = [
  ["pull_request.opened", "Pull request opened"],
  ["pull_request.labeled", "Pull request labeled"],
  ["pull_request_review.submitted", "Pull request review submitted"],
  ["issues.opened", "Issue opened"],
  ["issues.labeled", "Issue labeled"],
  ["issue_comment.created", "Comment on an issue or pull request"],
  ["push", "Push to a branch"],
  ["workflow_run.failed", "Workflow run failed"],
];
// What GitHub's webhook form calls them.
const githubNames: Record<string, string> = {
  pull_request: "Pull requests", pull_request_review: "Pull request reviews", issues: "Issues",
  issue_comment: "Issue comments", push: "Pushes", workflow_run: "Workflow runs",
};

function triggerText(a: Automation) {
  if (a.trigger === "github") {
    const g = a.trigger_config.github;
    const names = (g?.events ?? []).map((e) => githubEvents.find(([k]) => k === e)?.[1] ?? e);
    return `On GitHub: ${names.join(", ").toLowerCase()}${g?.repo ? ` in ${g.repo}` : ""}`;
  }
  if (a.trigger === "slack") return "When someone mentions the Slack app or uses its command";
  return describe(a.schedule);
}

const ids = (text: string) => text.split(/[\s,]+/).filter(Boolean);

function RunLine({ run }: { run: AutomationRun }) {
  const when = <span className="text-ink-soft">{timeAgo(run.started_at)}{run.trigger === "manual" && " · by hand"}{run.detail && ` · ${run.detail}`}</span>;
  if (!run.session_id) {
    return <li className="flex flex-wrap gap-x-2">{when}<span className="text-danger-text">{run.error}</span></li>;
  }
  const status = run.session_status;
  return (
    <li className="flex flex-wrap items-center gap-x-2">
      {when}
      {status ? (
        <>
          <Link className="underline underline-offset-2" to={`/sessions/${run.session_id}`}>Open the session</Link>
          {status === "waiting_permission" ? <Badge status={status}>Waits for you</Badge> : status === "running" || status === "starting" ? <Badge status={status} /> : null}
        </>
      ) : <span className="text-ink-soft">session deleted</span>}
    </li>
  );
}

function AutomationCard({ a, agents }: { a: Automation; agents: Harness[] }) {
  const qc = useQueryClient();
  const nav = useNavigate();
  const toast = useToast();
  const refresh = () => qc.invalidateQueries({ queryKey: ["automations"] });
  const toggle = useMutation({ mutationFn: () => put(`/automations/${a.id}`, reqOf(a, !a.enabled)), onSuccess: refresh });
  const run = useMutation({
    mutationFn: () => post<AutomationRun>(`/automations/${a.id}/run`),
    onSuccess: (r) => {
      refresh();
      qc.invalidateQueries({ queryKey: ["sessions"] });
      if (r.session_id) nav(`/sessions/${r.session_id}`);
      else toast(r.error ?? "The run did not start");
    },
  });
  const agent = agents.find((h) => h.id === a.spec.harness)?.display_name ?? a.spec.harness;
  return (
    <Card className="p-4">
      <div className="flex flex-wrap items-start gap-x-3 gap-y-2">
        <div className="min-w-0 flex-1 basis-64">
          <Link to={`/automations/${a.id}`} className="text-title hover:underline hover:underline-offset-2">{a.name}</Link>
          <p className="text-ink-soft">
            {triggerText(a)}
            {a.enabled ? a.next_run_at && <> · next {runTime(a.next_run_at, a.timezone)}{a.timezone !== localZone() && ` (${a.timezone})`}</> : " · paused"}
          </p>
          <p className="text-caption text-ink-soft">{agent} in {a.spec.environment}{a.spec.repos?.length ? ` · ${a.spec.repos.map((r) => r.repo ?? r.path).join(", ")}` : ""}</p>
        </div>
        <span className="flex gap-1">
          <Button size="sm" variant="ghost" busy={toggle.isPending} onClick={() => toggle.mutate()} aria-label={`${a.enabled ? "Pause" : "Resume"} ${a.name}`}>{a.enabled ? "Pause" : "Resume"}</Button>
          <Button size="sm" busy={run.isPending} onClick={() => run.mutate()} aria-label={`Run ${a.name} now`}>Run now</Button>
        </span>
      </div>
      <ErrorText error={toggle.error ?? run.error} />
      {a.runs.length > 0 && (
        <ul className="mt-3 space-y-1 border-t border-line pt-3 text-caption">
          {a.runs.map((r) => <RunLine key={r.id} run={r} />)}
        </ul>
      )}
    </Card>
  );
}

export function AutomationsPage() {
  const q = useQuery({ queryKey: ["automations"], queryFn: () => get<Automation[]>("/automations"), refetchInterval: 15000 });
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  return (
    <Page title="Automations" subtitle="Sessions that start on a schedule or on a GitHub or Slack event. Each run appears in your session list, where you can take over."
      actions={<Link to="/automations/new" className="inline-flex h-8 items-center rounded-pill bg-ink px-3.5 text-label text-on-ink">New automation</Link>}>
      {q.isLoading && <Spinner />}
      <ErrorText error={q.error} />
      {q.data?.length === 0 && <Empty title="No automations yet.">For example, update dependencies every night, or fix the build when a workflow fails on GitHub.</Empty>}
      <div className="space-y-2.5">
        {q.data?.map((a) => <AutomationCard key={a.id} a={a} agents={harnesses.data ?? []} />)}
      </div>
    </Page>
  );
}

function ScheduleFields({ pick, onChange, zone }: { pick: Pick; onChange: (p: Pick) => void; zone: string }) {
  const cron = toCron(pick);
  const preview = useQuery({
    queryKey: ["schedule-preview", cron, zone],
    queryFn: () => post<{ next: string[] }>("/schedule-preview", { schedule: cron, timezone: zone }),
    enabled: cron !== "",
    retry: false,
  });
  const set = (p: Partial<Pick>) => onChange({ ...pick, ...p });
  return (
    <Field label="Schedule" hint={<>Times are in {zone}.</>}>
      <div className="flex flex-wrap items-center gap-2">
        <select aria-label="Runs" className={boxCls} value={pick.every}
          onChange={(e) => set({ every: e.target.value as Every, cron: e.target.value === "custom" ? cron : pick.cron })}>
          <option value="hour">Every hour</option>
          <option value="day">Every day</option>
          <option value="weekdays">Weekdays</option>
          <option value="week">Every week</option>
          <option value="custom">Custom (cron)</option>
        </select>
        {pick.every === "week" && (
          <select aria-label="Day" className={boxCls} value={pick.day} onChange={(e) => set({ day: +e.target.value })}>
            {days.map((d, i) => <option key={d} value={i}>on {d}</option>)}
          </select>
        )}
        {(pick.every === "day" || pick.every === "weekdays" || pick.every === "week") && (
          <input aria-label="Time" type="time" className={boxCls} value={pick.time} onChange={(e) => set({ time: e.target.value })} />
        )}
        {pick.every === "hour" && (
          <label className="flex items-center gap-2 text-ink-soft">at minute
            <input aria-label="Minute" type="number" min={0} max={59} className={cx(boxCls, "w-20")} value={pick.minute}
              onChange={(e) => set({ minute: Math.max(0, Math.min(59, Math.floor(+e.target.value || 0))) })} />
          </label>
        )}
        {pick.every === "custom" && (
          <input aria-label="Cron expression" className={cx(boxCls, "w-56 font-mono text-code")} spellCheck={false} placeholder="0 9 * * 1-5"
            value={pick.cron} onChange={(e) => set({ cron: e.target.value })} />
        )}
      </div>
      {pick.every === "custom" && <p className="mt-1 text-caption text-ink-soft">Minute, hour, day of the month, month and day of the week, such as <code className="font-mono">30 8 * * mon-fri</code>.</p>}
      {preview.error ? <p className="mt-1 text-caption text-danger-text">{(preview.error as Error).message.replace(/^invalid input: /, "")}</p>
        : preview.data && <p className="mt-1 text-caption text-ink-soft" data-testid="next-runs">Next: {preview.data.next.map((n) => runTime(n, zone)).join(" · ")}</p>}
    </Field>
  );
}

const codeCls = "font-mono text-code-small";

function GitHubFields({ value, onChange }: { value: GitHubTrigger; onChange: (g: GitHubTrigger) => void }) {
  const set = (p: Partial<GitHubTrigger>) => onChange({ ...value, ...p });
  const has = (...keys: string[]) => keys.some((k) => value.events.includes(k));
  return (
    <>
      <fieldset>
        <legend className="mb-1.5 text-label">Events</legend>
        <div className="grid gap-x-4 gap-y-1.5 sm:grid-cols-2">
          {githubEvents.map(([k, label]) => (
            <label key={k} className="flex items-center gap-2">
              <input type="checkbox" checked={value.events.includes(k)}
                onChange={(e) => set({ events: e.target.checked ? [...value.events, k] : value.events.filter((x) => x !== k) })} />
              {label}
            </label>
          ))}
        </div>
        <p className="mt-1.5 text-caption text-ink-soft">Only people with a place in the repository (owners, members, collaborators) start runs; bots never do.</p>
      </fieldset>
      <div className="flex flex-wrap gap-4">
        <Field label="Repository" hint="Empty: any repository that sends events to this hook.">
          <input className={cx(boxCls, "w-56")} spellCheck={false} placeholder="owner/name" value={value.repo ?? ""} onChange={(e) => set({ repo: e.target.value })} />
        </Field>
        {has("pull_request.labeled", "issues.labeled") && (
          <Field label="Label" hint="Empty: any label.">
            <input className={cx(boxCls, "w-40")} placeholder="cot" value={value.label ?? ""} onChange={(e) => set({ label: e.target.value })} />
          </Field>
        )}
        {has("push", "workflow_run.failed") && (
          <Field label="Branch" hint="Empty: any branch.">
            <input className={cx(boxCls, "w-40")} spellCheck={false} placeholder="main" value={value.branch ?? ""} onChange={(e) => set({ branch: e.target.value })} />
          </Field>
        )}
        {has("issue_comment.created", "pull_request_review.submitted") && (
          <Field label="Phrase" hint="Comments and reviews must contain it.">
            <input className={cx(boxCls, "w-40")} placeholder="@cot" value={value.phrase ?? ""} onChange={(e) => set({ phrase: e.target.value })} />
          </Field>
        )}
      </div>
    </>
  );
}

function SlackFields({ channels, users, onChannels, onUsers, signing, onSigning, token, onToken, hook }: {
  channels: string; users: string; onChannels: (v: string) => void; onUsers: (v: string) => void;
  signing: string; onSigning: (v: string) => void; token: string; onToken: (v: string) => void; hook?: Automation["hook"];
}) {
  return (
    <>
      <div className="flex flex-wrap gap-4">
        <Field label="Signing secret" hint="Basic Information → App Credentials in your Slack app.">
          <input type="password" autoComplete="off" className={cx(boxCls, "w-64")} placeholder={hook?.has_secret ? "Saved; paste to replace" : ""}
            value={signing} onChange={(e) => onSigning(e.target.value)} />
        </Field>
        <Field label="Bot token" hint="OAuth & Permissions. Cot replies in the thread with it.">
          <input type="password" autoComplete="off" className={cx(boxCls, "w-64")} placeholder={hook?.has_bot_token ? "Saved; paste to replace" : "xoxb-…"}
            value={token} onChange={(e) => onToken(e.target.value)} />
        </Field>
      </div>
      <div className="flex flex-wrap gap-4">
        <Field label="People" hint="Slack member IDs, such as U0123ABCD. Empty: anyone in the workspace.">
          <input className={cx(boxCls, "w-64 font-mono text-code")} spellCheck={false} value={users} onChange={(e) => onUsers(e.target.value)} />
        </Field>
        <Field label="Channels" hint="Channel IDs, such as C0123ABCD. Empty: any.">
          <input className={cx(boxCls, "w-64 font-mono text-code")} spellCheck={false} value={channels} onChange={(e) => onChannels(e.target.value)} />
        </Field>
      </div>
      {!users.trim() && <Caution>Anyone in the Slack workspace can start runs, which use your agent and GitHub logins. List the people who may.</Caution>}
    </>
  );
}

function Copyable({ text, label }: { text: string; label: string }) {
  return (
    <span className="flex items-start gap-2 rounded-tile bg-fill px-3 py-2">
      <code className={cx(codeCls, "min-w-0 flex-1 break-all")} aria-label={label}>{text}</code>
      <CopyButton text={() => text} label={`Copy ${label.toLowerCase()}`} />
    </span>
  );
}

// How to point GitHub or Slack at the automation's hook.
function HookSetup({ a }: { a: Automation }) {
  const [secret, setSecret] = useState<string>();
  const [rotating, setRotating] = useState(false);
  const show = useMutation({ mutationFn: () => get<{ secret: string }>(`/automations/${a.id}/hook-secret`), onSuccess: (r) => setSecret(r.secret) });
  const hook = a.hook!;
  const service = a.trigger === "github" ? "GitHub" : "Slack";
  return (
    <section className="space-y-3 rounded-card bg-ground p-4" aria-label={`Set up ${service}`}>
      <h2 className="text-title">Set up {service}</h2>
      {!hook.url ? (
        <Caution>
          {service} cannot reach Cot yet. Start cotd with <code className={codeCls}>--tailscale-funnel</code> to take events through Tailscale Funnel, or with <code className={codeCls}>--hooks-url</code> if a proxy forwards /hooks/ to Cot. The deployment guide has the steps.
        </Caution>
      ) : a.trigger === "github" ? (
        <ol className="list-decimal space-y-2.5 pl-5">
          <li>In the repository or organization on GitHub, open Settings → Webhooks → Add webhook.</li>
          <li className="space-y-1">Payload URL: <Copyable text={hook.url} label="Payload URL" /></li>
          <li>Content type: <code className={codeCls}>application/json</code></li>
          <li className="space-y-1">
            Secret:{" "}
            {secret ? <Copyable text={secret} label="Secret" />
              : <Button type="button" size="sm" busy={show.isPending} onClick={() => show.mutate()}>Show secret</Button>}
            <ErrorText error={show.error} />
          </li>
          <li>Events: choose <i>Let me select individual events</i> and tick {[...new Set((a.trigger_config.github?.events ?? []).map((e) => githubNames[e.split(".")[0]]))].join(", ")}.</li>
        </ol>
      ) : (
        <ol className="list-decimal space-y-2.5 pl-5">
          <li className="space-y-1">In your Slack app, turn on Event Subscriptions with this Request URL, and subscribe to the bot event <code className={codeCls}>app_mention</code>:
            <Copyable text={hook.url} label="Request URL" />
          </li>
          <li>Under OAuth & Permissions, add the bot scopes <code className={codeCls}>app_mentions:read</code> and <code className={codeCls}>chat:write</code>, install the app, and invite it to the channels.</li>
          <li>For a slash command as well, add one under Slash Commands with the same URL, and the scope <code className={codeCls}>commands</code>.</li>
        </ol>
      )}
      {a.trigger === "github" && hook.url && (
        <p className="text-caption text-ink-soft">
          A new secret stops deliveries until GitHub has it too.{" "}
          <button type="button" className="underline underline-offset-2" onClick={() => setRotating(true)}>Make a new secret</button>
        </p>
      )}
      {rotating && (
        <ConfirmModal title="Make a new secret?" action="Make a new secret" onClose={() => setRotating(false)}
          run={() => post<{ secret: string }>(`/automations/${a.id}/hook-secret`).then((r) => setSecret(r.secret))}>
          GitHub's deliveries fail until you paste the new secret into the webhook.
        </ConfirmModal>
      )}
    </section>
  );
}

export function AutomationEditor() {
  const { id } = useParams();
  const isNew = !id || id === "new";
  const qc = useQueryClient();
  const nav = useNavigate();
  const toast = useToast();
  const list = useQuery({ queryKey: ["automations"], queryFn: () => get<Automation[]>("/automations"), enabled: !isNew });
  const a = list.data?.find((x) => x.id === id);
  const snaps = useQuery({ queryKey: ["snapshots"], queryFn: () => get<Snapshot[]>("/snapshots") });
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const auth = useQuery({ queryKey: ["auth"], queryFn: () => get<AuthStatus[]>("/auth") });
  const known = useQuery({ queryKey: ["harness-options"], queryFn: () => get<HarnessOptions>("/harness-options") });

  const [name, setName] = useState("");
  const [prompt, setPrompt] = useState("");
  const [envPick, setEnv] = useState("");
  const [agentPick, setAgent] = useState("");
  const [repos, setRepos] = useState<RepoPick[]>([]);
  const [mode, setMode] = useState("");
  const [config, setConfig] = useState<Record<string, string>>({});
  const [trigger, setTrigger] = useState<Trigger>("schedule");
  const [gh, setGh] = useState<GitHubTrigger>({ events: ["issue_comment.created"], phrase: "@cot" });
  const [channels, setChannels] = useState("");
  const [users, setUsers] = useState("");
  const [signing, setSigning] = useState("");
  const [botToken, setBotToken] = useState("");
  const [pick, setPick] = useState<Pick>(defaultPick);
  const [zone, setZone] = useState(localZone());
  const [enabled, setEnabled] = useState(true);
  const [removing, setRemoving] = useState(false);
  const [loaded, setLoaded] = useState(isNew);
  useEffect(() => {
    if (!a || loaded) return;
    setName(a.name); setPrompt(a.spec.prompt); setEnv(a.spec.environment); setAgent(a.spec.harness); setRepos(a.spec.repos ?? []);
    setMode(a.spec.mode_id ?? ""); setConfig(a.spec.config ?? {}); setZone(a.timezone); setEnabled(a.enabled);
    setTrigger(a.trigger);
    if (a.trigger === "schedule") setPick(fromCron(a.schedule));
    if (a.trigger_config.github) setGh(a.trigger_config.github);
    setChannels(a.trigger_config.slack?.channels?.join(", ") ?? ""); setUsers(a.trigger_config.slack?.users?.join(", ") ?? "");
    setLoaded(true);
  }, [a, loaded]);

  const envs = [...new Set((snaps.data ?? []).map((s) => s.environment))].sort();
  const env = envs.includes(envPick) ? envPick : envs[0];
  const snap = (snaps.data ?? []).filter((s) => s.environment === env).sort((x, y) => y.created_at.localeCompare(x.created_at))[0];
  const agents = (harnesses.data ?? []).filter((h) => h.acp_command?.length);
  const present = (h: Harness) => !installable(h) || !snap?.agents || snap.agents.includes(h.id);
  const connected = (h: Harness) => h.strategy !== "env_token" || h.optional || !!auth.data?.find((x) => x.id === h.id)?.connection;
  const usable = agents.filter(present);
  const agent = usable.find((h) => h.id === agentPick) ?? usable.find((h) => h.id === "claude") ?? usable.find(installable) ?? usable[0];
  const options = agent && known.data?.[agent.id];
  // Mode names that say the agent goes ahead without asking.
  const modeName = mode ? options?.modes?.availableModes.find((m) => m.id === mode) : options?.modes?.availableModes.find((m) => m.id === options.modes!.currentModeId);
  const mayAsk = !!options?.modes && !/bypass|yolo|full.?access|never ask|don.?t ask/i.test(`${modeName?.id ?? ""} ${modeName?.name ?? ""}`);

  const save = useMutation({
    mutationFn: () => {
      const body: Req = {
        name: name.trim(), trigger, schedule: trigger === "schedule" ? toCron(pick) : "", timezone: zone, enabled,
        github: trigger === "github" ? gh : undefined,
        slack: trigger === "slack" ? { channels: ids(channels), users: ids(users) } : undefined,
        slack_signing_secret: trigger === "slack" && signing ? signing : undefined,
        slack_bot_token: trigger === "slack" && botToken ? botToken : undefined,
        spec: { environment: env!, harness: agent!.id, repos, prompt, mode_id: mode || undefined,
          config: Object.fromEntries(choosable(options?.config).filter((o) => config[o.id] !== undefined).map((o) => [o.id, config[o.id]])) },
      };
      return isNew ? post<Automation>("/automations", body) : put<Automation>(`/automations/${id}`, body);
    },
    onSuccess: (x) => {
      qc.setQueryData<Automation[]>(["automations"], (l) => [...(l ?? []).filter((y) => y.id !== x.id), x]);
      qc.invalidateQueries({ queryKey: ["automations"] });
      toast(`${x.name} saved`);
      setSigning(""); setBotToken("");
      // An event trigger needs setting up in GitHub or Slack, which its page shows.
      if (x.trigger !== "schedule" && isNew) nav(`/automations/${x.id}`, { replace: true });
      else if (x.trigger === "schedule") nav("/automations");
    },
  });

  // After creating, the page moves to the new automation while the list
  // reloads.
  if (!loaded || (!isNew && !a) || snaps.isLoading || harnesses.isLoading) {
    return <Page title="Automation"><ErrorText error={list.error ?? snaps.error} />{list.data && !a ? <p>This automation does not exist. <Link className="underline" to="/automations">See all automations</Link></p> : <Spinner />}</Page>;
  }
  return (
    <Page title={isNew ? "New automation" : a!.name} subtitle={<Link className="underline underline-offset-2" to="/automations">All automations</Link>}
      actions={!isNew && <Button variant="ghost" onClick={() => setRemoving(true)}>Delete</Button>}>
      <form className="max-w-2xl space-y-4" onSubmit={(e: FormEvent) => { e.preventDefault(); save.mutate(); }}>
        <Field label="Name">
          <input data-autofocus className={inputCls} autoComplete="off" placeholder="Nightly dependency update" value={name} onChange={(e) => setName(e.target.value.replace(/[\r\n]/g, " "))} />
        </Field>
        <Field label="Task" hint="The first message of each run. Say what done looks like, such as opening a pull request.">
          <textarea aria-label="Task" className={cx(textareaCls, "min-h-32")} placeholder="Update the dependencies, run the tests, and open a pull request if they pass."
            value={prompt} onChange={(e) => setPrompt(e.target.value)} />
        </Field>
        <div className="flex flex-wrap items-start gap-4">
          <Field label="Environment">
            <select className={boxCls} value={env ?? ""} onChange={(e) => setEnv(e.target.value)}>
              {envs.map((t) => <option key={t}>{t}</option>)}
            </select>
          </Field>
          <Field label="Repositories">
            <RepoPicker env={snap?.repos ?? []} value={repos} onChange={setRepos} github={!!auth.data?.find((x) => x.id === "gh")?.connection} />
          </Field>
        </div>
        <div className="flex flex-wrap gap-4">
          <Field label="Agent">
            <select className={boxCls} value={agent?.id ?? ""} onChange={(e) => { setAgent(e.target.value); setMode(""); setConfig({}); }}>
              {agents.map((h) => (
                <option key={h.id} value={h.id} disabled={!present(h)}>
                  {h.display_name}{!present(h) ? " (not in this environment)" : connected(h) ? "" : " (not connected)"}
                </option>
              ))}
            </select>
          </Field>
          {options && (
            <Field label="Model and mode">
              <div className="flex flex-wrap gap-2">
                <OptionSelects boxed config={options.config} values={config} modes={options.modes && modeChoices(options.modes)} mode={mode}
                  onConfig={(oid, v) => setConfig((c) => ({ ...c, [oid]: v }))} onMode={setMode} />
              </div>
            </Field>
          )}
        </div>
        {agent && !connected(agent) && (
          <p className="text-warning-text">{agent.display_name} is not connected. <Link className="underline underline-offset-2" to={settingsLink("credentials")}>Connect it</Link> first.</p>
        )}
        {mayAsk && <Caution>In this mode the agent may ask for permission, and the run waits until you answer. Choose a mode that does not ask to let runs finish on their own.</Caution>}
        <Field label="Starts">
          <select className={boxCls} value={trigger} onChange={(e) => setTrigger(e.target.value as Trigger)}>
            <option value="schedule">On a schedule</option>
            <option value="github">On GitHub events</option>
            <option value="slack">From Slack</option>
          </select>
        </Field>
        {trigger === "schedule" && <ScheduleFields pick={pick} onChange={setPick} zone={zone} />}
        {trigger === "github" && <GitHubFields value={gh} onChange={setGh} />}
        {trigger === "slack" && (
          <SlackFields channels={channels} users={users} onChannels={setChannels} onUsers={setUsers}
            signing={signing} onSigning={setSigning} token={botToken} onToken={setBotToken} hook={a?.trigger === "slack" ? a.hook : undefined} />
        )}
        {trigger !== "schedule" && (!a || a.trigger !== trigger) && <p className="text-ink-soft">Once it is saved, this page shows how to connect {trigger === "github" ? "GitHub" : "Slack"}.</p>}
        {a?.hook && a.trigger === trigger && <HookSetup a={a} />}
        <Field label="Status">
          <select className={boxCls} value={enabled ? "on" : "paused"} onChange={(e) => setEnabled(e.target.value === "on")}>
            <option value="on">{trigger === "schedule" ? "On: runs on this schedule" : "On: runs on these events"}</option>
            <option value="paused">Paused</option>
          </select>
        </Field>
        <ErrorText error={save.error} />
        <div className="flex gap-2">
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!name.trim() || !prompt.trim() || !env || !agent || (trigger === "schedule" ? !toCron(pick) : trigger === "github" ? gh.events.length === 0 : !signing && !(a?.trigger === "slack" && a.hook?.has_secret))}>
            {isNew ? "Create automation" : "Save"}
          </Button>
          <Button type="button" variant="ghost" onClick={() => nav("/automations")}>Cancel</Button>
        </div>
      </form>
      {removing && a && (
        <ConfirmModal title={`Delete ${a.name}?`} action="Delete" onClose={() => setRemoving(false)}
          run={() => del(`/automations/${a.id}`).then(() => { qc.invalidateQueries({ queryKey: ["automations"] }); nav("/automations"); })}>
          It stops running. The sessions of its past runs stay.
        </ConfirmModal>
      )}
    </Page>
  );
}
