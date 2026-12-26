import { Link } from "react-router";
import type { Session } from "../lib/api";
import { tip } from "../lib/keys";
import { environmentLink } from "../pages/Environments";
import { BrandMark } from "./BrandIcon";
import { Totals } from "./Changes";
import { GitActions } from "./GitActions";
import { useAgentName } from "./Options";
import { AgentIcon, BoxIcon, BranchIcon, DiffIcon, RepoIcon, rowCls } from "./rows";
import { useToast } from "./ui";

export function useCopyBranch() {
  const toast = useToast();
  return (branch: string) => navigator.clipboard?.writeText(branch).then(() => toast("Branch name copied"), () => toast("Could not copy the branch name", "error"));
}

// A card beside the chat: where the agent works, and what became of its work.
export function Details({ s, resting }: { s: Session; resting: boolean }) {
  const agentName = useAgentName();
  const copy = useCopyBranch();
  const branch = s.changes?.branch;
  const git = !!branch || !!s.changes?.repo_count || !!s.changes?.files;
  return (
    <aside aria-label="Details" className="h-fit max-h-full divide-y divide-line rounded-card bg-raised shadow-hairline *:p-1.5" data-testid="details">
      <div data-testid="where">
        <div className={rowCls}>
          <BrandMark id={s.harness} className="size-4 shrink-0 text-ink-soft" fallback={<AgentIcon />} />
          <span className="truncate">{agentName(s.harness)}</span>
        </div>
        {s.environment && <Link to={environmentLink(s.environment)} className={rowCls} {...tip("Environment settings")}><BoxIcon /><span className="truncate">{s.environment}</span></Link>}
        {s.repos?.map((r) => <div key={r} className={rowCls} title={r}><RepoIcon /><span className="truncate">{r}</span></div>)}
      </div>
      {git && (
        <div>
          {branch && (
            <button type="button" className={rowCls} {...tip("Copy the branch name")} onClick={() => copy(branch)}>
              <BranchIcon /><span className="truncate">{branch}</span>
            </button>
          )}
          {resting && <GitActions s={s} inline />}
          <Link to={`/sessions/${s.id}/changes`} className={rowCls} aria-label="Show the changes" {...tip("Open Changes", "changes")}>
            <DiffIcon /><span className="flex-1">Changes</span>
            {s.changes?.files ? <Totals c={s.changes} /> : <span className="text-caption text-ink-soft">None</span>}
          </Link>
        </div>
      )}
    </aside>
  );
}
