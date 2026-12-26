import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useRef, useState, type FormEvent } from "react";
import { Link, NavLink, useLocation, useNavigate, useParams } from "react-router";
import { del, get, post, type PullRequest, type Session, type Work } from "../lib/api";
import { useVisible } from "../lib/alerts";
import { Badge, barCls, Button, Caution, cx, DoneMark, Empty, ErrorText, Field, inputCls, menuItemCls, Modal, Popover, Spinner, timeAgo } from "../components/ui";
import { ChangesPanel, Totals } from "../components/Changes";
import { PlanPanel, SessionBadge, Thread, type PlanDoc } from "../components/Thread";
import { FilesPanel } from "../components/Files";
import { PreviewPanel } from "../components/Preview";
import { PanelBar, SidePanel, useSidePanelWidth } from "../components/SidePanel";
import { tip, useCommands, useShortcut, type ShortcutId } from "../lib/keys";
import { Terminal } from "../components/Terminal";
import { BrandMark } from "../components/BrandIcon";
import { Details, useCopyBranch } from "../components/Details";
import { BranchIcon } from "../components/rows";
import { useAgentName } from "../components/Options";
import { environmentLink } from "./Environments";

export function useSessions() {
  return useQuery({ queryKey: ["sessions"], queryFn: () => get<Session[]>("/sessions"), refetchInterval: 5000, refetchIntervalInBackground: true });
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
      <div className="space-y-4">
        <p>
          {work.data?.shared
            ? "This permanently deletes the conversation. Its files are kept, because another session uses them too."
            : "This permanently deletes the conversation and every file in this session."}
        </p>
        {work.isFetching ? (
          <p className="flex items-center gap-2 text-ink-soft"><Spinner className="size-3.5" /> Checking for unsaved work…</p>
        ) : work.data && !work.data.known ? (
          <Caution>Cot could not check for unsaved work. Anything not pushed will be lost.</Caution>
        ) : unsaved ? (
          <Caution data-testid="unsaved-work">
            <p className="font-medium">This work is not pushed anywhere and will be lost:</p>
            <ul className="mt-1 list-disc pl-5">
              {work.data!.repos.map((r) => (
                <li key={r.path}>
                  <span className="font-mono text-code-small">{r.path}</span>{r.branch && ` (${r.branch})`}:{" "}
                  {[
                    r.uncommitted && `${r.uncommitted} uncommitted file${r.uncommitted > 1 ? "s" : ""}`,
                    r.unpushed && `${r.unpushed} unpushed commit${r.unpushed > 1 ? "s" : ""}`,
                    r.stashes && `${r.stashes} stash${r.stashes > 1 ? "es" : ""}`,
                  ].filter(Boolean).join(", ")}
                </li>
              ))}
            </ul>
          </Caution>
        ) : work.data && !work.data.shared ? (
          <p className="text-ink-soft">No uncommitted or unpushed git work found.</p>
        ) : null}
        <ErrorText error={work.error ?? remove.error} />
        <div className="flex justify-end gap-2">
          <Button variant="ghost" data-autofocus onClick={onClose}>Cancel</Button>
          <Button variant="danger" busy={remove.isPending} disabled={work.isFetching || !work.data} onClick={() => remove.mutate()}>
            {unsaved ? "Delete anyway" : "Delete session"}
          </Button>
        </div>
      </div>
    </Modal>
  );
}

