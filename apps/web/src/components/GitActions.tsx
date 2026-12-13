import { useMutation, useQueryClient } from "@tanstack/react-query";
import { post, type Session } from "../lib/api";
import { gitActions, gitLabel, gitRequest, hasOpenPR, type GitAction } from "../lib/git";
import { PRBadge } from "./Changes";
import { Chevron, cx, floatCls, menuItemCls, Popover, useToast } from "./ui";
import { tip, useCommands } from "../lib/keys";

// Above the message box when there is work: asks the agent to commit, push or
// open a pull request.
export function GitActions({ s }: { s: Session }) {
  const toast = useToast();
  const qc = useQueryClient();
  const repos = s.changes?.git ?? [];
  const ask = useMutation({
    mutationFn: (a: GitAction) => post(`/sessions/${s.id}/prompt`, { text: gitRequest(a, repos) }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["session", s.id] }),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const [first, ...others] = gitActions(repos);
  const prs = repos.filter(hasOpenPR);
  useCommands([first, ...others].filter(Boolean).map((a) => ({ id: `git-${a}`, label: gitLabel(a, repos), group: "Git", run: () => ask.mutate(a) })));
  if (!first && !prs.length) return null;
  const part = "inline-flex h-8 items-center text-label font-normal transition-colors duration-150 enabled:hover:bg-fill disabled:opacity-60";
  return (
    <div className={cx("col-start-1 row-start-1 flex flex-wrap-reverse items-center gap-2 whitespace-nowrap *:pointer-events-auto", prs.length < 2 && "@min-[36rem]:flex-nowrap")} data-testid="git-actions">
      {first && (
        <div className={cx(floatCls, "flex rounded-pill!")}>
          <button type="button" {...tip("Asks the agent to do it")} disabled={ask.isPending} onClick={() => ask.mutate(first)}
            className={cx(part, "rounded-l-pill pl-3.5", others.length ? "pr-2" : "rounded-r-pill pr-3.5")}>{gitLabel(first, repos)}</button>
          {others.length > 0 && (
            <Popover label="More Git actions" disabled={ask.isPending} panelClass="bottom-full left-0 mb-1.5 w-44 p-1.5" buttonClass={cx(part, "rounded-r-pill pr-3 pl-1.5 text-ink-soft")} button={<Chevron open />}>
              {(close) => others.map((a) => <button key={a} type="button" className={menuItemCls} onClick={() => { close(); ask.mutate(a); }}>{gitLabel(a, repos)}</button>)}
            </Popover>
          )}
        </div>
      )}
      {prs.map((r) => <div key={r.path} className={cx(floatCls, "flex h-8 items-center rounded-pill! pr-3 pl-1.5 *:flex-nowrap")}><PRBadge pr={r.pr!} /></div>)}
    </div>
  );
}
