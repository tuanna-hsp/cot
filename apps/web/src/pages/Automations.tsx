import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { del, get, installable, post, put, type AuthStatus, type Automation, type AutomationRun, type AutomationSpec, type Harness, type HarnessOptions, type RepoPick, type Snapshot } from "../lib/api";
import { days, defaultPick, describe, fromCron, localZone, runTime, toCron, type Every, type Pick } from "../lib/schedule";
import { choosable, OptionSelects } from "../components/Options";
import { RepoPicker } from "../components/RepoPicker";
import { Badge, Button, Card, Caution, ConfirmModal, cx, Empty, ErrorText, Field, inputCls, textareaCls, Page, Spinner, timeAgo, useToast } from "../components/ui";
import { settingsLink } from "./Settings";
import { modeChoices } from "./NewSession";

type Req = { name: string; schedule: string; timezone: string; enabled: boolean; spec: AutomationSpec };
// For controls that are as wide as their content.
const boxCls = inputCls.replace("w-full", "w-auto");

const reqOf = (a: Automation, enabled = a.enabled): Req => ({ name: a.name, schedule: a.schedule, timezone: a.timezone, enabled, spec: a.spec });

function RunLine({ run }: { run: AutomationRun }) {
  const when = <span className="text-ink-soft">{timeAgo(run.started_at)}{run.trigger === "manual" && " · by hand"}</span>;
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
            {describe(a.schedule)}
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
    <Page title="Automations" subtitle="Sessions that start on a schedule. Each run appears in your session list, where you can take over."
      actions={<Link to="/automations/new" className="inline-flex h-8 items-center rounded-pill bg-ink px-3.5 text-label text-on-ink">New automation</Link>}>
      {q.isLoading && <Spinner />}
      <ErrorText error={q.error} />
      {q.data?.length === 0 && <Empty title="No automations yet.">For example, update dependencies every night or summarize the week's changes on Fridays.</Empty>}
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
  const [pick, setPick] = useState<Pick>(defaultPick);
  const [zone, setZone] = useState(localZone());
  const [enabled, setEnabled] = useState(true);
  const [removing, setRemoving] = useState(false);
  const [loaded, setLoaded] = useState(isNew);
  useEffect(() => {
    if (!a || loaded) return;
    setName(a.name); setPrompt(a.spec.prompt); setEnv(a.spec.environment); setAgent(a.spec.harness); setRepos(a.spec.repos ?? []);
    setMode(a.spec.mode_id ?? ""); setConfig(a.spec.config ?? {}); setPick(fromCron(a.schedule)); setZone(a.timezone); setEnabled(a.enabled);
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
        name: name.trim(), schedule: toCron(pick), timezone: zone, enabled,
        spec: { environment: env!, harness: agent!.id, repos, prompt, mode_id: mode || undefined,
          config: Object.fromEntries(choosable(options?.config).filter((o) => config[o.id] !== undefined).map((o) => [o.id, config[o.id]])) },
      };
      return isNew ? post<Automation>("/automations", body) : put<Automation>(`/automations/${id}`, body);
    },
    onSuccess: (x) => { qc.invalidateQueries({ queryKey: ["automations"] }); toast(`${x.name} saved`); nav("/automations"); },
  });

  if (!loaded || snaps.isLoading || harnesses.isLoading) {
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
        <ScheduleFields pick={pick} onChange={setPick} zone={zone} />
        <Field label="Status">
          <select className={boxCls} value={enabled ? "on" : "paused"} onChange={(e) => setEnabled(e.target.value === "on")}>
            <option value="on">On: runs on this schedule</option>
            <option value="paused">Paused</option>
          </select>
        </Field>
        <ErrorText error={save.error} />
        <div className="flex gap-2">
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!name.trim() || !prompt.trim() || !env || !agent || !toCron(pick)}>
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