function RenameModal({ s, onClose }: { s: Session; onClose: () => void }) {
  const qc = useQueryClient();
  const [title, setTitle] = useState(s.title);
  const rename = useMutation({
    mutationFn: () => post(`/sessions/${s.id}/title`, { title }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["session", s.id] });
      qc.invalidateQueries({ queryKey: ["sessions"] });
      onClose();
    },
  });
  return (
    <Modal title="Rename session" onClose={onClose}>
      <form className="space-y-4" onSubmit={(e: FormEvent) => { e.preventDefault(); rename.mutate(); }}>
        <Field label="Name">
          <input className={inputCls} value={title} maxLength={200} autoFocus onFocus={(e) => e.target.select()} onChange={(e) => setTitle(e.target.value)} />
        </Field>
        <ErrorText error={rename.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={rename.isPending} disabled={!title.trim()}>Rename</Button>
        </div>
      </form>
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
  if (resume.isSuccess) return <Terminal kind="sessions" name={id} title="Terminal" />;
  return (
    <div className="flex h-full flex-col">
    <PanelBar title="Terminal" />
    <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 p-6 text-ink-soft">
      {resume.error ? (
        <>
          <ErrorText error={resume.error} />
          <Button onClick={() => mutate()}>Try again</Button>
        </>
      ) : (
        <span className="flex items-center gap-2"><Spinner /> Opening the environment…</span>
      )}
    </div>
    </div>
  );
}

const icon = { className: "size-4", viewBox: "0 0 16 16", fill: "none", stroke: "currentColor", strokeWidth: 1.3, strokeLinecap: "round", strokeLinejoin: "round", "aria-hidden": true } as const;

function ChangesIcon() {
  return <svg {...icon}><path d="M4.5 2.5h5l3 3v8h-8z" /><path d="M9.5 2.5v3h3M6.5 8.5h3M8 7v3M6.5 12h3" /></svg>;
}

function FilesIcon() {
  return <svg {...icon}><path d="M2 4.5a1 1 0 0 1 1-1h3l1.5 1.5H13a1 1 0 0 1 1 1V12a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1z" /></svg>;
}

function PreviewIcon() {
  return <svg {...icon}><rect x="2" y="3" width="12" height="10" rx="2" /><path d="M2 6.2h12M4.3 4.6h.01M6.3 4.6h.01" /></svg>;
}

function PlanIcon() {
  return <svg {...icon}><rect x="3" y="2.5" width="10" height="11" rx="1.5" /><path d="M5.5 5.5h5M5.5 8h5M5.5 10.5h3" /></svg>;
}

function TerminalIcon() {
  return <svg {...icon}><rect x="2" y="3" width="12" height="10" rx="2" /><path d="M5 6.5 7 8 5 9.5M8.5 10H11" /></svg>;
}

function DetailsIcon() {
  return <svg {...icon}><rect x="2" y="2.5" width="12" height="11" rx="2" /><path d="M5 6h6M5 8h6M5 10h4" /></svg>;
}

const toggleCls = (open: boolean) => cx(
  "inline-flex h-8 min-w-8 items-center justify-center gap-1.5 rounded-control px-2 transition-colors duration-150",
  open ? "bg-selected text-ink" : "text-ink-soft hover:bg-fill hover:text-ink",
);

// Under the title while the details are not shown: where the agent works, and
// the branch to copy. The environment links to its settings, where its scripts
// can be changed.
function Where({ s }: { s: Session }) {
  const copy = useCopyBranch();
  const repo = s.repos?.[0];
  const branch = s.changes?.branch;
  if (!s.environment && !repo && !branch) return null;
  return (
    <p className="flex min-w-0 items-center gap-1.5 text-caption text-ink-soft" data-testid="where">
      {s.environment && (
        <Link to={environmentLink(s.environment)} className="flex shrink-0 items-center gap-1 transition-colors duration-150 hover:text-ink" {...tip("Environment settings")}>
          <svg className="size-3" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" aria-hidden><path d="M8 1.8 13.5 4.8v6.4L8 14.2 2.5 11.2V4.8z" /><path d="M2.5 4.8 8 7.8l5.5-3M8 7.8v6.4" /></svg>
          {s.environment}
        </Link>
      )}
      {s.environment && (repo || branch) && <span aria-hidden className={cx(!branch && "sm:hidden")}>·</span>}
      {/* Wide enough, the title has it. */}
      {repo && <span className="truncate sm:hidden" title={s.repos!.join("\n")}>{repo}{s.repos!.length > 1 && ` +${s.repos!.length - 1}`}</span>}
      {repo && branch && <span aria-hidden className="sm:hidden">·</span>}
      {branch && (
        <button type="button" className="min-w-0 truncate font-mono text-code-small transition-colors duration-150 hover:text-ink" {...tip("Copy the branch name")}
          onClick={() => copy(branch)}>
          {branch}
        </button>
      )}
    </p>
  );
}

const DETAILS = "cot.details";
const ROOMY = 1000; // px: the details and a comfortable chat

export function SessionPage() {
  const agentName = useAgentName();
  const { id = "" } = useParams();
  const loc = useLocation();
  const terminal = loc.pathname.endsWith("/terminal");
  const changes = loc.pathname.endsWith("/changes");
  const files = loc.pathname.endsWith("/files");
  const preview = loc.pathname.endsWith("/preview");
  const planOpen = loc.pathname.endsWith("/plan");
  const q = useQuery({ queryKey: ["session", id], queryFn: () => get<Session>(`/sessions/${id}`), refetchInterval: 5000 });
  const [dialog, setDialog] = useState<"rename" | "delete" | null>(null);
  const nav = useNavigate();

  // Looking at a finished session makes it read.
  const qc = useQueryClient();
  const visible = useVisible();
  const unread = !!q.data?.unread && visible;
  useEffect(() => {
    if (!unread) return;
    const seen = (s: Session) => (s.id === id ? { ...s, unread: false } : s);
    post(`/sessions/${id}/seen`).then(() => {
      qc.setQueryData<Session>(["session", id], (s) => s && seen(s));
      qc.setQueryData<Session[]>(["sessions"], (l) => l?.map(seen));
    }, () => {});
  }, [unread, id, qc]);

  const side = useSidePanelWidth();
  // Panel bars leave room for the buttons that sit over them, however wide
  // the change totals make them.
  const navRef = useRef<HTMLElement>(null);
  const gridRef = useRef<HTMLDivElement>(null);
  // The details need room beside the chat, and give way to a side panel.
  const [roomy, setRoomy] = useState(() => innerWidth >= ROOMY + 272); // the sidebar
  const [wantDetails, setWantDetails] = useState(() => localStorage.getItem(DETAILS) !== "hidden");
  useEffect(() => localStorage.setItem(DETAILS, wantDetails ? "shown" : "hidden"), [wantDetails]);
  const panelOpen = changes || files || terminal || preview || planOpen;
  const canDetail = roomy && !panelOpen;
  const details = canDetail && wantDetails;
  useLayoutEffect(() => {
    const nav = navRef.current, grid = gridRef.current;
    if (!nav || !grid) return;
    const ro = new ResizeObserver(() => {
      grid.style.setProperty("--panel-buttons", `${nav.offsetWidth}px`);
      setRoomy(grid.offsetWidth >= ROOMY);
    });
    ro.observe(nav);
    ro.observe(grid);
    return () => ro.disconnect();
  });
  // Side panels: the same key opens and closes one.
  const hasRepos = !!q.data?.changes?.repo_count || !!q.data?.changes?.files || changes;
  const panels = [
    { key: "changes", path: "/changes", label: "Changes", open: changes, there: hasRepos },
    { key: "files", path: "/files", label: "Files", open: files, there: true },
    { key: "terminal", path: "/terminal", label: "Terminal", open: terminal, there: true },
  ] as const;
  // Closing the panel the focus is in returns it to the message box, once the
  // panel is gone: navigation can render after the next frame, and focus would
  // fall to the page when the panel unmounts.
  const refocus = useRef(false);
  const flip = (p: { open: boolean; path: string }) => {
    refocus.current = p.open && !!document.activeElement?.closest("[data-side-panel]");
    nav(`/sessions/${id}${p.open ? "" : p.path}`);
  };
  useEffect(() => {
    if (!refocus.current || changes || files || terminal || preview || planOpen) return;
    refocus.current = false;
    document.querySelector<HTMLElement>("textarea[aria-label=Message]")?.focus();
  }, [changes, files, terminal, preview, planOpen]);
  useShortcut("changes", () => flip(panels[0]), !!q.data && hasRepos);
  useShortcut("files", () => flip(panels[1]), !!q.data);
  useShortcut("terminal", () => flip(panels[2]), !!q.data);
  // The newest plan, which the thread finds. A plan that waits for approval
  // opens beside the chat once, where there is room and no other panel is open.
  const [plan, setPlan] = useState<PlanDoc>();
  const planPanel = { path: "/plan", open: planOpen, there: !!plan || planOpen };
  const previewPanel = { path: "/preview", open: preview };
  const offered = useRef(new Set<string>());
  useEffect(() => {
    if (!plan?.pending || offered.current.has(plan.requestId)) return;
    offered.current.add(plan.requestId);
    if (!changes && !files && !terminal && !preview && !planOpen && matchMedia("(min-width: 80rem)").matches) nav(`/sessions/${id}/plan`);
  }, [plan?.pending, plan?.requestId]); // eslint-disable-line react-hooks/exhaustive-deps
  useCommands(q.data ? [
    ...panels.filter((p) => p.there).map((p) => ({ id: p.key, label: `${p.open ? "Close" : "Open"} ${p.label}`, group: "Session", keys: p.key as ShortcutId, run: () => flip(p) })),
    { id: "preview", label: `${preview ? "Close" : "Open"} Preview`, group: "Session", run: () => flip(previewPanel) },
    ...(planPanel.there ? [{ id: "plan", label: `${planOpen ? "Close" : "Open"} Plan`, group: "Session", run: () => flip(planPanel) }] : []),
    ...(canDetail ? [{ id: "details", label: `${details ? "Hide" : "Show"} the details`, group: "Session", run: () => setWantDetails(!details) }] : []),
    { id: "rename", label: "Rename session…", group: "Session", run: () => setDialog("rename") },
    { id: "delete", label: "Delete session…", group: "Session", run: () => setDialog("delete") },
  ] : []);

  if (q.isLoading) return <div className="h-full p-7 text-ink-soft md:railless:pt-14"><Spinner /></div>;
  if (!q.data)
    return (
      <div className="h-full p-7 md:railless:pt-14">
        <Empty title="Session not found." action={<Link className="link" to="/">Start a new session</Link>}>It may have been deleted.</Empty>
      </div>
    );
  const s = q.data;
  // Opens its side panel, or closes it.
  const toggle = (path: string, open: boolean, key: ShortcutId | undefined, label: string) => ({
    to: `/sessions/${id}${open ? "" : path}`,
    "aria-expanded": open,
    ...tip(open ? `Close ${label}` : `Open ${label}`, key),
    "aria-label": label,
    className: toggleCls(open),
  });
  // A grid, so that the side panel can take the full height beside the header
  // and the thread, or cover the thread under the header where there is no room.
  return (
    <div ref={gridRef} className={cx("relative grid h-full grid-cols-[minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)]", panelOpen && "xl:grid-cols-[minmax(0,1fr)_var(--side)]", details && "grid-cols-[minmax(0,1fr)_18.5rem]!")}
      style={{ "--side": side.column } as React.CSSProperties}>
      {/* Part of the page, not a panel: in the Mac app it is the title bar. */}
      <header data-tauri-drag-region="deep" className={cx(barCls.replace("flex-wrap", "flex-nowrap"), "col-start-1 row-start-1", details && "col-span-2")}>
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 items-center gap-1.5">
            <span className="hidden min-w-0 shrink items-center gap-2 text-ink-soft sm:flex" title={s.repos?.join("\n")}>
              <Monogram name={place(s)} /><span className="truncate">{place(s)}</span>
              {(s.repos?.length ?? 0) > 1 && <span className="shrink-0 text-caption">+{s.repos!.length - 1}</span>}
              <span aria-hidden className="mx-0.5">/</span>
            </span>
            <h1 className="min-w-12 shrink-[0.5] truncate text-title" title={s.title}>{s.title || "New session"}</h1>
            <Popover label="Session menu" tip="Rename, delete and details" panelClass="top-full left-0 mt-1 w-72 p-1.5"
              buttonClass="grid size-6 shrink-0 place-items-center rounded-code text-ink-soft transition-colors duration-150 hover:bg-fill hover:text-ink"
              button={<svg className="size-3" viewBox="0 0 12 12" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden><path d="M3 4.5l3 3 3-3" strokeLinecap="round" strokeLinejoin="round" /></svg>}>
              {(close) => (
                <>
                  <button type="button" className={menuItemCls} onClick={() => { close(); setDialog("rename"); }}>Rename…</button>
                  <button type="button" className={cx(menuItemCls, "text-danger-text")} onClick={() => { close(); setDialog("delete"); }}>Delete…</button>
                  <dl className="mt-1.5 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 border-t border-line px-2.5 pt-2 pb-1 text-caption">
                    <dt className="text-ink-soft">Agent</dt><dd>{agentName(s.harness)}</dd>
                    <dt className="text-ink-soft">Environment</dt><dd className="break-all">{s.environment || "Deleted"}</dd>
                    {!!s.repos?.length && <><dt className="text-ink-soft">{s.repos.length > 1 ? "Repositories" : "Repository"}</dt><dd className="break-all">{s.repos.join(", ")}</dd></>}
                    {s.changes?.branch && <><dt className="text-ink-soft">Branch</dt><dd className="font-mono break-all">{s.changes.branch}</dd></>}
                    <dt className="text-ink-soft">Folder</dt><dd className="font-mono break-all">{s.cwd}</dd>
                  </dl>
                </>
              )}
            </Popover>
            <span className="ml-1 hidden shrink-0 sm:block"><SessionBadge s={s.status} /></span>
          </div>
          {/* On a phone the status has no room beside the title. */}
          <div className="flex items-center gap-1.5">
            <span className="contents sm:hidden"><SessionBadge s={s.status} /></span>
            {!details && <div className={cx("min-w-0", s.status !== "idle" && s.status !== "ended" && "hidden sm:block")}><Where s={s} /></div>}
          </div>
        </div>
        {/* Beside a wide side panel the buttons stay in the top-right corner,
            where they are when it is closed. */}
        <nav ref={navRef} aria-label="Side panel" className={cx("flex shrink-0 gap-0.5", panelOpen && "xl:absolute xl:top-2.5 xl:right-3 xl:z-10")}>
          {canDetail && (
            <button type="button" aria-label="Details" aria-expanded={details} {...tip(details ? "Hide the details" : "Show the details")}
              className={toggleCls(details)} onClick={() => setWantDetails(!details)}><DetailsIcon /></button>
          )}
          {hasRepos && (
            <Link {...toggle("/changes", changes, "changes", "Changes")}>
              <ChangesIcon />{s.changes && s.changes.files > 0 && <Totals c={s.changes} />}
            </Link>
          )}
          <Link {...toggle("/files", files, "files", "Files")}><FilesIcon /></Link>
          <Link {...toggle("/terminal", terminal, "terminal", "Terminal")}><TerminalIcon /></Link>
          <Link {...toggle("/preview", preview, undefined, "Preview")}><PreviewIcon /></Link>
          {planPanel.there && <Link {...toggle("/plan", planOpen, undefined, "Plan")}><PlanIcon /></Link>}
        </nav>
      </header>
      <div className={cx("col-start-1 row-start-2 flex min-h-0 flex-col", panelOpen && "hidden xl:flex")}>
        {s.workspace_status === "error" && (
          <div className="px-4"><ErrorText error="This session's copy of the environment is broken. You can still read the conversation." /></div>
        )}
        <div className="min-h-0 flex-1"><Thread key={id} id={id} onPlan={setPlan} details={details} planShown={planOpen} onShowPlan={() => nav(`/sessions/${id}/plan`)} /></div>
      </div>
      {details && <div className="col-start-2 row-start-2 min-h-0 overflow-y-auto pt-1 pr-3 pb-3"><Details s={s} resting={s.status === "idle" || s.status === "ended"} /></div>}
      {panelOpen && (
        <SidePanel width={side.width} change={side.change} className="col-start-1 row-start-2 xl:col-start-2 xl:row-span-2 xl:row-start-1">
          {changes ? <ChangesPanel key={id} s={s} /> : files ? <FilesPanel key={id} s={s} /> : preview ? <PreviewPanel key={id} s={s} /> : planOpen ? <PlanPanel plan={plan} /> : <SessionTerminal key={id} id={id} />}
        </SidePanel>
      )}
      {dialog === "delete" && <DeleteSessionModal s={s} onClose={() => setDialog(null)} />}
      {dialog === "rename" && <RenameModal s={s} onClose={() => setDialog(null)} />}
    </div>
  );
}

const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);
// The repository the agent works in, or else the environment.
const place = (s: Session) => (s.repos?.length ? baseName(s.repos[0]) : s.cwd && s.cwd !== "/home/dev" ? baseName(s.cwd) : s.environment);

