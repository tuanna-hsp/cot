import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { defaultEnvironment, del, get, post, put, type Environment, type Harness, type Secret } from "../lib/api";
import { useMe } from "../lib/hooks";
import { Badge, Button, Card, ConfirmModal, cx, Empty, ErrorText, Field, inputCls, Modal, Page, Spinner, textareaCls, timeAgo, useToast } from "../components/ui";

export const environmentLink = (name: string) => `/settings/environments/${encodeURIComponent(name)}`;

const scriptCls = cx(textareaCls, "min-h-40 font-mono text-code whitespace-pre read-only:bg-fill read-only:shadow-none");

const firstLine = (s: string) => s.split("\n").find((l) => l.trim() && !l.startsWith("#"));

function useEnvironments() {
  return useQuery({ queryKey: ["environments"], queryFn: () => get<Environment[]>("/environments") });
}

function useMaintains() {
  const me = useMe();
  return (t: Environment) => !!me.data && (me.data.role === "admin" || t.maintainers.includes(me.data.id));
}

function NewEnvironmentModal({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [setup, setSetup] = useState("");
  const create = useMutation({
    mutationFn: () => post<Environment>("/environments", { name, setup_script: setup }),
    onSuccess: (t) => {
      qc.invalidateQueries({ queryKey: ["environments"] });
      navigate(environmentLink(t.name));
    },
  });
  return (
    <Modal title="New environment" onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
        <Field label="Name"><input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="myapp" autoFocus /></Field>
        <Field label="Setup script" hint="Optional. You can change it, the startup script and network access later.">
          <textarea className={scriptCls} spellCheck={false} placeholder={"apt-get install -y postgresql-client\ncurl -fsSL https://bun.sh/install | bash"} value={setup} onChange={(e) => setSetup(e.target.value)} />
        </Field>
        <ErrorText error={create.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={create.isPending}>Create environment</Button>
        </div>
      </form>
    </Modal>
  );
}

// A part of the environment's page, saved on its own.
function Section({ title, hint, children }: { title: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <section aria-label={title}>
      <Card className="p-4">
        <h2 className="text-title">{title}</h2>
        {hint && <p className="mt-1 text-ink-soft">{hint}</p>}
        <div className="mt-3 space-y-3">{children}</div>
      </Card>
    </section>
  );
}

function SaveRow({ dirty, busy, error, onReset }: { dirty: boolean; busy: boolean; error: unknown; onReset: () => void }) {
  return (
    <>
      <ErrorText error={error} />
      <div className="flex justify-end gap-2">
        {dirty && <Button type="button" variant="ghost" onClick={onReset}>Discard</Button>}
        <Button type="submit" variant="primary" busy={busy} disabled={!dirty}>Save</Button>
      </div>
    </>
  );
}

const minutes = (seconds: number) => String(Math.round((seconds / 60) * 10) / 10);

// One script and its time limit.
function ScriptForm({ t, which, editable, hint, placeholder, max }: { t: Environment; which: "setup" | "startup"; editable: boolean; hint: ReactNode; placeholder: string; max: number }) {
  const qc = useQueryClient();
  const toast = useToast();
  const saved = { script: t[`${which}_script`], limit: minutes(t[`${which}_timeout`]) };
  const [script, setScript] = useState(saved.script);
  const [limit, setLimit] = useState(saved.limit);
  const dirty = script !== saved.script || limit !== saved.limit;
  const save = useMutation({
    mutationFn: () => put<Environment>(`/environments/${t.name}`, { [`${which}_script`]: script, [`${which}_timeout`]: Math.round(Number(limit) * 60) }),
    onSuccess: (n) => {
      qc.setQueryData<Environment[]>(["environments"], (xs) => xs?.map((x) => (x.id === n.id ? n : x)));
      setScript(n[`${which}_script`]);
      toast(which === "setup" ? "Setup script saved. The next session builds the environment again." : "Startup script saved");
    },
  });
  const label = which === "setup" ? "Setup script" : "Startup script";
  return (
    <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <Field label={label} hint={hint}>
        <textarea aria-label={label} className={scriptCls} spellCheck={false} readOnly={!editable} placeholder={editable ? placeholder : "None"} value={script} onChange={(e) => setScript(e.target.value)} />
      </Field>
      <Field label="Time limit in minutes">
        <input type="number" min="0.5" max={max} step="0.5" required readOnly={!editable} className={cx(inputCls, "max-w-32 read-only:bg-fill read-only:shadow-none")} aria-label={`${label} time limit in minutes`} value={limit} onChange={(e) => setLimit(e.target.value)} />
      </Field>
      {editable && <SaveRow dirty={dirty} busy={save.isPending} error={save.error} onReset={() => { setScript(saved.script); setLimit(saved.limit); }} />}
    </form>
  );
}

function NetworkForm({ t, editable }: { t: Environment; editable: boolean }) {
  const qc = useQueryClient();
  const toast = useToast();
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const [mode, setMode] = useState(t.egress_mode);
  const [allow, setAllow] = useState(t.egress_allow.join("\n"));
  const hosts = allow.split(/[\s,]+/).filter(Boolean);
  const dirty = mode !== t.egress_mode || (mode === "allowlist" && hosts.join("\n") !== t.egress_allow.join("\n"));
  const always = [...new Set((harnesses.data ?? []).flatMap((h) => h.egress ?? []))].sort();
  const save = useMutation({
    mutationFn: () => put<Environment>(`/environments/${t.name}/egress`, { mode, allow: hosts }),
    onSuccess: (n) => {
      qc.setQueryData<Environment[]>(["environments"], (xs) => xs?.map((x) => (x.id === n.id ? n : x)));
      setAllow(n.egress_allow.join("\n"));
      toast("Network access saved");
    },
  });
  return (
    <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <fieldset className="space-y-2" disabled={!editable}>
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
            <textarea className={cx(scriptCls, "min-h-32")} spellCheck={false} readOnly={!editable} placeholder={"registry.npmjs.org\npypi.org\nfiles.pythonhosted.org"} value={allow} onChange={(e) => setAllow(e.target.value)} />
          </Field>
          {always.length > 0 && (
            <details className="text-caption text-ink-soft">
              <summary className="cursor-pointer">Always allowed: the hosts the agents and GitHub need ({always.length})</summary>
              <p className="mt-1.5 font-mono break-words">{always.join("  ")}</p>
            </details>
          )}
        </>
      )}
      {editable && <SaveRow dirty={dirty} busy={save.isPending} error={save.error} onReset={() => { setMode(t.egress_mode); setAllow(t.egress_allow.join("\n")); }} />}
    </form>
  );
}

