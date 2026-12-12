import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { Link } from "react-router";
import { get, post, type Changes, type PullRequest, type RepoChanges, type Session } from "../lib/api";
import { parsePatch, type DiffFile } from "../lib/patch";
import { Button, cx, ErrorText, inputCls, Spinner, useToast } from "./ui";

export function Totals({ c }: { c: { additions: number; deletions: number } }) {
  return (
    <span className="font-mono">
      <span className="text-emerald-400">+{c.additions}</span> <span className="text-rose-400">−{c.deletions}</span>
    </span>
  );
}

const LARGE = 400; // lines; larger files start collapsed

function FileDiff({ f }: { f: DiffFile }) {
  const [open, setOpen] = useState(f.lines.length <= LARGE);
  const mark = { added: "A", deleted: "D", renamed: "R", modified: "M" }[f.status];
  const color = { added: "text-emerald-400", deleted: "text-rose-400", renamed: "text-sky-400", modified: "text-amber-400" }[f.status];
  return (
    <div className="overflow-hidden rounded-md border border-slate-800" data-testid="file-diff">
      <button className="flex w-full items-center gap-2 bg-slate-900 px-3 py-1.5 text-left text-xs" onClick={() => setOpen(!open)} aria-expanded={open}>
        <span className="w-3 text-slate-500">{open ? "▾" : "▸"}</span>
        <span className={cx("font-mono font-semibold", color)} title={f.status}>{mark}</span>
        <span className="min-w-0 flex-1 truncate font-mono text-slate-200" title={f.path}>{f.from && `${f.from} → `}{f.path}</span>
        <Totals c={{ additions: f.adds, deletions: f.dels }} />
      </button>
      {open && (
        <div className="overflow-x-auto bg-slate-950 font-mono text-xs leading-5">
          {f.binary ? <p className="px-3 py-2 text-slate-500">Binary file</p> : f.lines.length === 0 ? <p className="px-3 py-2 text-slate-500">No text changes</p> : (
            <table className="w-full border-collapse">
              <tbody>
                {f.lines.map((l, i) =>
                  l.t === "hunk" || l.t === "note" ? (
                    <tr key={i} className="bg-slate-900/60 text-slate-500"><td className="select-none px-2 text-right" colSpan={2}>{l.t === "hunk" ? "⋯" : ""}</td><td className="whitespace-pre px-2">{l.text}</td></tr>
                  ) : (
                    <tr key={i} className={cx(l.t === "add" && "bg-emerald-500/10 text-emerald-100", l.t === "del" && "bg-rose-500/10 text-rose-100", l.t === "ctx" && "text-slate-400")}>
                      <td className="w-10 select-none px-1.5 text-right text-slate-600">{l.old}</td>
                      <td className="w-10 select-none px-1.5 text-right text-slate-600">{l.new}</td>
                      <td className="whitespace-pre px-2"><span className="select-none">{l.t === "add" ? "+" : l.t === "del" ? "-" : " "}</span>{l.text}</td>
                    </tr>
                  ),
                )}
              </tbody>
            </table>
          )}
        </div>
      )}
    </div>
  );
}

const prColor = { open: "bg-emerald-500/15 text-emerald-300", draft: "bg-slate-500/20 text-slate-300", merged: "bg-violet-500/15 text-violet-300", closed: "bg-rose-500/15 text-rose-300" };

function PRBadge({ pr }: { pr: PullRequest }) {
  const c = pr.checks;
  return (
    <a href={pr.url} target="_blank" rel="noreferrer" className={cx("inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-medium hover:underline", prColor[pr.state])} title={pr.title} data-testid="pull-request">
      #{pr.number} {pr.state}
      {c.failed > 0 ? <span className="text-rose-300">· {c.failed} failing</span> : c.pending > 0 ? <span className="text-amber-300">· {c.pending} running</span> : c.passed > 0 ? <span>· checks passed</span> : null}
    </a>
  );
}

