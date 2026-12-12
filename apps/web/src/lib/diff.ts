import { diffLines } from "diff";

export type Line = { t: "add" | "del" | "same"; text: string } | { t: "gap"; hidden: number };

const CONTEXT = 3; // unchanged lines shown around a change

// The lines of a change. Long unchanged parts become a gap, so that the change
// itself is in view.
export function changedLines(before: string, after: string, full = false): Line[] {
  const parts = diffLines(before, after);
  return parts.flatMap((p, i): Line[] => {
    if (!p.value) return [];
    const lines = p.value.replace(/\n$/, "").split("\n").map((text) => ({ t: p.added ? "add" : p.removed ? "del" : "same", text }) as Line);
    if (full || p.added || p.removed) return lines;
    const head = i > 0 ? CONTEXT : 0;
    const tail = i < parts.length - 1 ? CONTEXT : 0;
    const hidden = lines.length - head - tail;
    if (hidden < 2) return lines;
    return [...lines.slice(0, head), { t: "gap", hidden }, ...lines.slice(lines.length - tail)];
  });
}

export function diffTotals(before: string, after: string) {
  const n = { additions: 0, deletions: 0 };
  for (const p of diffLines(before, after)) {
    if (p.added) n.additions += p.count ?? 0;
    if (p.removed) n.deletions += p.count ?? 0;
  }
  return n;
}
