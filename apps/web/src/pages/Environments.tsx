import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { ApiError, del, get, installable, post, put, type Harness, type Snapshot, type Environment, type Runner, type Secret } from "../lib/api";
import { useMe } from "../lib/hooks";
import { Badge, barCls, Button, Card, ConfirmModal, cx, Empty, ErrorText, Field, inputCls, textareaCls, menuItemCls, Modal, Page, Popover, Spinner, timeAgo, useToast } from "../components/ui";
import { Terminal } from "../components/Terminal";

// Which agents to install. Cot does not remove agents, so installed ones stay
// ticked. The caller fills value once the list is known.
function AgentChoice({ value, onChange, installed = [], disabled, legend = true }: { value: string[]; onChange: (v: string[]) => void; installed?: string[]; disabled?: boolean; legend?: boolean }) {
  const q = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const agents = (q.data ?? []).filter(installable);
  return (
    <fieldset disabled={disabled}>
      <legend className={legend ? "mb-1.5 text-label" : "sr-only"}>Agents</legend>
      <div className="grid grid-cols-2 gap-x-4 gap-y-2">
        {agents.map((h) => (
          <label key={h.id} className="flex items-center gap-2">
            <input type="checkbox" checked={value.includes(h.id)} disabled={installed.includes(h.id)} onChange={(e) => onChange(e.target.checked ? [...value, h.id] : value.filter((x) => x !== h.id))} />
            {h.display_name}
            {installed.includes(h.id) && <span className="text-caption text-ink-soft">Installed</span>}
          </label>
        ))}
      </div>
      <ErrorText error={q.error} />
    </fieldset>
  );
}

// Installs go on when their dialog is closed. Then a toast tells the result.
function useShown() {
  const shown = useRef(true);
  useEffect(() => { shown.current = true; return () => { shown.current = false; }; }, []);
  return shown;
}

