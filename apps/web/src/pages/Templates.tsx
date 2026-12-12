import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { ApiError, del, get, post, put, type Snapshot, type Template } from "../lib/api";
import { useMe } from "../lib/hooks";
import { Badge, Button, Card, ConfirmModal, cx, Empty, ErrorText, Field, inputCls, Modal, Page, Panel, Spinner, timeAgo, useToast } from "../components/ui";
import { Terminal } from "../components/Terminal";

function NewTemplateModal({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [image, setImage] = useState("debian/12");
  const create = useMutation({
    mutationFn: () => post<Template>("/templates", { name, image }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["templates"] });
      onClose();
    },
  });
  return (
    <Modal title="New template" onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
        <Field label="Name"><input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="myapp" autoFocus /></Field>
        <Field label="Base image" hint="An alias on the image server, e.g. debian/12 or ubuntu/24.04. Creation takes a minute or two.">
          <input className={cx(inputCls, "font-mono")} value={image} onChange={(e) => setImage(e.target.value)} />
        </Field>
        <ErrorText error={create.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={create.isPending}>Create template</Button>
        </div>
      </form>
    </Modal>
  );
}

function SnapshotModal({ t, onClose }: { t: Template; onClose: () => void }) {
  const qc = useQueryClient();
  const me = useMe();
  const [notes, setNotes] = useState("");
  const [reason, setReason] = useState("");
  const [allow, setAllow] = useState<string[]>([]);
  const snap = useMutation({
    mutationFn: () => post<Snapshot>("/snapshots", { template: t.name, notes, allow_paths: allow.length ? allow : undefined, reason: reason || undefined }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["templates"] });
      qc.invalidateQueries({ queryKey: ["snapshots"] });
      onClose();
    },
  });
  const findings: { path: string; why: string }[] = snap.error instanceof ApiError ? snap.error.findings ?? [] : [];
  return (
    <Modal title={`Snapshot ${t.name}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); snap.mutate(); }}>
        <p className="text-ink-soft">
          The template is frozen briefly, snapshotted and scanned for credentials. New sessions start from the latest snapshot.
        </p>
        <Field label="Notes"><input className={inputCls} value={notes} onChange={(e) => setNotes(e.target.value)} placeholder="node 22, deps installed" /></Field>
        {findings.length > 0 ? (
          <div className="space-y-2">
            <p className="text-danger-text">The credential scan found files that look like secrets. Remove them in the template, or (admins) allow them with a reason.</p>
            <ul className="max-h-40 space-y-1 overflow-auto rounded-tile bg-fill p-2.5 font-mono text-code-small">
              {findings.map((f) => (
                <li key={f.path} className="flex items-center gap-2">
                  {me.data?.role === "admin" && (
                    <input type="checkbox" checked={allow.includes(f.path)} onChange={(e) => setAllow(e.target.checked ? [...allow, f.path] : allow.filter((p) => p !== f.path))} />
                  )}
                  <span>{f.path}</span>
                  <span className="text-ink-soft">{f.why}</span>
                </li>
              ))}
            </ul>
            {me.data?.role === "admin" && allow.length > 0 && (
              <Field label="Override reason (audited)"><input className={inputCls} value={reason} onChange={(e) => setReason(e.target.value)} /></Field>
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

function StartupModal({ t, onClose }: { t: Template; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [script, setScript] = useState(t.startup_script);
  const [minutes, setMinutes] = useState(String(t.startup_timeout / 60));
  const save = useMutation({
    mutationFn: () => put(`/templates/${t.name}/startup`, { script, timeout: Math.round(Number(minutes) * 60) }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["templates"] }); toast("Startup script saved"); onClose(); },
  });
  return (
    <Modal title={`Startup script of ${t.name}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <p className="text-ink-soft">Runs in the session's repository before the agent starts, in new sessions and again after a pause. Leave it empty for none.</p>
        <Field label="Script" hint={<>Bash. Use it to start what the project needs. <span className="font-mono">$COT_FIRST_START</span> is 1 in a new session. Everyone can read it: keep passwords on the Secrets page.</>}>
          <textarea className={cx(inputCls, "block min-h-40 font-mono text-code whitespace-pre")} spellCheck={false} placeholder={"docker compose up -d\nnpm install"} value={script} onChange={(e) => setScript(e.target.value)} />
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

function TemplateCard({ t, onShell, onSnapshot }: { t: Template; onShell: () => void; onSnapshot: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const me = useMe();
  const snaps = useQuery({ queryKey: ["snapshots", t.name], queryFn: () => get<Snapshot[]>(`/snapshots?template=${t.name}`) });
  const [addM, setAddM] = useState("");
  const [breaking, setBreaking] = useState(false);
  const [startup, setStartup] = useState(false);
  const isMaint = !!me.data && (t.maintainers.includes(me.data.id) || me.data.role === "admin");
  const act = useMutation({
    mutationFn: (a: string) => (a === "delete" ? del(`/templates/${t.name}`) : post(`/templates/${t.name}/${a}`)),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["templates"] }),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const maint = useMutation({
    mutationFn: (v: { user: string; add: boolean }) => (v.add ? put(`/templates/${t.name}/maintainers/${v.user}`) : del(`/templates/${t.name}/maintainers/${v.user}`)),
    onSuccess: () => { setAddM(""); qc.invalidateQueries({ queryKey: ["templates"] }); },
    onError: (e) => toast((e as Error).message, "error"),
  });
  const lockedByMe = t.lock_holder && t.lock_holder === me.data?.id;
  return (
    <Card className="p-4">
      {startup && <StartupModal t={t} onClose={() => setStartup(false)} />}
      {breaking && (
        <ConfirmModal title={`Break ${t.lock_holder}'s edit lock?`} action="Break lock" onClose={() => setBreaking(false)}
          run={() => post(`/templates/${t.name}/unlock?force=true`).then(() => qc.invalidateQueries({ queryKey: ["templates"] }))}>
          They may still be working in this template. Ask them first if you can.
        </ConfirmModal>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-title">{t.name}</h2>
        <Badge status={t.status} />
        <span className="font-mono text-code-small text-ink-soft">{t.image}</span>
        {t.lock_holder && (
          <Badge status="locked">Edited by {t.lock_holder}</Badge>
        )}
        {isMaint && (
          <div className="ml-auto flex flex-wrap gap-1.5">
            <Button size="sm" onClick={onShell} disabled={!!t.lock_holder && !lockedByMe}>Open shell</Button>
            <Button size="sm" onClick={onSnapshot} disabled={!!t.lock_holder && !lockedByMe}>Snapshot</Button>
            <Button size="sm" onClick={() => setStartup(true)}>Startup script</Button>
            {t.status === "running" ? (
              <Button size="sm" variant="ghost" busy={act.isPending && act.variables === "stop"} onClick={() => act.mutate("stop")}>Stop</Button>
            ) : (
              <Button size="sm" variant="ghost" busy={act.isPending && act.variables === "start"} onClick={() => act.mutate("start")}>Start</Button>
            )}
            {lockedByMe && <Button size="sm" variant="ghost" onClick={() => act.mutate("unlock")}>Release lock</Button>}
            {t.lock_holder && !lockedByMe && me.data?.role === "admin" && (
              <Button size="sm" variant="ghost" onClick={() => setBreaking(true)}>
                Break lock
              </Button>
            )}
          </div>
        )}
      </div>
      <div className="mt-3 grid gap-4 md:grid-cols-2">
        <div>
          <div className="mb-1.5 text-label">Snapshots</div>
          {snaps.data?.length === 0 && <p className="text-caption text-ink-soft">None yet.</p>}
          <ul className="space-y-1">
            {snaps.data?.slice().reverse().map((s) => (
              <li key={s.id} className="flex items-baseline gap-2">
                <span className="font-mono">@{s.label}</span>
                <span className="truncate text-ink-soft">{s.notes}</span>
                <span className="ml-auto shrink-0 text-caption text-ink-soft">{s.created_by_user_id} · {timeAgo(s.created_at)}</span>
              </li>
            ))}
          </ul>
        </div>
        <div>
          <div className="mb-1.5 text-label">Maintainers</div>
          <div className="flex flex-wrap gap-1.5">
            {t.maintainers.map((m) => (
              <span key={m} className="inline-flex items-center gap-1 rounded-pill bg-fill px-2.5 py-0.5 text-caption text-ink-medium">
                {m}
                {isMaint && t.maintainers.length > 1 && (
                  <button className="rounded-pill text-ink-soft hover:text-danger-text" onClick={() => maint.mutate({ user: m, add: false })} aria-label={`Remove ${m}`}>✕</button>
                )}
              </span>
            ))}
          </div>
          {isMaint && (
            <form className="mt-2 flex gap-1.5" onSubmit={(e) => { e.preventDefault(); if (addM) maint.mutate({ user: addM, add: true }); }}>
              <input className={cx(inputCls, "h-7 py-0")} placeholder="Add a maintainer by user id" value={addM} onChange={(e) => setAddM(e.target.value)} />
              <Button size="sm" type="submit">Add</Button>
            </form>
          )}
        </div>
      </div>
    </Card>
  );
}

export function TemplatesPage() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["templates"], queryFn: () => get<Template[]>("/templates"), refetchInterval: 5000 });
  const [open, setOpen] = useState(false);
  const [shell, setShell] = useState<string | null>(null);
  const [snap, setSnap] = useState<Template | null>(null);
  if (shell) {
    return (
      <Panel className="flex h-full flex-col">
        <div className="flex flex-wrap items-center gap-3 px-4 pt-3 pb-1">
          <h1 className="text-title">Template {shell}</h1>
          <span className="text-ink-soft">You hold the edit lock while this shell is open. Snapshot when you're done.</span>
          <div className="ml-auto flex gap-2">
            <Button size="sm" onClick={() => setSnap(q.data?.find((t) => t.name === shell) ?? null)}>Snapshot</Button>
            <Button size="sm" variant="ghost" onClick={() => { setShell(null); qc.invalidateQueries({ queryKey: ["templates"] }); }}>Close</Button>
          </div>
        </div>
        <div className="min-h-0 flex-1"><Terminal kind="templates" name={shell} root /></div>
        {snap && <SnapshotModal t={snap} onClose={() => { setSnap(null); setShell(null); }} />}
      </Panel>
    );
  }
  return (
    <Page
        title="Templates"
        subtitle="Shared, mutable environments maintained by the team. Sessions start from their latest snapshot."
        actions={<Button variant="primary" onClick={() => setOpen(true)}>New template</Button>}
      >
      <div className="space-y-2.5">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        {q.data?.length === 0 && <Empty title="No templates yet.">Create one, install your project's toolchain in it, then snapshot it.</Empty>}
        {q.data?.map((t) => <TemplateCard key={t.id} t={t} onShell={() => setShell(t.name)} onSnapshot={() => setSnap(t)} />)}
      </div>
      {open && <NewTemplateModal onClose={() => setOpen(false)} />}
      {snap && <SnapshotModal t={snap} onClose={() => setSnap(null)} />}
    </Page>
  );
}