// Tells projects apart at a glance: the hue comes from the name.
function Monogram({ name }: { name: string }) {
  const words = name.split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  const letters = words.length > 1 ? words[0][0] + words[1][0] : (words[0]?.[0] ?? "") + (words[0]?.slice(1).at(-1) ?? "");
  let hue = 0;
  for (const c of name) hue = (hue * 31 + c.codePointAt(0)!) % 360;
  return <span aria-hidden className="monogram" style={{ "--hue": hue } as React.CSSProperties}>{letters}</span>;
}

// The shape tells merged from the rest, so the colour is not the only sign.
function PRMark({ pr }: { pr: PullRequest }) {
  const merged = pr.state === "merged";
  const label = `Pull request #${pr.number} ${pr.state}`;
  return (
    <span className={cx("inline-flex shrink-0", merged ? "text-merged-text" : pr.state === "open" ? "text-success-text" : "text-ink-soft")} title={label} aria-label={label} data-testid="pr-mark">
      <svg className="size-3" viewBox="0 0 12 12" fill="none" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
        <circle cx="3" cy="2.5" r="1.3" /><circle cx="3" cy="9.5" r="1.3" />
        {merged ? <><circle cx="9" cy="6.5" r="1.3" /><path d="M3 3.8v4.4M3 3.8C3 5.4 4.4 6.5 6 6.5h1.7" /></>
          : <><circle cx="9" cy="9.5" r="1.3" /><path d="M3 3.8v4.4M9 8.2V5.5a2 2 0 0 0-2-2H5.3m1.2-1.2L5.3 3.5l1.2 1.2" /></>}
      </svg>
    </span>
  );
}

