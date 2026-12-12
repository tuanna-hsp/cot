import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Link, NavLink, useLocation, useNavigate, useParams } from "react-router";
import { del, get, post, type Session, type Work } from "../lib/api";
import { Button, cx, Empty, ErrorText, Modal, Spinner } from "../components/ui";
import { ChangesPanel, Totals } from "../components/Changes";
import { SessionBadge, Thread } from "../components/Thread";
import { Terminal } from "../components/Terminal";

export function useSessions() {
  return useQuery({ queryKey: ["sessions"], queryFn: () => get<Session[]>("/sessions"), refetchInterval: 5000 });
}

function DeleteSessionModal({ s, onClose }: { s: Session; onClose: () => void }) {
  const qc = useQueryClient();
  const nav = useNavigate();
  const work = useQuery({ queryKey: ["work", s.id], queryFn: () => get<Work>(`/sessions/${s.id}/work`), gcTime: 0, staleTime: 0, retry: false });
  const unsaved = !!work.data && (!work.data.known || work.data.repos.length > 0);
  const remove = useMutation({
    // Only override the server's check for what is shown here.
    mutationFn: () => del(`/sessions/${s.id}${unsaved ? "?force=true" : ""}`),
    onSuccess: () => {
      qc.setQueryData<Session[]>(["sessions"], (l) => l?.filter((x) => x.id !== s.id));
      onClose();
      nav("/");
    },
    onError: () => work.refetch(),
  });
  return (
    <Modal title="Delete session?" onClose={onClose}>
      <div className="space-y-4 text-sm text-slate-300">
        <p>
          {work.data?.shared
            ? "This permanently deletes the conversation. Its files are kept, because another session uses them too."
            : "This permanently deletes the conversation and every file in this session's environment."}
        </p>
        {work.isFetching ? (
          <p className="flex items-center gap-2 text-slate-400"><Spinner className="size-3.5" /> Checking for unsaved work…</p>
        ) : work.data && !work.data.known ? (
          <p className="rounded-md bg-amber-500/10 px-3 py-2 text-amber-200">Twinbox could not check for unsaved work. Anything not pushed will be lost.</p>
        ) : unsaved ? (
          <div className="rounded-md bg-amber-500/10 px-3 py-2 text-amber-200" data-testid="unsaved-work">
            <p className="font-medium">This work is not pushed anywhere and will be lost:</p>
            <ul className="mt-1 list-disc pl-5">
              {work.data!.repos.map((r) => (
                <li key={r.path}>
                  <span className="font-mono text-xs">{r.path}</span>{r.branch && ` (${r.branch})`}:{" "}
                  {[
                    r.uncommitted && `${r.uncommitted} uncommitted file${r.uncommitted > 1 ? "s" : ""}`,
                    r.unpushed && `${r.unpushed} unpushed commit${r.unpushed > 1 ? "s" : ""}`,
                    r.stashes && `${r.stashes} stash${r.stashes > 1 ? "es" : ""}`,
                  ].filter(Boolean).join(", ")}
                </li>
              ))}
            </ul>
          </div>
        ) : work.data && !work.data.shared ? (
          <p className="text-slate-400">No uncommitted or unpushed git work found.</p>
        ) : null}
        <ErrorText error={work.error ?? remove.error} />
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="danger" busy={remove.isPending} disabled={work.isFetching || !work.data} onClick={() => remove.mutate()}>
            {unsaved ? "Delete anyway" : "Delete session"}
          </Button>
        </div>
      </div>
    </Modal>
  );
}

// The environment may be paused: resume it before connecting.
function SessionTerminal({ id }: { id: string }) {
  const qc = useQueryClient();
  const resume = useMutation({
    mutationFn: () => post<Session>(`/sessions/${id}/resume`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["sessions"] }),
  });
  const { mutate } = resume;
  useEffect(() => mutate(), [mutate, id]);
  if (resume.isSuccess) return <Terminal kind="sessions" name={id} />;
  return (
    <div className="flex h-full flex-col items-center justify-center gap-3 p-6 text-sm text-slate-400">
      {resume.error ? (
        <>
          <ErrorText error={resume.error} />
          <Button onClick={() => mutate()}>Try again</Button>
        </>
      ) : (
        <span className="flex items-center gap-2"><Spinner /> Opening the environment…</span>
      )}
    </div>
  );
}