function Maintainers({ t, editable }: { t: Environment; editable: boolean }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [adding, setAdding] = useState(false);
  const [user, setUser] = useState("");
  const maint = useMutation({
    mutationFn: (v: { user: string; add: boolean }) => (v.add ? put(`/environments/${t.name}/maintainers/${v.user}`) : del(`/environments/${t.name}/maintainers/${v.user}`)),
    onSuccess: () => { setUser(""); setAdding(false); qc.invalidateQueries({ queryKey: ["environments"] }); },
    onError: (e) => toast((e as Error).message, "error"),
  });
  const removable = editable && (t.maintainers.length > 1 || t.name === defaultEnvironment);
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {t.maintainers.length === 0 && <span className="text-ink-soft">Only admins.</span>}
      {t.maintainers.map((m) => (
        <span key={m} className="inline-flex items-center gap-1 rounded-pill bg-fill px-2.5 py-0.5 text-caption text-ink-medium">
          {m}
          {removable && <button className="rounded-pill text-ink-soft hover:text-danger-text" onClick={() => maint.mutate({ user: m, add: false })} aria-label={`Remove ${m}`}>✕</button>}
        </span>
      ))}
      {editable && (adding ? (
        <form className="flex gap-1.5" onSubmit={(e) => { e.preventDefault(); if (user) maint.mutate({ user, add: true }); }}>
          <input autoFocus className={cx(inputCls, "h-7 w-40 py-0")} aria-label="User id" placeholder="User id" value={user} onChange={(e) => setUser(e.target.value)}
            onKeyDown={(e) => e.key === "Escape" && setAdding(false)} />
          <Button size="sm" type="submit">Add</Button>
        </form>
      ) : (
        <Button size="sm" variant="ghost" onClick={() => setAdding(true)}>Add maintainer</Button>
      ))}
    </div>
  );
}