function SessionRow({ s }: { s: Session }) {
  const waiting = s.status === "waiting_permission";
  const busy = s.status === "running" || s.status === "starting";
  const title = s.title || "New session";
  const more = (s.repos?.length ?? 0) - 1;
  const pr = s.changes?.git?.find((r) => r.pr)?.pr;
  const branch = s.changes?.branch;
  const step = (waiting || busy) && s.step;
  // The last line has what else there is to know; without one, the title does.
  const marks = (
    <span className="ml-auto flex shrink-0 items-center gap-1.5 text-ink-soft">
      {pr && <PRMark pr={pr} />}
      <BrandMark id={s.harness} className="size-3.5 opacity-70" />
    </span>
  );
  return (
    <NavLink
      to={`/sessions/${s.id}`} title={[title, ...(s.repos?.length ? s.repos : [place(s)])].join("\n")}
      className={({ isActive }) => cx("block rounded-control px-2 py-2 transition-colors duration-150", isActive ? "bg-selected" : "hover:bg-fill")}
    >
      {({ isActive }) => {
        const done = s.unread && !isActive;
        return (
          <>
            <div className="flex items-center gap-2 text-caption text-ink-soft">
              <Monogram name={place(s)} />
              <span className="flex min-w-0 flex-1 gap-1.5" data-testid="place">
                <span className="truncate">{place(s)}</span>
                {more > 0 && <span className="shrink-0 tabular-nums" aria-label={`and ${more} more`}>+{more}</span>}
              </span>
              {waiting ? <span className="flex shrink-0 items-center gap-1 font-medium text-warning-text"><ShieldIcon />Approval</span>
                : busy ? <span className="flex shrink-0 items-center gap-1.5 text-success-text"><span aria-hidden className="size-1.5 animate-live rounded-full bg-live" />{s.status === "starting" ? "Setting up" : "Working"}</span>
                : done ? <span className="flex shrink-0 items-center gap-1 font-medium text-success-text"><DoneMark />Done</span>
                : <span className="shrink-0 tabular-nums">{timeAgo(s.active_at).replace(" ago", "")}</span>}
            </div>
            <div className="mt-0.5 flex items-center gap-2">
              <span className={cx("min-w-0 truncate text-body", isActive || done || waiting ? "font-medium" : "text-ink-medium")}>{title}</span>
              {!step && !branch && marks}
            </div>
            {(step || branch) && (
              <div className="mt-0.5 flex items-center gap-1.5 text-caption text-ink-soft">
                {/* What it wants or does says more than where it is. */}
                {step ? <span className={cx("min-w-0 truncate font-mono text-code-small leading-4", waiting && "text-warning-text")} data-testid="step">{step}</span>
                  : <><BranchIcon className="size-3 shrink-0" /><span className="min-w-0 truncate">{branch}</span></>}
                {marks}
              </div>
            )}
            {s.workspace_status === "error" && <div className="mt-1"><Badge status="error">Broken</Badge></div>}
          </>
        );
      }}
    </NavLink>
  );
}