function RepoActions({ s, r, busy, reload }: { s: Session; r: RepoChanges; busy: boolean; reload: () => void }) {
  const toast = useToast();
  const [form, setForm] = useState<"commit" | "pr" | null>(null);
  const [message, setMessage] = useState("");
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [draft, setDraft] = useState(false);
  const fail = { onError: () => reload() };
  const done = (text: string) => { setForm(null); toast(text); reload(); };
  const commit = useMutation({
    mutationFn: async (push: boolean) => {
      await post(`/sessions/${s.id}/commit`, { path: r.path, message });
      if (push) await post(`/sessions/${s.id}/push`, { path: r.path });
      return push;
    },
    onSuccess: (pushed) => { setMessage(""); done(pushed ? "Committed and pushed" : "Committed"); }, ...fail,
  });
  const push = useMutation({ mutationFn: () => post(`/sessions/${s.id}/push`, { path: r.path }), onSuccess: () => done("Pushed"), ...fail });
  const create = useMutation({
    mutationFn: () => post<PullRequest>(`/sessions/${s.id}/pr`, { path: r.path, title, body, draft }),
    onSuccess: (pr) => done(`Pull request #${pr.number} is open`), ...fail,
  });
  const ask = useMutation({
    mutationFn: () => post(`/sessions/${s.id}/prompt`, { text: `Commit all changes in ${r.path} with a clear message that follows the repository's conventions. Do not push.` }),
    onError: (e) => toast((e as Error).message, "error"),
  });

  const openPR = r.pr && (r.pr.state === "open" || r.pr.state === "draft");
  const canPush = !!r.remote && r.unpushed > 0;
  const canPR = !!r.github && !!r.base && r.ahead > 0 && !openPR;
  const pending = commit.isPending || push.isPending || create.isPending || ask.isPending;
  const off = busy || pending;
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        {r.pr && <PRBadge pr={r.pr} />}
        {r.uncommitted > 0 && (
          <Button size="sm" variant={form ? "secondary" : "primary"} disabled={off} onClick={() => { setMessage(message || (s.title && s.title !== r.last_commit ? s.title : "")); setForm(form === "commit" ? null : "commit"); }}>Commit…</Button>
        )}
        {canPush && <Button size="sm" disabled={off} busy={push.isPending} onClick={() => push.mutate()}>Push {r.unpushed} commit{r.unpushed > 1 ? "s" : ""}</Button>}
        {canPR && (
          <Button size="sm" variant={r.uncommitted || form ? "secondary" : "primary"} disabled={off || r.uncommitted > 0} title={r.uncommitted ? "Commit your changes first" : undefined}
            onClick={() => {
              const subjects = (r.commits ?? "").split("\n").filter(Boolean);
              setTitle(title || (subjects.length === 1 ? subjects[0] : s.title || r.last_commit || ""));
              setBody(body || (subjects.length > 1 ? subjects.reverse().map((c) => `- ${c}`).join("\n") : ""));
              setForm(form === "pr" ? null : "pr");
            }}>
            Create pull request…
          </Button>
        )}
        {busy && (r.uncommitted > 0 || canPush || canPR) && <span className="text-xs text-slate-500">Available when the agent is done.</span>}
      </div>
      {form === "commit" && r.uncommitted > 0 && (
        <form className="space-y-2 rounded-md border border-slate-800 bg-slate-900/60 p-3" onSubmit={(e) => { e.preventDefault(); commit.mutate(false); }}>
          <textarea aria-label="Commit message" className={cx(inputCls, "min-h-16 font-mono text-xs")} placeholder="Commit message" value={message} onChange={(e) => setMessage(e.target.value)} autoFocus />
          <div className="flex flex-wrap gap-2">
            <Button size="sm" type="submit" variant="primary" disabled={off || !message.trim()} busy={commit.isPending}>Commit {r.uncommitted} file{r.uncommitted > 1 ? "s" : ""}</Button>
            {r.remote && <Button size="sm" type="button" disabled={off || !message.trim()} onClick={() => commit.mutate(true)}>Commit and push</Button>}
            <Button size="sm" type="button" variant="ghost" disabled={off} onClick={() => { setForm(null); ask.mutate(); }}>Let the agent commit</Button>
          </div>
        </form>
      )}
      {form === "pr" && canPR && (
        <form className="space-y-2 rounded-md border border-slate-800 bg-slate-900/60 p-3" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
          <p className="text-xs text-slate-400">Pushes <span className="font-mono text-slate-300">{r.on_base ? "a new branch" : r.branch}</span> and opens a pull request into <span className="font-mono text-slate-300">{r.base}</span> of {r.github}.</p>
          <input aria-label="Pull request title" className={inputCls} placeholder="Title" value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
          <textarea aria-label="Pull request description" className={cx(inputCls, "min-h-24")} placeholder="Description (Markdown)" value={body} onChange={(e) => setBody(e.target.value)} />
          <div className="flex items-center gap-3">
            <Button size="sm" type="submit" variant="primary" disabled={off || !title.trim()} busy={create.isPending}>Create pull request</Button>
            <label className="flex items-center gap-1.5 text-xs text-slate-300"><input type="checkbox" className="accent-sky-500" checked={draft} onChange={(e) => setDraft(e.target.checked)} /> Draft</label>
          </div>
        </form>
      )}
      <ErrorText error={commit.error ?? push.error ?? create.error} />
    </div>
  );
}