function EnvironmentDetail({ name }: { name: string }) {
  const q = useEnvironments();
  const maintains = useMaintains();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [removing, setRemoving] = useState(false);
  const t = q.data?.find((x) => x.name === name);
  const editable = !!t && maintains(t);
  const secrets = useQuery({ queryKey: ["secrets"], queryFn: () => get<Secret[]>("/secrets"), enabled: editable });
  const back = <Link to="/settings/environments" className="text-ink-soft hover:text-ink">← Environments</Link>;
  if (q.isLoading) return <Page title={name} subtitle={back}><Spinner /></Page>;
  if (!t) return <Page title={name} subtitle={back}>{q.error ? <ErrorText error={q.error} /> : <Empty title="No such environment.">It may have been deleted.</Empty>}</Page>;
  const secretCount = secrets.data?.filter((x) => x.scope === "environment" && x.environment === t.name).length;
  return (
    <Page title={t.name} subtitle={<>{back}<span className="mx-2">·</span>{t.updated_at ? `Changed by ${t.updated_by} ${timeAgo(t.updated_at)}` : `Created ${timeAgo(t.created_at)}`}{!editable && <><span className="mx-2">·</span>Its maintainers and admins can change it.</>}</>}
      actions={editable && t.name !== defaultEnvironment && <Button variant="danger" onClick={() => setRemoving(true)}>Delete…</Button>}>
      {removing && (
        <ConfirmModal title={`Delete ${t.name}?`} action="Delete environment" onClose={() => setRemoving(false)}
          run={() => del(`/environments/${t.name}`).then(() => { qc.invalidateQueries({ queryKey: ["environments"] }); navigate("/settings/environments"); })}>
          New sessions can no longer use it. Its sessions keep running.
        </ConfirmModal>
      )}
      <div className="space-y-3">
        <Section title="Setup">
          <ScriptForm key={`setup-${t.setup_script}`} t={t} which="setup" editable={editable} max={120}
            placeholder={"apt-get install -y postgresql-client\ncurl -fsSL https://bun.sh/install | bash"}
            hint={<>Runs as root on Debian when a session first needs it. Each machine keeps the result until the script changes, so later sessions start at once. Secrets are not available here, and nothing it leaves may hold credentials.</>} />
        </Section>
        <Section title="Startup">
          <ScriptForm key={`startup-${t.startup_script}`} t={t} which="startup" editable={editable} max={30}
            placeholder={"docker compose up -d\nnpm install"}
            hint={<>Runs in every session, in its repository, after the repositories are cloned and before the agent starts, and again when a paused session resumes. <span className="font-mono">$COT_FIRST_START</span> is 1 in a new session. It has the session's secrets.</>} />
        </Section>
        <Section title="Network" hint="Changes apply to new sessions, and to paused sessions when they resume. Sessions never reach this machine, the tailnet or each other.">
          <NetworkForm key={`${t.egress_mode}-${t.egress_allow.join(",")}`} t={t} editable={editable} />
        </Section>
        <Section title="People">
          <dl className="space-y-3">
            <div className="flex items-start gap-3">
              <dt className="w-28 shrink-0 pt-0.5 text-ink-soft">Maintainers</dt>
              <dd className="min-w-0 flex-1"><Maintainers t={t} editable={editable} /></dd>
            </div>
            {editable && (
              <div className="flex items-center gap-3">
                <dt className="w-28 shrink-0 text-ink-soft">Secrets</dt>
                <dd className="flex min-w-0 flex-1 items-center gap-3">
                  {secretCount === undefined ? "" : secretCount === 0 ? <span className="text-ink-soft">None</span> : `${secretCount}`}
                  <Link to={`/settings/secrets#environment-${t.name}`} className="text-ink-soft underline hover:text-ink">Manage</Link>
                </dd>
              </div>
            )}
          </dl>
        </Section>
      </div>
    </Page>
  );
}

function EnvironmentList() {
  const q = useEnvironments();
  const maintains = useMaintains();
  // The home page links to ?new.
  const [params, setParams] = useSearchParams();
  const open = params.has("new");
  const setOpen = (v: boolean) => setParams((p) => { if (v) p.set("new", ""); else p.delete("new"); return p; }, { replace: true });
  return (
    <Page title="Environments" subtitle="What sessions start with: a Debian setup script, a startup script and network access. Each machine builds an environment when a session first needs it, and keeps it until the setup script changes."
      actions={<Button variant="primary" onClick={() => setOpen(true)}>New environment</Button>}>
      <div className="space-y-2.5">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        {q.data?.length === 0 && <Empty title="No environments yet." />}
        {q.data?.map((t) => (
          <Link key={t.id} to={environmentLink(t.name)} className="block rounded-card focus-visible:outline-2">
            <Card className="p-4 transition-colors duration-150 hover:bg-fill">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="text-title">{t.name}</h2>
                {t.name === defaultEnvironment && <Badge status="default">Default</Badge>}
                {maintains(t) && t.name !== defaultEnvironment && <span className="text-caption text-ink-soft">You maintain it</span>}
                <span className="ml-auto text-caption text-ink-soft">{t.egress_mode === "allowlist" ? `Only ${t.egress_allow.length} host${t.egress_allow.length === 1 ? "" : "s"}` : "Any host"}</span>
              </div>
              <dl className="mt-2 grid gap-1 text-caption sm:grid-cols-2">
                {([["Setup", t.setup_script], ["Startup", t.startup_script]] as const).map(([k, v]) => (
                  <div key={k} className="flex min-w-0 gap-2">
                    <dt className="shrink-0 text-ink-soft">{k}</dt>
                    <dd className="truncate">{firstLine(v) ? <span className="font-mono text-code-small">{firstLine(v)}</span> : <span className="text-ink-soft">None</span>}</dd>
                  </div>
                ))}
              </dl>
            </Card>
          </Link>
        ))}
      </div>
      {open && <NewEnvironmentModal onClose={() => setOpen(false)} />}
    </Page>
  );
}

export function EnvironmentsPage() {
  const name = useParams().item;
  return name ? <EnvironmentDetail key={name} name={name} /> : <EnvironmentList />;
}
