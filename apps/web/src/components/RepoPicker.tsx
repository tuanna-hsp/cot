import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { get, type EnvRepo, type GitHubRepo, type RepoPick } from "../lib/api";
import { Button, CloseIcon, cx, floatCls, IconButton, inputCls, Spinner } from "./ui";
import { settingsLink } from "../pages/Settings";

const ghName = (url?: string) => url?.match(/github\.com[/:]([^/]+\/[^/]+?)(?:\.git)?\/?$/)?.[1];
export const pickKey = (p: RepoPick) => (p.repo ? `repo:${(ghName(p.repo) ?? p.repo).toLowerCase()}` : `path:${p.path}`);
const label = (p: RepoPick) => (p.repo ? ghName(p.repo) ?? p.repo.replace(/^https:\/\//, "").replace(/\.git$/, "") : p.path!.replace("/home/dev/", "~/"));

// A repository of the environment is picked by its GitHub name if it has one,
// so that it is the same entry as in the GitHub list.
const envPick = (r: EnvRepo): RepoPick => (ghName(r.remote) ? { repo: ghName(r.remote)! } : { path: r.path });

function Chip({ pick, first, many, onChange, onRemove }: { pick: RepoPick; first: boolean; many: boolean; onChange: (p: RepoPick) => void; onRemove: () => void }) {
  const gh = pick.repo && (ghName(pick.repo) ?? (pick.repo.includes("://") ? undefined : pick.repo));
  const [editing, setEditing] = useState(false);
  const branches = useQuery({
    queryKey: ["branches", gh], enabled: editing && !!gh, staleTime: 60_000, retry: false,
    queryFn: () => get<string[]>(`/github/branches?repo=${encodeURIComponent(gh!)}`),
  });
  const listId = `branches-${pickKey(pick)}`;
  return (
    <span className="inline-flex h-7 max-w-full items-center gap-1 rounded-pill pr-0.5 pl-3 shadow-hairline" data-testid="picked-repo">
      <span className="truncate text-label" title={first && many ? "The agent starts in this repository" : undefined}>{label(pick)}</span>
      {editing ? (
        <>
          <input
            aria-label={`Base branch of ${label(pick)}`} autoFocus list={listId} defaultValue={pick.branch ?? ""} placeholder="default branch"
            className="w-36 rounded-code bg-raised px-2 font-mono text-code-small shadow-hairline"
            onBlur={(e) => { onChange({ ...pick, branch: e.target.value.trim() || undefined }); setEditing(false); }}
            onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); e.currentTarget.blur(); } }}
          />
          <datalist id={listId}>{branches.data?.map((b) => <option key={b} value={b} />)}</datalist>
        </>
      ) : (
        <button type="button" className="truncate rounded-pill px-1.5 font-mono text-code-small text-ink-soft hover:bg-fill hover:text-ink" title="Start from another branch" onClick={() => setEditing(true)}>
          {pick.branch ?? "default branch"} ▾
        </button>
      )}
      <IconButton label={`Remove ${label(pick)}`} className="size-6" onClick={onRemove}><CloseIcon /></IconButton>
    </span>
  );
}