function ShieldIcon() {
  return <svg {...icon} className="size-3.5"><path d="M8 1.8 13 3.6v3.9c0 3.2-2.2 5.5-5 6.7-2.8-1.2-5-3.5-5-6.7V3.6z" /><path d="M8 5.2v3M8 10.4h.01" /></svg>;
}

const groups: { name: string; has: (s: Session) => boolean }[] = [
  { name: "Waiting on you", has: (s) => s.status === "waiting_permission" },
  { name: "Working", has: (s) => s.status === "running" || s.status === "starting" },
  { name: "Recent", has: (s) => s.status === "idle" || s.status === "ended" },
];

// In the order of the rail.
export const ordered = (l: Session[]) => groups.flatMap((g) => l.filter(g.has));

export function SessionList() {
  const q = useSessions();
  const found = q.data ?? [];
  return (
    <>
      <div className="-mx-1 min-h-0 flex-1 overflow-y-auto px-1 py-1" data-testid="session-list">
        <ErrorText error={q.error} />
        {q.data?.length === 0 && <p className="px-2 py-2 text-ink-soft">No sessions yet.</p>}
        {groups.map((g) => {
          const list = found.filter(g.has);
          return list.length > 0 && (
            <section key={g.name} className="mb-2">
              <h2 className="flex justify-between px-2 pt-1 pb-1 text-caption font-medium text-ink-soft">{g.name}<span className="tabular-nums" aria-hidden>{list.length}</span></h2>
              <div className="space-y-0.5">{list.map((s) => <SessionRow key={s.id} s={s} />)}</div>
            </section>
          );
        })}
      </div>
    </>
  );
}
