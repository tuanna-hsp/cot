import type { DiffLine } from "./patch";

// Review comments on a diff, kept here until they are sent to the agent.
export type Comment = {
  id: string;
  repo: string; // path in the session
  file: string;
  kind: DiffLine["t"];
  line: number; // in the new file, or in the old one for a removed line
  code: string;
  text: string;
};

export const lineOf = (l: DiffLine) => (l.t === "del" ? l.old : l.new) ?? 0;
export const isOn = (c: Comment, l: DiffLine) => c.kind === l.t && c.line === lineOf(l) && c.code === l.text;

export function commentsMessage(cs: Comment[]) {
  const one = (c: Comment) => {
    const sign = c.kind === "add" ? "+" : c.kind === "del" ? "-" : " ";
    const where = c.kind === "del" ? `${c.repo}/${c.file}, removed line ${c.line}` : `${c.repo}/${c.file}:${c.line}`;
    // A longer fence than any in the line itself.
    const fence = "`".repeat(Math.max(3, ...[...c.code.matchAll(/`+/g)].map((m) => m[0].length + 1)));
    return `${where}\n${fence}diff\n${sign}${c.code}\n${fence}\n${c.text}`;
  };
  return `Please address ${cs.length === 1 ? "this review comment" : `these ${cs.length} review comments`} on the changes:\n\n${cs.map(one).join("\n\n")}`;
}