function Repo({ s, r, busy, reload, only }: { s: Session; r: RepoChanges; busy: boolean; reload: () => void; only: boolean }) {
  const files = useMemo(() => parsePatch(r.patch), [r.patch]);
  const idle = !r.error && files.length === 0 && !r.uncommitted && !r.ahead;
  const [open, setOpen] = useState<boolean | null>(null);
  const show = open ?? (only || !idle);
  return (
    <section className="space-y-2" data-testid="repo-changes">
      <button className="flex w-full items-center gap-2 text-left" onClick={() => setOpen(!show)} aria-expanded={show}>
        <span className="w-3 text-xs text-slate-500">{show ? "▾" : "▸"}</span>
        <span className="truncate text-sm font-medium text-slate-100">{r.name}</span>
        <span className="min-w-0 flex-1 truncate font-mono text-xs text-slate-500" title={r.path}>{r.branch || "detached"}{r.base && !r.on_base && ` → ${r.base}`}</span>
        <span className="shrink-0 text-xs">{idle ? <span className="text-slate-500">no changes</span> : <Totals c={r} />}</span>
      </button>
      {show && (
        <>
          <RepoActions s={s} r={r} busy={busy} reload={reload} />
          {r.error && <ErrorText error={r.error} />}
          {only && idle && <p className="py-6 text-center text-sm text-slate-500">No changes yet.</p>}
          {files.map((f) => <FileDiff key={`${f.path}:${f.adds}:${f.dels}`} f={f} />)}
          {r.truncated && <p className="rounded-md bg-amber-500/10 px-3 py-2 text-xs text-amber-200">The diff is too large to show in full. {r.files} files changed; use the terminal to see the rest.</p>}
        </>
      )}
    </section>
  );
}

export function ChangesPanel({ s }: { s: Session }) {
  const qc = useQueryClient();
  const [scope, setScope] = useState("all");
  const q = useQuery({
    queryKey: ["changes", s.id, scope],
    queryFn: async () => {
      const c = await get<Changes>(`/sessions/${s.id}/changes?scope=${scope}`);
      qc.invalidateQueries({ queryKey: ["session", s.id] }); // totals, and it may have been resumed
      return c;
    },
    // Loading resumes a paused session, so only do it when asked to.
    staleTime: Infinity, gcTime: 0, refetchOnWindowFocus: false, refetchOnReconnect: false, retry: false,
  });
  const reload = () => qc.invalidateQueries({ queryKey: ["changes", s.id] });
  const busy = s.status === "running" || s.status === "waiting_permission" || s.status === "starting";
  const repos = q.data?.repos ?? [];
  return (
    <div className="flex h-full flex-col" data-testid="changes">
      <div className="flex items-center gap-2 border-b border-slate-800 px-4 py-2">
        <h2 className="text-sm font-medium">Changes</h2>
        {q.data && <span className="text-xs text-slate-400">{q.data.files} file{q.data.files === 1 ? "" : "s"} · <Totals c={q.data} /></span>}
        <div className="ml-auto flex items-center gap-1">
          <select aria-label="Compare" className="rounded-md border border-slate-700 bg-slate-900 px-2 py-1 text-xs" value={scope} onChange={(e) => setScope(e.target.value)}>
            <option value="all">All changes</option>
            <option value="uncommitted">Uncommitted</option>
          </select>
          <Button size="sm" variant="ghost" aria-label="Refresh changes" disabled={q.isFetching} onClick={reload}>{q.isFetching ? <Spinner className="size-3.5" /> : "↻"}</Button>
          <Link to={`/sessions/${s.id}`} aria-label="Close changes" className="rounded-md px-2 py-1 text-xs text-slate-400 hover:bg-slate-800">✕</Link>
        </div>
      </div>
      <div className="min-h-0 flex-1 space-y-6 overflow-y-auto p-4">
        {q.isLoading && <p className="flex items-center gap-2 text-sm text-slate-400"><Spinner /> {s.workspace_status === "running" ? "Looking for changes…" : "Opening the environment…"}</p>}
        <ErrorText error={q.error} />
        {q.data && repos.length === 0 && <p className="py-6 text-center text-sm text-slate-500">This session has no Git repositories.</p>}
        {repos.map((r) => <Repo key={r.path} s={s} r={r} busy={busy} reload={reload} only={repos.length === 1} />)}
      </div>
    </div>
  );
}
