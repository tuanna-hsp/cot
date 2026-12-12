// Parses `git diff` output into files and lines.

export type DiffLine = { t: "add" | "del" | "ctx" | "hunk" | "note"; text: string; old?: number; new?: number };
export type DiffFile = { path: string; from?: string; status: "added" | "deleted" | "renamed" | "modified"; binary: boolean; adds: number; dels: number; lines: DiffLine[] };

// Git quotes unusual names like C strings, with octal bytes.
function unquote(s: string): string {
  s = s.replace(/\t$/, ""); // after names with spaces
  if (!s.startsWith('"')) return s;
  const esc: Record<string, number> = { n: 10, t: 9, r: 13, a: 7, b: 8, f: 12, v: 11, '"': 34, "\\": 92 };
  const bytes: number[] = [];
  const body = s.slice(1, -1);
  for (let i = 0; i < body.length; i++) {
    if (body[i] !== "\\") bytes.push(...new TextEncoder().encode(body[i]));
    else if (/[0-7]/.test(body[i + 1])) { bytes.push(parseInt(body.slice(i + 1, i + 4), 8)); i += 3; }
    else bytes.push(esc[body[++i]] ?? 63);
  }
  return new TextDecoder().decode(new Uint8Array(bytes));
}
const strip = (s: string) => unquote(s).replace(/^[ab]\//, "");

export function parsePatch(patch: string): DiffFile[] {
  const files: DiffFile[] = [];
  let f: DiffFile | null = null;
  let o = 0, n = 0, oldLeft = 0, newLeft = 0; // lines left in the hunk
  const lines = patch.split("\n");
  if (lines[lines.length - 1] === "") lines.pop();
  for (const l of lines) {
    if (f && (oldLeft > 0 || newLeft > 0)) {
      const text = l.slice(1);
      if (l[0] === "+") { f.lines.push({ t: "add", text, new: n++ }); f.adds++; newLeft--; continue; }
      if (l[0] === "-") { f.lines.push({ t: "del", text, old: o++ }); f.dels++; oldLeft--; continue; }
      if (l[0] === " " || l === "") { f.lines.push({ t: "ctx", text, old: o++, new: n++ }); oldLeft--; newLeft--; continue; }
    }
    if (l.startsWith("diff --git ")) {
      // Names without changes (modes, binaries) only appear here: a/X b/X.
      const rest = l.slice(11);
      const half = rest.slice((rest.length + 1) / 2);
      f = { path: strip(half), status: "modified", binary: false, adds: 0, dels: 0, lines: [] };
      files.push(f);
      oldLeft = newLeft = 0;
      continue;
    }
    if (!f) continue;
    const hunk = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)/.exec(l);
    if (hunk) {
      o = +hunk[1]; n = +hunk[3];
      oldLeft = hunk[2] === undefined ? 1 : +hunk[2];
      newLeft = hunk[4] === undefined ? 1 : +hunk[4];
      if (f.lines.length || o > 1 || n > 1) f.lines.push({ t: "hunk", text: hunk[5].trim() });
    } else if (l.startsWith("\\")) f.lines.push({ t: "note", text: l.slice(2) });
    else if (l.startsWith("new file")) f.status = "added";
    else if (l.startsWith("deleted file")) f.status = "deleted";
    else if (l.startsWith("rename from ")) { f.status = "renamed"; f.from = unquote(l.slice(12)); }
    else if (l.startsWith("rename to ")) f.path = unquote(l.slice(10));
    else if (l.startsWith("+++ ") && l !== "+++ /dev/null") f.path = strip(l.slice(4));
    else if (l.startsWith("--- ") && l !== "--- /dev/null" && f.status !== "renamed") f.path = strip(l.slice(4));
    else if (l.startsWith("Binary files ")) f.binary = true;
  }
  return files;
}
