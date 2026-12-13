import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Fragment, useMemo, useRef, useState } from "react";
import { tip, useShortcut } from "../lib/keys";
import { Link, useNavigate } from "react-router";
import { commentsMessage, isOn, lineOf, type Comment } from "../lib/comments";
import { useDraft } from "../lib/draft";
import { get, post, type Changes, type PullRequest, type RepoChanges, type Session } from "../lib/api";
import { parsePatch, type DiffFile, type DiffLine } from "../lib/patch";
import { Badge, Button, Caution, Chevron, CloseIcon, cx, ErrorText, IconButton, inputCls, pillSelectCls, Spinner, useToast } from "./ui";

export function Totals({ c, machine }: { c: { additions: number; deletions: number }; machine?: boolean }) {
  return (
    <span className="font-mono text-code-small font-normal">
      <span className={machine ? "text-diff-add" : "text-success-text"}>+{c.additions}</span>{" "}
      <span className={machine ? "text-diff-del" : "text-danger-text"}>−{c.deletions}</span>
    </span>
  );
}

const LARGE = 400; // lines; larger files start collapsed

function CommentForm({ line, onAdd, onClose }: { line: number; onAdd: (text: string) => void; onClose: () => void }) {
  const [text, setText] = useState("");
  const add = () => { if (text.trim()) { onAdd(text.trim()); onClose(); } };
  return (
    <div className="space-y-2">
      <textarea aria-label={`Comment on line ${line}`} className={cx(inputCls, "block min-h-16")} placeholder="What should change here?" value={text} autoFocus onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing) return;
          if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); add(); }
          if (e.key === "Escape") { e.preventDefault(); onClose(); }
        }} />
      <div className="flex gap-2">
        <Button size="sm" variant="primary" disabled={!text.trim()} onClick={add}>Add comment</Button>
        <Button size="sm" variant="ghost" onClick={onClose}>Cancel</Button>
      </div>
    </div>
  );
}

function CommentText({ c, onRemove, where }: { c: Comment; onRemove: () => void; where?: boolean }) {
  return (
    <div className="flex items-start gap-2" data-testid="comment">
      <p className="min-w-0 flex-1 whitespace-pre-wrap [overflow-wrap:anywhere]">
        {where && <span className="block font-mono text-code-small text-ink-soft">{c.file}:{c.line}</span>}
        {c.text}
      </p>
      <IconButton label="Remove comment" className="-my-1" onClick={onRemove}><CloseIcon /></IconButton>
    </div>
  );
}

type Review = { comments: Comment[]; add: (c: Omit<Comment, "id">) => void; remove: (id: string) => void };