export function SessionPage() {
  const { id = "" } = useParams();
  const loc = useLocation();
  const terminal = loc.pathname.endsWith("/terminal");
  const changes = loc.pathname.endsWith("/changes");
  const q = useQuery({ queryKey: ["session", id], queryFn: () => get<Session>(`/sessions/${id}`), refetchInterval: 5000 });
  const [deleting, setDeleting] = useState(false);

  if (q.isLoading) return <div className="p-6"><Spinner /></div>;
  if (!q.data)
    return (
      <div className="p-6">
        <Empty title="Session not found"><Link className="text-sky-300" to="/">Start a new session</Link></Empty>
      </div>
    );
  const s = q.data;
  const tab = ({ isActive }: { isActive: boolean }) =>
    cx("rounded-md px-2.5 py-1 text-xs", isActive ? "bg-slate-800 text-slate-100" : "text-slate-400 hover:text-slate-200");
  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center gap-3 border-b border-slate-800 px-5 py-2.5">
        <div className="min-w-0 flex-1">
          <h1 className="truncate text-sm font-medium text-slate-100">{s.title || "New session"}</h1>
          <div className="truncate text-xs text-slate-500">
            {s.harness} · {s.environment.split("@")[0] || "deleted template"} · <span className="font-mono">{s.cwd}</span>
          </div>
        </div>
        <nav className="flex gap-1">
          <NavLink end to={`/sessions/${id}`} className={tab}>Chat</NavLink>
          <NavLink to={`/sessions/${id}/changes`} className={tab}>
            Changes{s.changes && s.changes.files > 0 && <span className="ml-1.5"><Totals c={s.changes} /></span>}
          </NavLink>
          <NavLink to={`/sessions/${id}/terminal`} className={tab}>Terminal</NavLink>
        </nav>
        <Button size="sm" variant="ghost" className="text-rose-300" onClick={() => setDeleting(true)}>Delete</Button>
      </div>
      {s.workspace_status === "error" && (
        <p className="border-b border-slate-800 bg-rose-500/10 px-5 py-2 text-xs text-rose-200">This session's environment is broken. You can still read the conversation.</p>
      )}
      <div className="min-h-0 flex-1">
        {terminal ? <SessionTerminal key={id} id={id} /> : (
          <div className="flex h-full">
            <div className={cx("min-w-0 flex-1", changes && "hidden xl:block")}><Thread key={id} id={id} /></div>
            {changes && <div className="min-w-0 flex-1 border-slate-800 xl:border-l"><ChangesPanel key={id} s={s} /></div>}
          </div>
        )}
      </div>
      {deleting && <DeleteSessionModal s={s} onClose={() => setDeleting(false)} />}
    </div>
  );
}

export function SessionList() {
  const q = useSessions();
  return (
    <div className="min-h-0 flex-1 overflow-y-auto" data-testid="session-list">
      <ErrorText error={q.error} />
      {q.data?.length === 0 && <p className="px-3 py-2 text-xs text-slate-500">No sessions yet.</p>}
      {q.data?.map((s) => (
        <NavLink
          key={s.id}
          to={`/sessions/${s.id}`}
          className={({ isActive }) => cx("block rounded-md px-3 py-1.5", isActive ? "bg-slate-800" : "hover:bg-slate-800/50")}
        >
          <div className="truncate text-sm text-slate-200">{s.title || "New session"}</div>
          <div className="mt-0.5 flex items-center gap-1.5 text-xs text-slate-500">
            <span className="truncate">{s.harness} · {s.environment.split("@")[0]}</span>
            <span className="ml-auto shrink-0">{s.status !== "ended" && s.status !== "idle" && <SessionBadge s={s.status} />}</span>
          </div>
        </NavLink>
      ))}
    </div>
  );
}