function AgentsModal({ t, onClose }: { t: Environment; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const shown = useShown();
  const q = useQuery({ queryKey: ["environment-agents", t.name], queryFn: () => get<string[]>(`/environments/${t.name}/agents`), staleTime: 0, gcTime: 0, retry: false });
  const [picked, setPicked] = useState<string[]>();
  const value = picked ?? q.data ?? [];
  const install = useMutation({
    mutationFn: () => post(`/environments/${t.name}/agents`, { agents: value }),
    onSuccess: () => {
      toast(`The agents in ${t.name} are ready. Take a snapshot to give them to new sessions.`);
      if (shown.current) onClose();
    },
    onError: (e) => { if (!shown.current) toast((e as Error).message, "error"); },
    onSettled: () => qc.invalidateQueries({ queryKey: ["environments"] }),
  });
  return (
    <Modal title={`Agents in ${t.name}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); install.mutate(); }}>
        <p className="text-ink-soft">{q.data?.length ? "Updates the installed agents to their current versions, and installs the ones you add." : "Installs the current version of each agent you select."}</p>
        {q.isLoading ? <Spinner /> : q.data && <AgentChoice value={value} onChange={setPicked} installed={q.data} disabled={install.isPending} legend={false} />}
        <ErrorText error={q.error ?? install.error} />
        {install.isPending && <p className="text-ink-soft">This takes a minute or two. You can close this window.</p>}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>{install.isPending ? "Close" : "Cancel"}</Button>
          <Button type="submit" variant="primary" busy={install.isPending} disabled={!value.length}>{q.data && value.every((a) => q.data.includes(a)) ? "Update agents" : "Install and update"}</Button>
        </div>
      </form>
    </Modal>
  );
}

function NewEnvironmentModal({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [image, setImage] = useState("debian/12");
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const [picked, setPicked] = useState<string[]>();
  const agents = picked ?? harnesses.data?.filter(installable).map((h) => h.id);
  const runners = useRunners();
  const [runnerPick, setRunner] = useState("");
  // Empty lets Cot choose: this machine, or a runner when it runs no sandboxes.
  const runner = runnerPick || (runners.data?.some((r) => r.mode === "embedded") ? "local" : "");
  const toast = useToast();
  const shown = useShown();
  const create = useMutation({
    mutationFn: () => post<Environment>("/environments", { name, image, agents, runner }),
    onSuccess: () => {
      toast(`${name} is ready. You can start sessions with it.`);
      if (shown.current) onClose();
    },
    onError: (e) => { if (!shown.current) toast((e as Error).message, "error"); },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["environments"] });
      qc.invalidateQueries({ queryKey: ["snapshots"] });
    },
  });
  return (
    <Modal title="New environment" onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
        <Field label="Name"><input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="myapp" autoFocus /></Field>
        <Field label="Base image" hint="An alias on the image server, e.g. debian/12 or ubuntu/24.04.">
          <input className={cx(inputCls, "font-mono")} value={image} onChange={(e) => setImage(e.target.value)} />
        </Field>
        {(runners.data?.length ?? 0) > 1 && (
          <Field label="Machine" hint="Its sessions run there too. It cannot move later.">
            <select className={inputCls} value={runner} onChange={(e) => setRunner(e.target.value)} disabled={create.isPending}>
              {!runner && <option value="">The first that is online</option>}
              {runners.data!.map((r) => (
                <option key={r.id} value={r.mode === "embedded" ? "local" : r.name} disabled={r.status !== "online"}>
                  {r.mode === "embedded" ? "This machine" : r.name}{r.status !== "online" ? " (offline)" : ""}
                </option>
              ))}
            </select>
          </Field>
        )}
        <AgentChoice value={agents ?? []} onChange={setPicked} disabled={create.isPending} />
        <ErrorText error={create.error} />
        {create.isPending && <p className="text-ink-soft">This takes a minute or two. You can close this window.</p>}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>{create.isPending ? "Close" : "Cancel"}</Button>
          <Button type="submit" variant="primary" busy={create.isPending}>Create environment</Button>
        </div>
      </form>
    </Modal>
  );
}

function SnapshotModal({ t, onClose }: { t: Environment; onClose: () => void }) {
  const qc = useQueryClient();
  const me = useMe();
  const [notes, setNotes] = useState("");
  const [reason, setReason] = useState("");
  const [allow, setAllow] = useState<string[]>([]);
  const snap = useMutation({
    mutationFn: () => post<Snapshot>("/snapshots", { environment: t.name, notes, allow_paths: allow.length ? allow : undefined, reason: reason || undefined }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["environments"] });
      qc.invalidateQueries({ queryKey: ["snapshots"] });
      onClose();
    },
  });
  const admin = me.data?.role === "admin";
  const findings: { path: string; why: string }[] = snap.error instanceof ApiError ? snap.error.findings ?? [] : [];
  return (
    <Modal title={`Snapshot ${t.name}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); snap.mutate(); }}>
        <p className="text-ink-soft">
          Cot pauses the environment for a moment, captures it and checks it for credentials. New sessions start from the latest snapshot.
        </p>
        <Field label="Notes"><input className={inputCls} value={notes} onChange={(e) => setNotes(e.target.value)} placeholder="node 22, deps installed" /></Field>
        {findings.length > 0 ? (
          <div className="space-y-3">
            <p role="alert" className="text-danger-text">No snapshot was taken. These files may hold credentials, and every new session would get a copy.</p>
            <ul className="max-h-48 space-y-2 overflow-auto rounded-tile bg-fill p-3">
              {findings.map((f) => (
                <li key={f.path}>
                  <div className="font-mono text-code-small break-all">{f.path}</div>
                  <div className="text-caption text-ink-soft">{f.why}</div>
                  {admin && (
                    <label className="mt-1 flex w-fit items-center gap-2">
                      <input type="checkbox" checked={allow.includes(f.path)} onChange={(e) => setAllow(e.target.checked ? [...allow, f.path] : allow.filter((p) => p !== f.path))} />
                      Include it anyway
                    </label>
                  )}
                </li>
              ))}
            </ul>
            <p className="text-ink-soft">Delete them in the environment's shell, then take the snapshot again.{admin ? " If a file is harmless, you can include it." : " An admin can include a harmless file."}</p>
            {admin && allow.length > 0 && (
              <Field label="Why is this safe?" hint="Kept in the audit log."><input required className={inputCls} value={reason} onChange={(e) => setReason(e.target.value)} /></Field>
            )}
          </div>
        ) : (
          <ErrorText error={snap.error} />
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={snap.isPending}>Take snapshot</Button>
        </div>
      </form>
    </Modal>
  );
}

function StartupModal({ t, onClose }: { t: Environment; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [script, setScript] = useState(t.startup_script);
  const [minutes, setMinutes] = useState(String(t.startup_timeout / 60));
  const save = useMutation({
    mutationFn: () => put(`/environments/${t.name}/startup`, { script, timeout: Math.round(Number(minutes) * 60) }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["environments"] }); toast("Startup script saved"); onClose(); },
  });
  return (
    <Modal title={`Startup script for ${t.name}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <p className="text-ink-soft">Runs in the session's repository before the agent starts, in new sessions and again after a pause. Leave it empty for none.</p>
        <Field label="Script" hint={<>Bash. Use it to start what the project needs. <span className="font-mono">$COT_FIRST_START</span> is 1 in a new session. Everyone can read it: keep passwords in Settings → Secrets.</>}>
          <textarea className={cx(textareaCls, "min-h-40 font-mono text-code whitespace-pre")} spellCheck={false} placeholder={"docker compose up -d\nnpm install"} value={script} onChange={(e) => setScript(e.target.value)} />
        </Field>
        <Field label="Time limit in minutes"><input type="number" min="0.5" max="30" step="0.5" required className={inputCls} value={minutes} onChange={(e) => setMinutes(e.target.value)} /></Field>
        <ErrorText error={save.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={save.isPending}>Save</Button>
        </div>
      </form>
    </Modal>
  );
}

function NetworkModal({ t, onClose }: { t: Environment; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const [mode, setMode] = useState(t.egress_mode);
  const [allow, setAllow] = useState(t.egress_allow.join("\n"));
  const always = [...new Set((harnesses.data ?? []).flatMap((h) => h.egress ?? []))].sort();
  const save = useMutation({
    mutationFn: () => put(`/environments/${t.name}/egress`, { mode, allow: allow.split(/[\s,]+/).filter(Boolean) }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["environments"] }); toast("Network access saved"); onClose(); },
  });
  return (
    <Modal title={`Network for ${t.name}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <p className="text-ink-soft">Applies to new sessions, and to paused sessions when they resume. Sessions never reach this machine, the tailnet or each other.</p>
        <fieldset className="space-y-2">
          <legend className="sr-only">Where sessions may connect</legend>
          <label className="flex items-start gap-2">
            <input type="radio" name="egress" className="mt-1" checked={mode === "open"} onChange={() => setMode("open")} />
            <span><span className="text-ink">Anywhere on the internet</span><br /><span className="text-caption text-ink-soft">The default.</span></span>
          </label>
          <label className="flex items-start gap-2">
            <input type="radio" name="egress" className="mt-1" checked={mode === "allowlist"} onChange={() => setMode("allowlist")} />
            <span><span className="text-ink">Only the hosts listed here</span><br /><span className="text-caption text-ink-soft">For agents that work without asking. Programs connect through a proxy, so tools that ignore <span className="font-mono">https_proxy</span>, and Docker containers inside the session, cannot connect.</span></span>
          </label>
        </fieldset>
        {mode === "allowlist" && (
          <>
            <Field label="Allowed hosts" hint={<>One per line. <span className="font-mono">*.example.com</span> allows every host under example.com, not example.com itself.</>}>
              <textarea className={cx(textareaCls, "min-h-32 font-mono text-code whitespace-pre")} spellCheck={false} placeholder={"registry.npmjs.org\npypi.org\nfiles.pythonhosted.org"} value={allow} onChange={(e) => setAllow(e.target.value)} />
            </Field>
            {always.length > 0 && (
              <details className="text-caption text-ink-soft">
                <summary className="cursor-pointer">Always allowed: the hosts the agents and GitHub need ({always.length})</summary>
                <p className="mt-1.5 font-mono break-words">{always.join("  ")}</p>
              </details>
            )}
          </>
        )}
        <ErrorText error={save.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={save.isPending}>Save</Button>
        </div>
      </form>
    </Modal>
  );
}

// useRunners lists the machines that run sandboxes that this user may use.
function useRunners() {
  return useQuery({ queryKey: ["runners"], queryFn: () => get<Runner[]>("/runners"), staleTime: 15_000 });
}

function EnvironmentCard({ t, onShell, onSnapshot }: { t: Environment; onShell: () => void; onSnapshot: () => void }) {
  const navigate = useNavigate();
  const runners = useRunners();
  // Only another machine is worth naming.
  const runner = runners.data?.find((r) => r.id === t.origin_runner_id && r.mode === "remote");
  const qc = useQueryClient();
  const toast = useToast();
  const me = useMe();
  const snaps = useQuery({ queryKey: ["snapshots", t.name], queryFn: () => get<Snapshot[]>(`/snapshots?environment=${t.name}`) });
  const [addM, setAddM] = useState("");
  const [breaking, setBreaking] = useState(false);
  const [startup, setStartup] = useState(false);
  const [network, setNetwork] = useState(false);
  const [agents, setAgents] = useState(false);
  const isMaint = !!me.data && (t.maintainers.includes(me.data.id) || me.data.role === "admin");
  const unlock = useMutation({
    mutationFn: () => post(`/environments/${t.name}/unlock`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["environments"] }),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const maint = useMutation({
    mutationFn: (v: { user: string; add: boolean }) => (v.add ? put(`/environments/${t.name}/maintainers/${v.user}`) : del(`/environments/${t.name}/maintainers/${v.user}`)),
    onSuccess: () => { setAddM(""); qc.invalidateQueries({ queryKey: ["environments"] }); },
    onError: (e) => toast((e as Error).message, "error"),
  });
  const lockedByMe = t.lock_holder && t.lock_holder === me.data?.id;
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const secrets = useQuery({ queryKey: ["secrets"], queryFn: () => get<Secret[]>("/secrets"), enabled: isMaint });
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState(false);
  const ok = !["creating", "error"].includes(t.status);
  const lockedOut = !!t.lock_holder && !lockedByMe;
  const latest = snaps.data?.[snaps.data.length - 1];
  const agentNames = latest?.agents?.map((id) => harnesses.data?.find((h) => h.id === id)?.display_name ?? id);
  const secretCount = secrets.data?.filter((x) => x.scope === "environment" && x.environment === t.name).length;
  const firstLine = t.startup_script.split("\n").find((l) => l.trim() && !l.startsWith("#"));
  // One line per setting: what it is now, and a way to change it.
  const setting = (label: string, value: ReactNode, change?: () => void, disabled?: boolean) => (
    <div className="flex min-h-8 items-center gap-3">
      <dt className="w-24 shrink-0 text-ink-soft sm:w-28">{label}</dt>
      <dd className="min-w-0 flex-1 break-words">{value}</dd>
      {isMaint && change && ok && <Button size="sm" variant="ghost" disabled={disabled} aria-label={`Change ${label.toLowerCase()} of ${t.name}`} onClick={change}>Change</Button>}
    </div>
  );
  return (
    <Card className="p-4">
      {agents && <AgentsModal t={t} onClose={() => setAgents(false)} />}
      {startup && <StartupModal t={t} onClose={() => setStartup(false)} />}
      {network && <NetworkModal t={t} onClose={() => setNetwork(false)} />}
      {breaking && (
        <ConfirmModal title={`Break ${t.lock_holder}'s edit lock?`} action="Break lock" onClose={() => setBreaking(false)}
          run={() => post(`/environments/${t.name}/unlock?force=true`).then(() => qc.invalidateQueries({ queryKey: ["environments"] }))}>
          They may still be working in this environment. Ask them first if you can.
        </ConfirmModal>
      )}
      {removing && (
        <ConfirmModal title={`Delete ${t.name}?`} action="Delete environment" onClose={() => setRemoving(false)}
          run={() => del(`/environments/${t.name}`).then(() => { qc.invalidateQueries({ queryKey: ["environments"] }); qc.invalidateQueries({ queryKey: ["snapshots"] }); })}>
          This deletes the environment and its snapshots. New sessions can no longer start from it.
        </ConfirmModal>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-title">{t.name}</h2>
        {t.status === "creating" && <Badge status="creating" />}
        {t.status === "error" && <Badge status="error">Does not work</Badge>}
        <span className="font-mono text-code-small text-ink-soft">{t.image}</span>
        {runner && <Badge status={runner.status} tone={runner.status === "online" ? "neutral" : "warning"}>On {runner.name}{runner.status === "online" ? "" : ", offline"}</Badge>}
        {t.lock_holder && <Badge status="locked">Edited by {t.lock_holder}</Badge>}
        {isMaint && (
          <div className="ml-auto flex flex-wrap items-center gap-1.5">
            {ok && <Button size="sm" onClick={onShell} disabled={lockedOut}>Open shell</Button>}
            {ok && <Button size="sm" onClick={onSnapshot} disabled={lockedOut}>Take snapshot</Button>}
            {t.status === "error" && <Button size="sm" variant="danger" onClick={() => setRemoving(true)}>Delete</Button>}
            {t.status !== "error" && (
              <Popover label={`More for ${t.name}`} panelClass="top-full right-0 mt-1 w-44 p-1.5"
                buttonClass="grid size-7 place-items-center rounded-pill text-ink-soft transition-colors duration-150 hover:bg-fill hover:text-ink"
                button={<svg className="size-4" viewBox="0 0 16 16" fill="currentColor" aria-hidden><circle cx="3.5" cy="8" r="1.2" /><circle cx="8" cy="8" r="1.2" /><circle cx="12.5" cy="8" r="1.2" /></svg>}>
                {(close) => (
                  <>
                    {lockedByMe && <button type="button" className={menuItemCls} onClick={() => { close(); unlock.mutate(); }}>Release lock</button>}
                    {t.lock_holder && !lockedByMe && me.data?.role === "admin" && <button type="button" className={menuItemCls} onClick={() => { close(); setBreaking(true); }}>Break lock…</button>}
                    <button type="button" className={cx(menuItemCls, "text-danger-text")} disabled={lockedOut} onClick={() => { close(); setRemoving(true); }}>Delete…</button>
                  </>
                )}
              </Popover>
            )}
          </div>
        )}
      </div>
      {t.status === "error" && <p className="mt-2 text-ink-soft">Its creation was interrupted or its files are missing. Delete it and create it again.</p>}
      {t.status !== "error" && <div className="mt-3 grid gap-x-6 gap-y-4 md:grid-cols-2">
        <div>
          <div className="mb-1.5 text-label">Snapshots</div>
          {snaps.data?.length === 0 && <p className="text-caption text-ink-soft">None yet. Take one to let sessions start from this environment.</p>}
          <ul className="space-y-1">
            {snaps.data?.slice().reverse().map((s) => (
              <li key={s.id} className="flex items-baseline gap-2">
                <span className="font-mono">@{s.label}</span>
                <span className="truncate text-ink-soft">{s.notes}</span>
                {s === latest && <span className="shrink-0 text-caption text-ink-medium" title="New sessions start from this snapshot">new sessions</span>}
                <span className="ml-auto shrink-0 text-caption text-ink-soft">{s.created_by_user_id} · {timeAgo(s.created_at)}</span>
              </li>
            ))}
          </ul>
        </div>
        <dl className="text-body">
          {setting("Network", t.egress_mode === "allowlist" ? `Only ${t.egress_allow.length} host${t.egress_allow.length === 1 ? "" : "s"}` : "Anywhere", () => setNetwork(true))}
          {setting("Agents", agentNames ? (agentNames.length ? agentNames.join(", ") : "None") : <span className="text-ink-soft">Not recorded in this snapshot</span>, () => setAgents(true), lockedOut)}
          {setting("Startup script", firstLine ? <span className="font-mono text-code-small">{firstLine}</span> : <span className="text-ink-soft">None</span>, () => setStartup(true))}
          {isMaint && setting("Secrets", secretCount === undefined ? "" : secretCount === 0 ? <span className="text-ink-soft">None</span> : `${secretCount}`, () => navigate(`/settings/secrets#environment-${t.name}`))}
          <div className="flex min-h-8 items-start gap-3 pt-1">
            <dt className="w-24 shrink-0 pt-0.5 text-ink-soft sm:w-28">Maintainers</dt>
            <dd className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
              {t.maintainers.map((m) => (
                <span key={m} className="inline-flex items-center gap-1 rounded-pill bg-fill px-2.5 py-0.5 text-caption text-ink-medium">
                  {m}
                  {isMaint && t.maintainers.length > 1 && (
                    <button className="rounded-pill text-ink-soft hover:text-danger-text" onClick={() => maint.mutate({ user: m, add: false })} aria-label={`Remove ${m}`}>✕</button>
                  )}
                </span>
              ))}
              {isMaint && (adding ? (
                <form className="flex gap-1.5" onSubmit={(e) => { e.preventDefault(); if (addM) maint.mutate({ user: addM, add: true }, { onSuccess: () => setAdding(false) }); }}>
                  <input autoFocus className={cx(inputCls, "h-7 w-40 py-0")} aria-label="User id" placeholder="User id" value={addM} onChange={(e) => setAddM(e.target.value)}
                    onKeyDown={(e) => e.key === "Escape" && setAdding(false)} />
                  <Button size="sm" type="submit">Add</Button>
                </form>
              ) : (
                <Button size="sm" variant="ghost" onClick={() => setAdding(true)}>Add maintainer</Button>
              ))}
            </dd>
          </div>
        </dl>
      </div>}
    </Card>
  );
}

export function EnvironmentsPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["environments"], queryFn: () => get<Environment[]>("/environments"), refetchInterval: 5000 });
  // The home page links to ?new when there is no environment yet.
  const [params, setParams] = useSearchParams();
  const open = params.has("new");
  const setOpen = (v: boolean) => setParams((p) => { if (v) p.set("new", ""); else p.delete("new"); return p; }, { replace: true });
  const [shell, setShell] = useState<string | null>(null);
  const [snap, setSnap] = useState<Environment | null>(null);
  if (shell) {
    return (
      <div className="flex h-full flex-col">
        <div data-tauri-drag-region="deep" className={barCls}>
          <h1 className="text-title">Environment {shell}</h1>
          <span className="text-ink-soft">You hold the edit lock while this shell is open. Take a snapshot when you're done.</span>
          <div className="ml-auto flex gap-2">
            <Button size="sm" onClick={() => setSnap(q.data?.find((t) => t.name === shell) ?? null)}>Take snapshot</Button>
            <Button size="sm" variant="ghost" onClick={() => { setShell(null); qc.invalidateQueries({ queryKey: ["environments"] }); }}>Close</Button>
          </div>
        </div>
        <div className="min-h-0 flex-1"><Terminal kind="environments" name={shell} root /></div>
        {snap && <SnapshotModal t={snap} onClose={() => { setSnap(null); setShell(null); }} />}
      </div>
    );
  }
  return (
    <Page
        title="Environments"
        subtitle="Linux setups with your project's tools, shared by the team. New sessions start from the latest snapshot."
        actions={<Button variant="primary" onClick={() => setOpen(true)}>New environment</Button>}
      >
      <div className="space-y-2.5">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        {q.data?.length === 0 && <Empty title="No environments yet.">Sessions start from one. Create it here, then add your project's tools in its shell.</Empty>}
        {q.data?.map((t) => <EnvironmentCard key={t.id} t={t} onShell={() => setShell(t.name)} onSnapshot={() => setSnap(t)} />)}
      </div>
      {open && <NewEnvironmentModal onClose={() => setOpen(false)} />}
      {snap && <SnapshotModal t={snap} onClose={() => setSnap(null)} />}
    </Page>
  );
}