function FileDiff({ f, repo, session, review }: { f: DiffFile; repo: string; session: string; review: Review }) {
  const comments = review.comments.filter((c) => c.repo === repo && c.file === f.path);
  const [open, setOpen] = useState(f.lines.length <= LARGE || comments.length > 0);
  const [writing, setWriting] = useState<DiffLine | null>(null);
  return (
    <div className="on-machine overflow-hidden rounded-tile bg-machine text-machine-ink shadow-machine" data-testid="file-diff">
      <div className="flex items-center">
      <button className="flex min-w-0 flex-1 items-center gap-2 px-3 py-2 text-left" onClick={() => setOpen(!open)} aria-expanded={open} data-file-head>
        <Chevron open={open} className="text-machine-ink-soft" />
        <span className="min-w-0 flex-1 truncate font-mono text-code-small" title={f.path}>{f.from && `${f.from} → `}{f.path}</span>
        {f.status !== "modified" && <span className="text-caption text-machine-ink-soft">{f.status}</span>}
        <Totals machine c={{ additions: f.adds, deletions: f.dels }} />
      </button>
      {f.status !== "deleted" && !f.binary && (
        <Link to={`/sessions/${session}/files?file=${encodeURIComponent(`${repo}/${f.path}`)}`} aria-label={`Edit ${f.path}`}
          className="mr-1.5 shrink-0 rounded-pill px-2 py-0.5 text-caption text-machine-ink-soft transition-colors duration-150 hover:bg-machine-raised hover:text-machine-ink">Edit</Link>
      )}
      </div>
      {open && (
        <div className="overflow-x-auto border-t border-machine-line py-1 font-mono text-code-small">
          {f.binary ? <p className="px-3 py-1 text-machine-ink-soft">Binary file</p> : f.lines.length === 0 ? <p className="px-3 py-1 text-machine-ink-soft">No text changes</p> : (
            <table className="w-full border-collapse">
              <tbody>
                {f.lines.map((l, i) =>
                  l.t === "hunk" || l.t === "note" ? (
                    <tr key={i} className="bg-machine-raised text-machine-ink-soft"><td className="px-2 text-right select-none" colSpan={2}>{l.t === "hunk" ? "⋯" : ""}</td><td className="px-2 whitespace-pre">{l.text}</td></tr>
                  ) : (
                    <Fragment key={i}>
                    <tr className={cx("group/line", l.t === "add" && "bg-diff-add-tint text-diff-add", l.t === "del" && "bg-diff-del-tint text-diff-del")}>
                      <td className="relative w-10 px-1.5 text-right text-machine-ink-soft tabular-nums select-none">
                        {l.old}
                        <button type="button" aria-label={`Comment on line ${lineOf(l)}`} {...tip("Comment on this line")} onClick={() => setWriting(l)}
                          className="absolute top-0 left-0.5 grid size-4.5 place-items-center rounded-[5px] bg-machine-ink text-machine opacity-0 group-hover/line:opacity-100 focus-visible:opacity-100">
                          <svg className="size-2.5" viewBox="0 0 10 10" fill="none" aria-hidden><path d="M5 1.5v7M1.5 5h7" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" /></svg>
                        </button>
                      </td>
                      <td className="w-10 px-1.5 text-right text-machine-ink-soft tabular-nums select-none">{l.new}</td>
                      <td className="px-2 whitespace-pre"><span className="select-none">{l.t === "add" ? "+" : l.t === "del" ? "-" : " "}</span>{l.text}</td>
                    </tr>
                    {(writing === l || comments.some((c) => isOn(c, l))) && (
                      <tr>
                        <td colSpan={3} className="p-0">
                          <div className="off-machine sticky left-0 w-[min(28rem,calc(100vw-4rem))] p-2 font-sans text-body">
                            <div className="space-y-2 rounded-code bg-raised px-3 py-2 text-ink">
                              {comments.filter((c) => isOn(c, l)).map((c) => <CommentText key={c.id} c={c} onRemove={() => review.remove(c.id)} />)}
                              {writing === l && <CommentForm line={lineOf(l)} onClose={() => setWriting(null)} onAdd={(text) => review.add({ repo, file: f.path, kind: l.t, line: lineOf(l), code: l.text, text })} />}
                            </div>
                          </div>
                        </td>
                      </tr>
                    )}
                    </Fragment>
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

const prTone = { open: "success", draft: "neutral", merged: "success", closed: "neutral" } as const;

export function PRBadge({ pr }: { pr: PullRequest }) {
  const c = pr.checks;
  return (
    <a href={pr.url} target="_blank" rel="noreferrer" className="inline-flex flex-wrap items-center gap-1.5 rounded-pill hover:underline" title={pr.title} data-testid="pull-request">
      <Badge status={pr.state} tone={prTone[pr.state]}>#{pr.number} {pr.state}</Badge>
      {c.failed > 0 ? <Badge status="failed" tone="danger">{c.failed} failing</Badge> : c.pending > 0 ? <Badge status="pending" tone="busy">{c.pending} running</Badge> : c.passed > 0 ? <span className="text-caption text-ink-soft">checks passed</span> : null}
    </a>
  );
}

function Repo({ s, r, only, review }: { s: Session; r: RepoChanges; only: boolean; review: Review }) {
  const files = useMemo(() => parsePatch(r.patch), [r.patch]);
  // The agent may have changed the line since.
  const lost = review.comments.filter((c) => c.repo === r.path && !files.some((f) => f.path === c.file && f.lines.some((l) => isOn(c, l))));
  const idle = !r.error && files.length === 0 && !r.uncommitted && !r.ahead;
  const [open, setOpen] = useState<boolean | null>(null);
  const show = open ?? (only || !idle);
  return (
    <section className="space-y-2" data-testid="repo-changes">
      <button className="flex w-full items-center gap-2 text-left" onClick={() => setOpen(!show)} aria-expanded={show}>
        <Chevron open={show} className="text-ink-soft" />
        <span className="truncate text-title">{r.name}</span>
        <span className="min-w-0 flex-1 truncate font-mono text-code-small text-ink-soft" title={r.path}>{r.branch || "detached"}{r.base && !r.on_base && ` → ${r.base}`}</span>
        <span className="shrink-0">{idle ? <span className="text-caption text-ink-soft">No changes</span> : <Totals c={r} />}</span>
      </button>
      {show && (
        <>
          {r.pr && <PRBadge pr={r.pr} />}
          {r.error && <ErrorText error={r.error} />}
          {only && idle && <p className="py-2 text-ink-soft">No changes yet.</p>}
          {lost.length > 0 && (
            <div className="space-y-2 rounded-tile px-3 py-2 shadow-hairline">
              <p className="text-caption text-ink-soft">These lines have changed since you commented:</p>
              {lost.map((c) => <CommentText key={c.id} c={c} where onRemove={() => review.remove(c.id)} />)}
            </div>
          )}
          {files.map((f) => <FileDiff key={`${f.path}:${f.adds}:${f.dels}`} f={f} repo={r.path} session={s.id} review={review} />)}
          {r.truncated && <Caution>The diff is too large to show in full. {r.files} files changed; use the terminal to see the rest.</Caution>}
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
  const toast = useToast();
  const nav = useNavigate();
  const [comments, setComments] = useDraft<Comment[]>(`review.${s.id}`, []);
  // ] and [ move between the files, from the one with the focus.
  const list = useRef<HTMLDivElement>(null);
  const jump = (by: number) => {
    const heads = [...(list.current?.querySelectorAll<HTMLElement>("[data-file-head]") ?? [])];
    if (!heads.length) return;
    const at = heads.findIndex((h) => h.closest("[data-testid=file-diff]")?.contains(document.activeElement));
    const next = heads[at < 0 ? (by > 0 ? 0 : heads.length - 1) : Math.min(heads.length - 1, Math.max(0, at + by))];
    next.focus();
    next.scrollIntoView({ block: "start" });
  };
  useShortcut("nextFile", () => jump(1));
  useShortcut("prevFile", () => jump(-1));
  const review: Review = {
    comments,
    add: (c) => setComments((l) => [...l, { ...c, id: `${Date.now()}-${l.length}` }]),
    remove: (id) => setComments((l) => l.filter((c) => c.id !== id)),
  };
  const send = useMutation({
    mutationFn: () => post(`/sessions/${s.id}/prompt`, { text: commentsMessage(comments) }),
    onSuccess: () => {
      setComments([]);
      toast(busy ? "Your comments are sent when the agent is done" : "Comments sent");
      qc.invalidateQueries({ queryKey: ["session", s.id] });
      if (innerWidth < 1280) nav(`/sessions/${s.id}`); // the chat is hidden
    },
    onError: (e) => toast((e as Error).message, "error"),
  });
  return (
    <div className="flex h-full flex-col" data-testid="changes">
      <div className="flex items-center gap-2 min-h-11 py-1.5 pr-2 pl-4">
        <h2 className="text-title">Changes</h2>
        {q.data && <span className="text-caption text-ink-soft">{q.data.files} file{q.data.files === 1 ? "" : "s"} · <Totals c={q.data} /></span>}
        <div className="ml-auto flex items-center gap-1">
          <select aria-label="Compare" className={pillSelectCls} value={scope} onChange={(e) => setScope(e.target.value)}>
            <option value="all">All changes</option>
            <option value="uncommitted">Uncommitted</option>
          </select>
          <IconButton label="Refresh changes" disabled={q.isFetching} onClick={reload}>
            {q.isFetching ? <Spinner className="size-3.5" /> : (
              <svg className="size-3.5" viewBox="0 0 14 14" fill="none" aria-hidden><path d="M11.8 7A4.8 4.8 0 1 1 10.2 3.4L11.8 5M11.8 2v3h-3" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" /></svg>
            )}
          </IconButton>
        </div>
      </div>
      <div ref={list} className="min-h-0 flex-1 space-y-6 overflow-y-auto px-4 pt-1 pb-4">
        {q.isLoading && <p className="flex items-center gap-2 text-ink-soft"><Spinner /> {s.workspace_status === "running" ? "Looking for changes…" : "Opening the environment…"}</p>}
        <ErrorText error={q.error} />
        {q.data && repos.length === 0 && <p className="py-2 text-ink-soft">This session has no Git repositories.</p>}
        {repos.map((r) => <Repo key={r.path} s={s} r={r} only={repos.length === 1} review={review} />)}
      </div>
      {comments.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 border-t border-line px-4 py-2.5" data-testid="review">
          <span className="flex-1 text-ink-soft">{comments.length} comment{comments.length > 1 ? "s" : ""}</span>
          <Button size="sm" variant="ghost" disabled={send.isPending} onClick={() => setComments([])}>Discard</Button>
          <Button size="sm" variant="primary" busy={send.isPending} disabled={s.status === "starting"} onClick={() => send.mutate()}>Send to the agent</Button>
        </div>
      )}
    </div>
  );
}
