import type { RepoChanges } from "./api";

// What is left to do with a session's work, and how to ask the agent for it.

export type GitAction = "pr" | "push" | "commit";

export const hasOpenPR = (r: RepoChanges) => r.pr?.state === "open" || r.pr?.state === "draft";

// Until the sandbox fetches the base branch, merged commits still count as ahead.
const merged = (r: RepoChanges) => r.pr?.state === "merged" && !!r.head && r.pr.head === r.head && r.uncommitted === 0;

const possible: Record<GitAction, (r: RepoChanges) => boolean> = {
  pr: (r) => !!r.github && !!r.base && !hasOpenPR(r) && !merged(r) && (r.uncommitted > 0 || r.ahead > 0),
  push: (r) => !!r.remote && (r.uncommitted > 0 || r.unpushed > 0),
  commit: (r) => r.uncommitted > 0,
};
const order: GitAction[] = ["pr", "push", "commit"];

// The furthest step first.
export const gitActions = (repos: RepoChanges[]) => order.filter((a) => repos.some(possible[a]));

export function gitLabel(a: GitAction, repos: RepoChanges[]) {
  if (a === "commit") return "Commit";
  const then = a === "pr" ? "create PR" : "push";
  return repos.some(possible.commit) ? `Commit & ${then}` : then[0].toUpperCase() + then.slice(1);
}

// Each repository goes as far as it can: one may have a pull request already,
// another no remote.
export function gitRequest(a: GitAction, repos: RepoChanges[]) {
  const steps = repos.flatMap((r) => {
    const step = order.slice(order.indexOf(a)).find((x) => possible[x](r));
    if (!step) return [];
    const then = step === "pr" ? `push and open a pull request into ${r.base}` : step === "push" ? (hasOpenPR(r) ? `push to its open pull request #${r.pr!.number}` : "push") : "";
    return [{ step, line: `- ${r.path}: ${[r.uncommitted > 0 && "commit all changes", then].filter(Boolean).join(", ")}` }];
  });
  const any = (s: GitAction) => steps.some((x) => x.step === s);
  return [
    `${gitLabel(a, repos).replace("&", "and").replace("PR", "pull request")}:`,
    ...steps.map((s) => s.line),
    "",
    [
      "Follow the repository's conventions for messages.",
      "Never commit or push to the base branch: create a branch first if you are on it. Never force-push.",
      any("pr") && "Open the pull request with gh, or with the GitHub API and $GH_TOKEN if gh is not there. Never print the token. Reply with the link.",
      !any("pr") && !any("push") && "Do not push.",
    ].filter(Boolean).join(" "),
  ].join("\n");
}