// Picks the repositories to work on: the environment's own, the user's on
// GitHub, or any https URL.
// inRow: the list opens under the whole row the picker sits in (which must be
// positioned), so it is wide even when the button sits far to the right.
export function RepoPicker({ env, value, onChange, github, inRow }: { env: EnvRepo[]; value: RepoPick[]; onChange: (v: RepoPick[]) => void; github: boolean; inRow?: boolean }) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState("");
  const box = useRef<HTMLDivElement>(null);
  const repos = useQuery({ queryKey: ["github-repos"], queryFn: () => get<GitHubRepo[]>("/github/repos"), enabled: open && github, staleTime: 60_000, retry: false });

  useEffect(() => {
    if (!open) return;
    const out = (e: MouseEvent) => !box.current?.contains(e.target as Node) && setOpen(false);
    document.addEventListener("mousedown", out);
    return () => document.removeEventListener("mousedown", out);
  }, [open]);

  const picked = new Set(value.map(pickKey));
  const toggle = (p: RepoPick) => onChange(picked.has(pickKey(p)) ? value.filter((v) => pickKey(v) !== pickKey(p)) : [...value, p]);
  const needle = q.trim().toLowerCase();
  const envRows = env.map((r) => ({ pick: envPick(r), note: ghName(r.remote) ? r.path.replace("/home/dev/", "~/") : r.branch ?? "" }));
  const inEnv = new Set(envRows.map((r) => pickKey(r.pick)));
  const hubRows = (repos.data ?? [])
    .map((r) => ({ pick: { repo: r.full_name } as RepoPick, note: "" }))
    .filter((r) => !inEnv.has(pickKey(r.pick)));
  const match = (r: { pick: RepoPick; note: string }) => !needle || label(r.pick).toLowerCase().includes(needle) || r.note.toLowerCase().includes(needle);
  const typed = q.trim();
  const url = /^https:\/\/[^\s@]+\/[^\s@]+$/.test(typed) || /^[A-Za-z0-9][A-Za-z0-9-]*\/[A-Za-z0-9._-]+$/.test(typed) ? ({ repo: typed } as RepoPick) : null;
  const known = [...envRows, ...hubRows].some((r) => url && pickKey(r.pick) === pickKey(url));

  const row = (r: { pick: RepoPick; note: string }) => (
    <label key={pickKey(r.pick)} className="flex cursor-pointer items-center gap-2.5 rounded-code px-2.5 py-1.5 hover:bg-fill">
      <input type="checkbox" checked={picked.has(pickKey(r.pick))} onChange={() => toggle(r.pick)} />
      <span className="min-w-0 flex-1 truncate">{label(r.pick)}</span>
      {r.note && <span className="shrink-0 text-caption text-ink-soft">{r.note}</span>}
    </label>
  );
  const head = (t: string) => <div className="px-2.5 pt-2.5 pb-1 text-caption font-medium text-ink-soft">{t}</div>;

  return (
    <div ref={box} className={inRow ? undefined : "relative"} onKeyDown={(e) => e.key === "Escape" && setOpen(false)}>
      <div className="flex flex-wrap items-center gap-2">
        {value.map((p, i) => (
          <Chip key={pickKey(p)} pick={p} first={i === 0} many={value.length > 1} onRemove={() => toggle(p)} onChange={(n) => onChange(value.map((v) => (v === p ? n : v)))} />
        ))}
        <Button type="button" size="sm" aria-expanded={open} onClick={() => setOpen(!open)}>{value.length ? "+ Add" : "+ Add repositories"}</Button>
      </div>
      {open && (
        <div role="dialog" aria-label="Repositories" className={cx(floatCls, "absolute top-full left-0 z-30 mt-1.5 w-full max-w-[16rem] p-2")}>
          <input
            aria-label="Search repositories" autoFocus className={inputCls} placeholder="Search, or paste an https URL" value={q} onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => {
              if (e.key !== "Enter") return;
              e.preventDefault();
              const hit = [...envRows, ...hubRows].filter(match);
              const p = url && !known ? url : hit.length === 1 ? hit[0].pick : null;
              if (p) { if (!picked.has(pickKey(p))) toggle(p); setQ(""); }
            }}
          />
          <div className="mt-1 max-h-[min(18rem,40vh)] overflow-y-auto">
            {url && !known && row({ pick: url, note: "clone" })}
            {envRows.some(match) && <>{head("In this environment")}{envRows.filter(match).map(row)}</>}
            {github ? (
              <>
                {head("GitHub")}
                {repos.isLoading && <p className="flex items-center gap-2 px-2.5 py-2 text-ink-soft"><Spinner className="size-3" /> Loading your repositories…</p>}
                {repos.error && <p className="px-2.5 py-2 text-danger-text">{repos.error.message}</p>}
                {hubRows.filter(match).slice(0, 100).map(row)}
                {repos.data && !hubRows.some(match) && <p className="px-2.5 py-2 text-ink-soft">No match.</p>}
              </>
            ) : (
              <p className="px-2.5 py-2 text-ink-soft">
                <Link className="link" to={settingsLink("credentials")}>Connect GitHub</Link> to pick from your repositories.
              </p>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
