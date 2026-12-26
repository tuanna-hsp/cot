import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { get, imageURL, post, sandboxImageURL, streamSession, type Command, type Environment, type Session, type SessionEvent, type Usage } from "../lib/api";
import { changedLines, diffTotals } from "../lib/diff";
import { Badge, Button, Caution, Chevron, CopyButton, cx, Empty, ErrorText, floatCls, Spinner, useToast } from "./ui";
import { PanelBar } from "./SidePanel";
import { Totals } from "./Changes";
import { GitActions } from "./GitActions";
import { Composer } from "./Composer";
import { AgentPicker, ContextMeter, OptionSelects, useAgentName } from "./Options";
import { PlanMeter } from "./PlanLimits";
import { ariaKeys, keyCaps, mac, shortcuts, useCommands, useShortcut } from "../lib/keys";

// ---------------------------------------------------------------------------
// Event projection

type ToolContent = { type: string; text?: string; path?: string; old_text?: string | null; new_text?: string };
type Tool = {
  tool_call_id: string;
  title?: string;
  kind?: string;
  status?: string;
  content?: ToolContent[];
  raw_input?: unknown;
};
type PermOption = { option_id: string; name: string; kind: string };
// A change to the session's environment that the agent asks for through Cot's own tool.
type EnvChange = { environment: string; setup_script?: string; startup_script?: string; egress_mode?: "open" | "allowlist"; egress_allow?: string[]; reason?: string };
type PlanEntry = { content: string; status: string; priority?: string };

type Item =
  | { t: "user"; key: string; text: string; images?: string[] }
  | { t: "agent"; key: string; text: string }
  | { t: "thought"; key: string; text: string }
  | { t: "plan"; key: string; entries: PlanEntry[] }
  | { t: "tool"; key: string; tool: Tool }
  | { t: "permission"; key: string; requestId: string; tool: Tool; options: PermOption[]; env?: EnvChange; resolved?: { option_id?: string; outcome: string } }
  | { t: "notice"; key: string; text: string; level?: string }
  | { t: "turn"; key: string; stop?: string; error?: string }
  | { t: "switched"; key: string; from: string; to: string; reason?: string; limit?: string; resent?: boolean };

type State = {
  items: Item[];
  live: { agent: string; thought: string };
  lastId: number;
  status?: string;
  setupOutput?: string; // the last lines of a running setup or startup script; not stored
  planKey?: string;
  usage?: Usage;
  commands: Command[];
  perms: Map<string, number[]>; // where in items the permission cards of each tool call are
};

const initial: State = { commands: [], items: [], perms: new Map(), live: { agent: "", thought: "" }, lastId: 0 };

function mergeTool(a: Tool, b: Tool): Tool {
  return {
    ...a,
    title: b.title || a.title,
    kind: b.kind || a.kind,
    status: b.status || a.status,
    content: b.content?.length ? b.content : a.content,
    raw_input: b.raw_input ?? a.raw_input,
  };
}

// Copies the items once per batch, not once per event: a long session replays
// thousands of them.
function reduceAll(s: State, events: SessionEvent[]): State {
  let next: State = { ...s, items: s.items.slice(), perms: new Map(s.perms) };
  for (const e of events) next = reduce(next, e);
  return next;
}

function lastIndex(items: Item[], ok: (it: Item) => boolean) {
  for (let i = items.length - 1; i >= 0; i--) if (ok(items[i])) return i;
  return -1;
}

// The sessions viewed lately, so that switching back shows them at once and
// only asks for newer events.
const viewed = new Map<string, State>();
const VIEWED = 10;

function remember(id: string, s: State) {
  viewed.delete(id);
  viewed.set(id, s);
  if (viewed.size > VIEWED) viewed.delete(viewed.keys().next().value!);
}

function recall(id: string): State {
  const s = viewed.get(id);
  // Status and streamed text are not stored, so they may be out of date.
  return s ? { ...s, status: undefined, setupOutput: undefined, live: { agent: "", thought: "" } } : initial;
}

// Changes s.items and s.perms in place: reduceAll owns those copies.
function reduce(s: State, e: SessionEvent): State {
  if (e.id && e.id <= s.lastId) return s;
  const p = e.payload ?? {};
  const key = e.id ? `e${e.id}` : `x${Math.random()}`;
  const next: State = { ...s, lastId: Math.max(s.lastId, e.id || 0) };
  const items = s.items;
  const push = (it: Item) => items.push(it);
  switch (e.kind) {
    case "session.status":
      next.status = p.status;
      return next;
    case "session.setup_output":
      next.setupOutput = p.text;
      return next;
    case "session.usage":
      next.usage = { used: p.used, size: p.size };
      return next;
    case "session.commands":
      next.commands = p.commands ?? [];
      return next;
    case "agent.delta":
      next.live = { ...s.live, agent: s.live.agent + (p.text ?? "") };
      return next;
    case "thought.delta":
      next.live = { ...s.live, thought: s.live.thought + (p.text ?? "") };
      return next;
    case "user.message":
      push({ t: "user", key, text: p.text, images: p.images });
      next.planKey = undefined;
      return next;
    case "agent.message":
      push({ t: "agent", key, text: p.text });
      next.live = { ...s.live, agent: "" };
      return next;
    case "agent.thought":
      push({ t: "thought", key, text: p.text });
      next.live = { ...s.live, thought: "" };
      return next;
    case "agent.plan": {
      const entries = (p.entries ?? []) as PlanEntry[];
      if (s.planKey) {
        const i = lastIndex(items, (it) => it.key === s.planKey);
        if (i >= 0) items[i] = { ...items[i], entries } as Item;
      } else {
        push({ t: "plan", key, entries });
        next.planKey = key;
      }
      return next;
    }
    case "tool.start":
    case "tool.update": {
      const tool = p as Tool;
      // Updates are for recent calls: look from the end.
      const idx = lastIndex(items, (it) => it.t === "tool" && it.tool.tool_call_id === tool.tool_call_id);
      if (idx >= 0) {
        const it = items[idx] as Extract<Item, { t: "tool" }>;
        items[idx] = { ...it, tool: mergeTool(it.tool, tool) };
      } else {
        push({ t: "tool", key, tool });
      }
      // Keep permission cards in sync with their tool call.
      for (const i of s.perms.get(tool.tool_call_id) ?? []) {
        const it = items[i] as Permission;
        items[i] = { ...it, tool: mergeTool(it.tool, tool) };
      }
      return next;
    }
    case "permission.requested": {
      const call = (p.tool as Tool | undefined)?.tool_call_id ?? "";
      s.perms.set(call, [...(s.perms.get(call) ?? []), items.length]);
      push({ t: "permission", key, requestId: p.request_id, tool: p.tool ?? {}, options: p.options ?? [], env: p.environment });
      return next;
    }
    case "permission.resolved":
      for (const at of s.perms.values()) {
        for (const i of at) {
          const it = items[i] as Permission;
          if (it.requestId === p.request_id) items[i] = { ...it, resolved: { option_id: p.option_id, outcome: p.outcome } };
        }
      }
      return next;
    case "session.agent":
      next.live = { agent: "", thought: "" };
      next.usage = undefined; // the new agent has its own context
      push({ t: "switched", key, from: p.from, to: p.to, reason: p.reason, limit: p.limit, resent: p.resent });
      return next;
    case "system.notice":
      push({ t: "notice", key, text: p.text, level: p.level });
      return next;
    case "turn.completed":
    case "turn.failed":
      next.live = { agent: "", thought: "" };
      next.planKey = undefined;
      if (e.kind === "turn.failed" || (p.stop_reason && p.stop_reason !== "end_turn")) {
        push({ t: "turn", key, stop: p.stop_reason, error: p.error });
      }
      return next;
    case "session.ended":
      next.live = { agent: "", thought: "" };
      if (p.error || p.stderr) push({ t: "notice", key, text: [p.error, p.stderr].filter(Boolean).join("\n"), level: "error" });
      return next;
  }
  return next;
}

// ---------------------------------------------------------------------------
// Rendering

const kindIcons: Record<string, ReactNode> = {
  read: <><path d="M1.5 8S4 3.5 8 3.5 14.5 8 14.5 8 12 12.5 8 12.5 1.5 8 1.5 8z" /><circle cx="8" cy="8" r="2" /></>,
  search: <><circle cx="7" cy="7" r="4.5" /><path d="M10.5 10.5 14 14" /></>,
  execute: <><rect x="2" y="3" width="12" height="10" rx="2" /><path d="M5 6.5 7 8 5 9.5M8.5 10H11" /></>,
  fetch: <><circle cx="8" cy="8" r="6" /><path d="M2 8h12M8 2c4 4 4 8 0 12M8 2c-4 4-4 8 0 12" /></>,
  edit: <path d="M11 2.8a1.4 1.4 0 0 1 2 2L5.5 12.5l-3 .8.8-3z" />,
  other: <path d="M10 2.5a3.5 3.5 0 0 0-3.300 4.700L2.5 11.4l2.100 2.100 4.2-4.2A3.5 3.5 0 0 0 13.300 5l-2 2-1.900-.4L9 4.700l2-2a3.5 3.5 0 0 0-1-.2z" />,
};

// What kind of step it is. Its color follows the status, which the row also
// says in words.
function StepIcon({ kind, status }: { kind?: string; status?: string }) {
  return (
    <svg viewBox="0 0 16 16" className={cx("size-3.5 shrink-0", status === "failed" ? "text-danger-text" : status === "in_progress" && "animate-live text-live")}
      fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
      {kindIcons[kind ?? "other"] ?? kindIcons.other}
    </svg>
  );
}

const statusWord: Record<string, string> = { pending: "Waiting", in_progress: "Running", failed: "Failed" };

function Diff({ c }: { c: ToolContent }) {
  const [full, setFull] = useState(false);
  const lines = useMemo(() => changedLines(c.old_text ?? "", c.new_text ?? "", full), [c.old_text, c.new_text, full]);
  return (
    <div>
      <div className="mb-1 truncate font-mono text-code-small text-machine-ink-soft" title={c.path}>{c.path}{c.old_text == null && " (new file)"}</div>
      <pre className="max-h-96 overflow-auto text-code-small">
        <div className="w-max min-w-full">
          {lines.map((l, i) => l.t === "gap" ? (
            <button key={i} type="button" className="block w-full bg-machine-raised px-1.5 text-left text-machine-ink-soft hover:text-machine-ink" onClick={() => setFull(true)}>
              ⋯ {l.hidden} unchanged lines
            </button>
          ) : (
            <div key={i} className={cx("px-1.5", l.t === "add" ? "bg-diff-add-tint text-diff-add" : l.t === "del" ? "bg-diff-del-tint text-diff-del" : "text-machine-ink-soft")}>
              {l.t === "add" ? "+ " : l.t === "del" ? "- " : "  "}
              {l.text}
            </div>
          ))}
        </div>
      </pre>
    </div>
  );
}

// The command a tool runs, if that is what it does.
function commandOf(input: unknown) {
  const c = (input as { command?: unknown } | null | undefined)?.command;
  return Array.isArray(c) ? c.join(" ") : typeof c === "string" ? c : undefined;
}

function Command({ text }: { text: string }) {
  return <pre className="overflow-auto text-code-small whitespace-pre-wrap"><span className="text-machine-ink-soft select-none">$ </span>{text}</pre>;
}

// What a tool was asked to do: a command, an edit or else its fields.
function ToolInput({ input }: { input: unknown }) {
  if (typeof input !== "object" || !input) return <pre className="overflow-auto text-code-small whitespace-pre-wrap">{String(input)}</pre>;
  const v = input as Record<string, unknown>;
  const text = (k: string) => (typeof v[k] === "string" ? (v[k] as string) : undefined);
  const path = text("file_path") ?? text("path");
  const command = commandOf(v);
  if (command !== undefined) {
    return (
      <>
        {text("description") && <p className="text-caption text-machine-ink-soft">{text("description")}</p>}
        <Command text={command} />
      </>
    );
  }
  if (path && text("new_string") !== undefined) return <Diff c={{ type: "diff", path, old_text: text("old_string") ?? "", new_text: text("new_string") }} />;
  if (path && text("content") !== undefined) return <Diff c={{ type: "diff", path, new_text: text("content") }} />;
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 font-mono text-code-small">
      {Object.entries(v).map(([k, x]) => (
        <div key={k} className="contents">
          <dt className="text-machine-ink-soft">{k}</dt>
          <dd className="whitespace-pre-wrap [overflow-wrap:anywhere]">{typeof x === "string" ? x : JSON.stringify(x, null, 2)}</dd>
        </div>
      ))}
    </dl>
  );
}

function ToolBody({ tool }: { tool: Tool }) {
  return (
    <div className="space-y-3">
      {tool.content?.map((c, i) =>
        c.type === "diff" ? (
          <Diff key={i} c={c} />
        ) : c.type === "text" ? (
          <pre key={i} className="max-h-72 overflow-auto text-code-small whitespace-pre-wrap">{c.text}</pre>
        ) : null,
      )}
      {!tool.content?.length && tool.raw_input != null && (
        <ToolInput input={tool.raw_input} />
      )}
    </div>
  );
}

function DiffTotals({ diffs }: { diffs: ToolContent[] }) {
  const c = useMemo(() => diffs.map((d) => diffTotals(d.old_text ?? "", d.new_text ?? ""))
    .reduce((a, b) => ({ additions: a.additions + b.additions, deletions: a.deletions + b.deletions }), { additions: 0, deletions: 0 }), [diffs]);
  return <Totals c={c} />;
}

const stepCls =
  "-mx-2 flex w-[calc(100%+1rem)] items-center gap-2.5 rounded-code px-2 py-1 text-left text-ink-soft transition-colors duration-150 enabled:hover:bg-fill enabled:hover:text-ink disabled:cursor-default";

// Some agents title a step only by its kind ("read"): name the file too.
function toolTitle(t: Tool) {
  const title = t.title || t.kind || "Tool call";
  const v = (typeof t.raw_input === "object" && t.raw_input ? t.raw_input : {}) as Record<string, unknown>;
  const path = [v.file_path, v.filePath, v.path].find((x): x is string => typeof x === "string" && x !== "");
  const bare = /^[a-z_]+$/i.test(title);
  const word = bare ? title.charAt(0).toUpperCase() + title.slice(1).replace(/_/g, " ") : title;
  return bare && path ? `${word} ${path}` : word;
}

// A quiet line while closed; its output is a machine panel.
function ToolCard({ tool }: { tool: Tool }) {
  const diffs = useMemo(() => tool.content?.filter((c) => c.type === "diff") ?? [], [tool.content]);
  const empty = !tool.content?.length && tool.raw_input == null;
  const [open, setOpen] = useState<boolean | null>(null);
  const isOpen = !empty && (open ?? (diffs.length > 0 || tool.status === "failed"));
  return (
    <div data-testid="tool-call">
      <button
        className={stepCls}
        aria-expanded={isOpen} disabled={empty} onClick={() => setOpen(!isOpen)}
      >
        <StepIcon kind={diffs.length ? "edit" : tool.kind} status={tool.status} />
        <span className="min-w-0 truncate">{toolTitle(tool)}</span>
        {!empty && <Chevron open={isOpen} />}
        <span className="ml-auto shrink-0 pl-2 text-caption">
          {tool.status && statusWord[tool.status]} {diffs.length > 0 && <DiffTotals diffs={diffs} />}
        </span>
      </button>
      {isOpen && <div className="on-machine mt-1.5 rounded-tile bg-machine px-3 py-2.5 text-machine-ink shadow-machine"><ToolBody tool={tool} /></div>}
    </div>
  );
}

// Steps that only look around. A finished run of them folds into one line, so
// that answers, edits and problems stand out.
const routine: Record<string, (n: number) => string> = {
  read: (n) => `read ${n} file${n > 1 ? "s" : ""}`,
  search: (n) => `searched ${n === 1 ? "once" : `${n} times`}`,
  execute: (n) => `ran ${n} command${n > 1 ? "s" : ""}`,
  fetch: (n) => `fetched ${n} page${n > 1 ? "s" : ""}`,
  other: (n) => `${n} other step${n > 1 ? "s" : ""}`,
};
const routineKind = (t: Tool) => (!t.kind || t.kind === "think" ? "other" : t.kind);
const isRoutine = (it: Item): it is ToolItem => it.t === "tool" && it.tool.status === "completed" && routineKind(it.tool) in routine && !it.tool.content?.some((c) => c.type === "diff");
// Shown as nothing, or not worth breaking up a run of steps.
const isFiller = (it: Item) => it.t === "thought" || (it.t === "notice" && it.level === "info") || (it.t === "permission" && !!it.resolved && !rejected(it));
const FOLD = 3;

type ToolItem = Extract<Item, { t: "tool" }>;
type Row = { at: number; item: Item } | { at: number; steps: Item[] };

function toRows(items: Item[]): Row[] {
  const rows: Row[] = [];
  for (let i = 0; i < items.length; i++) {
    let end = i;
    let n = 0;
    for (let j = i; isRoutine(items[i]) && j < items.length && (isRoutine(items[j]) || isFiller(items[j])); j++) {
      if (isRoutine(items[j])) { n++; end = j; }
    }
    const last = rows[rows.length - 1];
    if (n >= FOLD) rows.push({ at: i, steps: items.slice(i, end + 1) });
    // One thought after another reads as one.
    else if (items[i].t === "thought" && last && "item" in last && last.item.t === "thought")
      last.item = { ...last.item, text: `${last.item.text}\n\n${(items[i] as Extract<Item, { t: "thought" }>).text}` };
    else rows.push({ at: i, item: items[i] });
    if (n >= FOLD) i = end;
  }
  return rows;
}

function Steps({ items }: { items: Item[] }) {
  const [open, setOpen] = useState(false);
  const counts = new Map<string, number>();
  for (const it of items) if (it.t === "tool") counts.set(routineKind(it.tool), (counts.get(routineKind(it.tool)) ?? 0) + 1);
  const text = [...counts].map(([k, n]) => routine[k](n)).join(", ");
  return (
    <div data-testid="steps">
      <button className={stepCls} aria-expanded={open} onClick={() => setOpen(!open)}>
        <StepIcon kind={[...counts.keys()][0]} />
        <span className="min-w-0 truncate">{text.charAt(0).toUpperCase() + text.slice(1)}</span>
        <Chevron open={open} />
      </button>
      {open && (
        <div className="mt-1 ml-0.75 flex flex-col gap-1 border-l border-line pl-4">
          {/* Thoughts between looking-around steps only interrupt them. */}
          {items.map((it) => it.t === "tool" ? <ToolCard key={it.key} tool={it.tool} /> : null)}
        </div>
      )}
    </div>
  );
}

type Permission = Extract<Item, { t: "permission" }>;

const network = (mode: string, allow: string[]) => (mode === "allowlist" ? ["Only these hosts:", ...allow].join("\n") : "Any host");

// What a change to the environment does, against the environment as it is now.
function EnvChangeBody({ change }: { change: EnvChange }) {
  const cur = useQuery({ queryKey: ["environment", change.environment], queryFn: () => get<Environment>(`/environments/${encodeURIComponent(change.environment)}`) });
  if (cur.isPending) return <p className="flex items-center gap-2 text-machine-ink-soft"><Spinner className="size-3.5" /> Reading the environment…</p>;
  if (cur.isError) return <p className="text-machine-ink-soft">Could not read the environment {change.environment}: {(cur.error as Error).message}</p>;
  const t = cur.data;
  const net = change.egress_mode !== undefined || change.egress_allow !== undefined;
  return (
    <>
      {change.setup_script !== undefined && <Diff c={{ type: "diff", path: "Setup script", old_text: t.setup_script, new_text: change.setup_script }} />}
      {change.startup_script !== undefined && <Diff c={{ type: "diff", path: "Startup script", old_text: t.startup_script, new_text: change.startup_script }} />}
      {net && (
        <Diff c={{ type: "diff", path: "Network access", old_text: network(t.egress_mode, t.egress_allow),
          new_text: network(change.egress_mode ?? t.egress_mode, change.egress_allow ?? t.egress_allow) }} />
      )}
    </>
  );
}

const chosen = (it: Permission) => it.options.find((o) => o.option_id === it.resolved?.option_id);
const rejected = (it: Permission) => !!chosen(it)?.kind.startsWith("reject");

// Only a refusal is worth a line: the step itself shows what was allowed.
function Answered({ item }: { item: Permission }) {
  if (!rejected(item)) return null;
  return <p className="text-caption text-ink-soft" data-testid="rejected">You rejected: {item.tool.title || "Tool call"}</p>;
}

// Deny first, the plain "allow" last.
const rank = (o: PermOption) => (o.kind.startsWith("reject") ? 0 : o.kind === "allow_once" ? 2 : 1);
const shortName: Record<string, string> = { reject_once: "Deny", reject_always: "Always deny", allow_always: "Always allow", allow_once: "Allow" };

const keyCls = "font-normal opacity-60";

// The plan an agent asks to carry out, such as Claude Code's when it leaves plan mode.
const planOf = (t: Tool) => {
  const p = (t.raw_input as { plan?: unknown } | undefined)?.plan;
  return typeof p === "string" && p.trim() ? p : undefined;
};

// The newest plan of the session, for the side panel.
export type PlanDoc = { text: string; requestId: string; pending: boolean };

// The request the agent waits for, above the composer. A plan shown in the
// side panel leaves only its title here.
function Approval({ item, onAnswer, busy, planShown, onShowPlan }: {
  item: Permission; onAnswer: (opt: string) => void; busy: boolean; planShown?: boolean; onShowPlan?: () => void;
}) {
  const raw = item.tool.raw_input as { plan?: unknown; description?: unknown } | undefined;
  const plan = planOf(item.tool);
  const planTitle = plan?.match(/^#{1,3}\s+(.+)$/m)?.[1];
  const command = commandOf(raw);
  const diffs = item.tool.content?.filter((c) => c.type === "diff") ?? [];
  const hasBody = !!item.tool.content?.length || raw != null;
  const options = [...item.options].sort((a, b) => rank(a) - rank(b));
  // Agents write long names. Ours are short, unless they would hide what the
  // options of this request mean.
  const short = !plan && new Set(options.map((o) => o.kind)).size === options.length && options.every((o) => shortName[o.kind]);
  const lasting = short ? options.filter((o) => o.kind.endsWith("_always") && o.name.toLowerCase() !== shortName[o.kind].toLowerCase()) : [];
  const allow = short ? options.find((o) => o.kind === "allow_once")?.option_id : undefined;
  const deny = short ? options.find((o) => o.kind === "reject_once")?.option_id : undefined;

  // Ctrl or Command with Enter or Backspace answers. Not while a message is
  // being written, where the same keys edit, nor right when the request shows up.
  // Not right when it shows up, when the keys may have been meant for something else.
  const since = useMemo(() => performance.now(), [item.requestId]); // eslint-disable-line react-hooks/exhaustive-deps
  const by = (id?: string) => (e: KeyboardEvent) => {
    const t = e.target as HTMLElement;
    const field = t.matches("input, select, textarea, [contenteditable]");
    const idle = !field || (t.getAttribute("aria-label") === "Message" && !(t as HTMLTextAreaElement).value);
    if (!id || !idle || performance.now() - since < 400) return false;
    onAnswer(id);
  };
  useShortcut("allow", by(allow), !busy && !!allow);
  useShortcut("deny", by(deny), !busy && !!deny);

  return (
    <div role="group" aria-label="Approval needed" className="rounded-card bg-raised p-3 shadow-composer" data-testid="permission">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
        <Badge status="waiting_permission">Needs approval</Badge>
        {command !== undefined ? <span className="min-w-0">{typeof raw?.description === "string" && raw.description ? raw.description : "Run this command"}</span>
          : plan ? <span>Review the plan</span>
          : item.env ? <span className="min-w-0">Change the environment <span className="font-mono text-code">{item.env.environment}</span></span>
          : <span className="min-w-0 font-mono text-code [overflow-wrap:anywhere]">{item.tool.title || "Tool call"}</span>}
        {plan && !planShown && onShowPlan && (
          <Button size="sm" variant="ghost" className="ml-auto" onClick={onShowPlan}>Open in panel</Button>
        )}
      </div>
      {item.env ? (
        <>
          {item.env.reason && <p className="mt-2 px-1 [overflow-wrap:anywhere]">{item.env.reason}</p>}
          <div className="on-machine mt-2.5 max-h-96 space-y-3 overflow-y-auto rounded-code bg-machine px-3 py-2.5 text-machine-ink shadow-machine">
            <EnvChangeBody change={item.env} />
          </div>
          <p className="mt-2 text-caption text-ink-soft">Applies to every session of this environment. A new setup script is built when the next session starts.</p>
        </>
      ) : plan && planShown ? planTitle && <p className="mt-2 px-1 text-lead">{planTitle}</p>
        : plan ? <div className="markdown mt-2.5 max-h-80 overflow-y-auto px-1"><Markdown remarkPlugins={[remarkGfm]} components={markdownParts}>{plan}</Markdown></div>
        : hasBody && (
          <div className="on-machine mt-2.5 max-h-60 space-y-3 overflow-y-auto rounded-code bg-machine px-3 py-2.5 text-machine-ink shadow-machine">
            {command !== undefined ? <><Command text={command} />{diffs.map((c, i) => <Diff key={i} c={c} />)}</> : <ToolBody tool={item.tool} />}
          </div>
        )}
      {lasting.map((o) => <p key={o.option_id} className="mt-2 text-caption text-ink-soft [overflow-wrap:anywhere]">{shortName[o.kind]}: {o.name}</p>)}
      <div className="mt-3 flex flex-wrap justify-end gap-2">
        {options.map((o) => {
          const key = o.option_id === allow ? "allow" : o.option_id === deny ? "deny" : undefined;
          return (
            <Button key={o.option_id} size="sm" variant={o.kind === "allow_once" ? "primary" : "secondary"} disabled={busy} onClick={() => onAnswer(o.option_id)}
              className={short ? undefined : "h-auto! min-h-7 max-w-full py-1 text-left whitespace-normal!"}
              title={short ? o.name : undefined} aria-keyshortcuts={key && ariaKeys(key)}>
              {short && !item.env ? shortName[o.kind] : o.name}
              {key && <span aria-hidden className={keyCls}>{keyCaps(shortcuts[key].keys)[0].join(mac ? "" : " ")}</span>}
            </Button>
          );
        })}
      </div>
    </div>
  );
}

function Thought({ text, live }: { text: string; live?: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="text-ink-soft">
      <button className="flex items-center gap-1.5 rounded-code hover:text-ink" aria-expanded={open || !!live} onClick={() => setOpen(!open)}>
        {live ? "Thinking…" : "Thought"}
        <Chevron open={open || !!live} />
      </button>
      {(open || live) && <div className="mt-1.5 border-l-2 border-line pl-3 whitespace-pre-wrap">{text}</div>}
    </div>
  );
}

function Plan({ entries }: { entries: PlanEntry[] }) {
  return (
    <div className="rounded-tile bg-raised px-3 py-2.5 shadow-hairline" data-testid="plan">
      <div className="mb-1.5 text-label">Plan</div>
      <ul className="space-y-1">
        {entries.map((e, i) => (
          <li key={i} className={cx("flex items-baseline gap-2.5", e.status === "completed" && "text-ink-soft")}>
            <span className="w-3 shrink-0 text-center text-caption" title={e.status.replace("_", " ")}>
              {e.status === "completed" ? "✓" : <span className={cx("inline-block size-1.5 rounded-full align-middle", e.status === "in_progress" ? "animate-live bg-live" : "shadow-[inset_0_0_0_1px_var(--color-ink-soft)]")} />}
            </span>
            {e.content}
          </li>
        ))}
      </ul>
    </div>
  );
}

function CodeBlock({ children }: { children?: ReactNode }) {
  const pre = useRef<HTMLPreElement>(null);
  return (
    <div className="group/code on-machine relative">
      <pre ref={pre}>{children}</pre>
      <CopyButton label="Copy code" text={() => pre.current?.innerText ?? ""}
        className="absolute top-2 right-2 bg-machine-raised text-machine-ink opacity-0 group-hover/code:opacity-100 focus-visible:opacity-100" />
    </div>
  );
}

const markdownParts = {
  pre: ({ children }: { children?: ReactNode }) => <CodeBlock>{children}</CodeBlock>,
  // As wide as the text; a wider table scrolls by itself.
  table: ({ children }: { children?: ReactNode }) => <div className="overflow-x-auto"><table>{children}</table></div>,
};

// A path of a file in the sandbox, or null for a URL of a web site. Markdown
// percent-encodes some characters of a link.
function sandboxPath(src: string): string | null {
  if (!src || /^[a-z][a-z0-9+.-]*:/i.test(src) || src.startsWith("//")) return null;
  try {
    return decodeURIComponent(src);
  } catch {
    return src;
  }
}

// The agent shows an image by pointing to its file. The page reads the file
// when the message is shown, so it may be gone by then.
function SandboxImage({ session, src, alt }: { session: string; src?: string; alt?: string }) {
  const path = sandboxPath(src ?? "");
  const [failed, setFailed] = useState(false);
  if (path === null) {
    // The content security policy blocks images of other sites.
    return src ? <a href={src} target="_blank" rel="noreferrer">{alt || src}</a> : null;
  }
  if (failed) {
    return (
      <span className="my-1 block rounded-tile px-3 py-2 text-caption text-ink-soft shadow-hairline" data-testid="image-missing">
        Could not show <code>{path}</code>. The file may be gone, or it is not a PNG, JPEG, GIF or WebP image of up to 10 MB.
      </span>
    );
  }
  const url = sandboxImageURL(session, path);
  return (
    <a href={url} target="_blank" rel="noreferrer" className="my-1 block w-fit" title={path}>
      <img src={url} alt={alt || path} loading="lazy" onError={() => setFailed(true)}
        className="max-h-[28rem] max-w-full rounded-code bg-fill shadow-hairline" />
    </a>
  );
}

// The last text of a turn is the answer: it can be copied.
function AgentText({ session, text, streaming, answer }: { session: string; text: string; streaming?: boolean; answer?: boolean }) {
  const parts = useMemo(() => ({
    ...markdownParts,
    img: ({ src, alt }: { src?: string | Blob; alt?: string }) => <SandboxImage session={session} src={typeof src === "string" ? src : undefined} alt={alt} />,
  }), [session]);
  return (
    <div className="group/answer">
      <div className="markdown text-prose" data-testid={streaming ? "agent-streaming" : "agent-message"}>
        <Markdown remarkPlugins={[remarkGfm]} components={parts}>{text}</Markdown>
      </div>
      {answer && <CopyButton label="Copy answer" text={() => text} className="mt-1 -ml-2 text-ink-soft opacity-0 group-hover/answer:opacity-100 hover:bg-fill hover:text-ink focus-visible:opacity-100" />}
    </div>
  );
}

function UserText({ session, text, images, unsent }: { session: string; text: string; images?: string[]; unsent?: boolean }) {
  return (
    <div className={cx("max-w-[80%] self-end rounded-card bg-message px-3.5 py-2 text-prose whitespace-pre-wrap [overflow-wrap:anywhere]", unsent && "text-ink-soft")} data-testid={unsent ? undefined : "user-message"}>
      {images && (
        <div className={cx("flex flex-wrap gap-2", text ? "mt-1 mb-2" : "my-1")}>
          {images.map((i, n) => (
            <a key={i} href={imageURL(session, i)} target="_blank" rel="noreferrer">
              <img src={imageURL(session, i)} alt={`Attached image ${n + 1}`} className="max-h-48 max-w-full rounded-code" />
            </a>
          ))}
        </div>
      )}
      {text}
    </div>
  );
}

// ---------------------------------------------------------------------------

// A session without one of these takes the next message, paused or not.
const statusText: Record<string, string> = { running: "Working", waiting_permission: "Needs approval", starting: "Setting up" };

export function SessionBadge({ s }: { s: string }) {
  return statusText[s] && <Badge status={s} tone={s === "running" ? "busy" : undefined}>{statusText[s]}</Badge>;
}

// The newest plan, in full and with room to read it.
export function PlanPanel({ plan }: { plan?: PlanDoc }) {
  return (
    <div className="flex h-full flex-col" data-testid="plan-panel">
      <PanelBar title="Plan">
        {plan?.pending && <Badge status="waiting_permission">Needs approval</Badge>}
        {plan && <CopyButton label="Copy the plan" text={() => plan.text} className="text-ink-soft hover:bg-fill hover:text-ink" />}
      </PanelBar>
      <div className="min-h-0 flex-1 overflow-y-auto px-4 pt-2 pb-8">
        {plan ? (
          <div className="markdown text-prose"><Markdown remarkPlugins={[remarkGfm]} components={markdownParts}>{plan.text}</Markdown></div>
        ) : (
          <Empty title="No plan yet.">When the agent proposes a plan, it shows here.</Empty>
        )}
      </div>
    </div>
  );
}

export function Thread({ id, onPlan, planShown, onShowPlan, details }: {
  id: string;
  details?: boolean; // the details beside the chat have the Git actions
  // Told the newest plan, so that the page can show it beside the chat.
  onPlan?: (p: PlanDoc | undefined) => void;
  planShown?: boolean;
  onShowPlan?: () => void;
}) {
  const qc = useQueryClient();
  const toast = useToast();
  const [st, dispatch] = useReducer(reduceAll, id, recall);
  const [conn, setConn] = useState<"connecting" | "live" | "error">("connecting");
  const [loaded, setLoaded] = useState(() => viewed.has(id));
  useEffect(() => remember(id, st), [id, st]);
  useEffect(() => { if (conn === "live") setLoaded(true); }, [conn]);
  const from = useRef(st.lastId);
  const sess = useQuery({ queryKey: ["session", id], queryFn: () => get<Session>(`/sessions/${id}`) });
  const scroller = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const lastTop = useRef(0);
  const [away, setAway] = useState(false); // scrolled up

  useEffect(() => {
    return streamSession(
      id,
      from.current,
      (events) => {
        dispatch(events);
        const kinds = new Set(events.map((e) => e.kind));
        if (kinds.has("agent.quota")) qc.invalidateQueries({ queryKey: ["auth"] });
        if (kinds.has("session.changes")) for (const k of ["changes", "tree", "file"]) qc.invalidateQueries({ queryKey: [k, id] });
        if (["session.status", "session.started", "session.mode_changed", "session.config", "session.changes", "session.queue"].some((k) => kinds.has(k))) {
          qc.invalidateQueries({ queryKey: ["session", id] });
          qc.invalidateQueries({ queryKey: ["sessions"] });
        }
      },
      setConn,
    );
  }, [id, qc]);

  // Images load late and panes change size: stay at the end.
  useEffect(() => {
    const el = scroller.current!;
    const o = new ResizeObserver(() => { if (stick.current) el.scrollTop = el.scrollHeight; });
    o.observe(el);
    o.observe(el.firstElementChild!);
    return () => o.disconnect();
  }, []);
  useEffect(() => {
    const el = scroller.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  });

  // Opening a session connects in an instant: only mention it if it takes longer.
  const [offline, setOffline] = useState(false);
  useEffect(() => {
    if (conn === "live") return setOffline(false);
    const t = setTimeout(() => setOffline(true), conn === "error" ? 0 : 800);
    return () => clearTimeout(t);
  }, [conn]);

  const rows = useMemo(() => toRows(st.items), [st.items]);
  const agentName = useAgentName();
  const status = st.status ?? sess.data?.status;
  const queue = sess.data?.queue ?? [];
  // Shown until the agent is ready to receive it.
  const unsent = status === "starting" ? queue[0] : undefined;
  // What the setup is doing, such as cloning.
  const newest = st.items[st.items.length - 1];
  const progress = newest?.t === "notice" && newest.level === "info" ? newest.text : undefined;
  const running = status === "running" || status === "waiting_permission";
  // Only a working agent can take an answer.
  const pendingPerm = running ? st.items.find((it): it is Permission => it.t === "permission" && !it.resolved) : undefined;

  const plan = useMemo<PlanDoc | undefined>(() => {
    for (let i = st.items.length - 1; i >= 0; i--) {
      const it = st.items[i];
      const text = it.t === "permission" ? planOf(it.tool) : undefined;
      if (it.t === "permission" && text) return { text, requestId: it.requestId, pending: it === pendingPerm };
    }
  }, [st.items, pendingPerm]);
  useEffect(() => {
    onPlan?.(plan);
    return () => onPlan?.(undefined);
  }, [onPlan, plan?.text, plan?.requestId, plan?.pending]); // eslint-disable-line react-hooks/exhaustive-deps

  const answer = useMutation({
    mutationFn: (v: { request_id: string; option_id: string }) => post(`/sessions/${id}/permission`, v),
    // An approved change to the environment changed it.
    onSettled: () => { qc.invalidateQueries({ queryKey: ["environments"] }); qc.invalidateQueries({ queryKey: ["environment"] }); },
    onError: (e) => toast((e as Error).message, "error"),
  });
  const cancel = useMutation({
    mutationFn: () => post(`/sessions/${id}/${status === "starting" ? "stop" : "cancel"}`),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const switchAgent = useMutation({
    mutationFn: (harness: string) => post(`/sessions/${id}/agent`, { harness }),
    onSettled: () => qc.invalidateQueries({ queryKey: ["session", id] }),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const setMode = useMutation({
    mutationFn: (mode_id: string) => post(`/sessions/${id}/mode`, { mode_id }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["session", id] }),
    onError: (e) => toast((e as Error).message, "error"),
  });

  const setConfig = useMutation({
    mutationFn: (v: { id: string; value: string }) => post(`/sessions/${id}/config`, v),
    onSettled: () => qc.invalidateQueries({ queryKey: ["session", id] }),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const compact = useMutation({
    mutationFn: () => post(`/sessions/${id}/prompt`, { text: "/compact" }),
    onError: (e) => toast((e as Error).message, "error"),
  });

  const canCompact = st.commands.some((c) => c.name === "compact") && !running && status !== "starting";
  useCommands([
    ...(running ? [{ id: "stop", label: "Stop the agent", group: "Message", run: () => cancel.mutate() }] : []),
    ...(canCompact ? [{ id: "compact", label: "Compact the conversation", group: "Message", run: () => compact.mutate() }] : []),
  ]);

  const options = {
    config: sess.data?.config,
    values: setConfig.isPending ? { [setConfig.variables.id]: setConfig.variables.value } : undefined,
    modes: sess.data?.modes?.availableModes,
    mode: setMode.isPending ? setMode.variables : sess.data?.mode_id || sess.data?.modes?.currentModeId,
    disabled: status === "starting" || setConfig.isPending || setMode.isPending,
    onConfig: (id: string, value: string) => setConfig.mutate({ id, value }),
    onMode: (m: string) => setMode.mutate(m),
  };

  return (
    <div className="flex h-full flex-col">
      <div className="relative min-h-0 flex-1">
      <div
        ref={scroller}
        className="h-full overflow-y-auto [scrollbar-gutter:stable_both-edges]"
        onScroll={(e) => {
          // Scroll events arrive a frame late, after more history may have
          // grown the page: only scrolling up lets go of the end.
          const el = e.currentTarget;
          if (el.scrollHeight - el.scrollTop - el.clientHeight < 80) stick.current = true;
          else if (el.scrollTop < lastTop.current) stick.current = false;
          lastTop.current = el.scrollTop;
          setAway(!stick.current);
        }}
      >
        <div className="mx-auto flex max-w-3xl flex-col gap-3 px-5 pt-6 pb-16">
          {queue.length === 0 && st.items.every((it) => it.t === "notice" && it.level === "info") && conn === "live" && status !== "starting" && (
            <p className="py-4 text-lead">This session is ready. <span className="text-ink-soft">Send a message to start.</span></p>
          )}
          {rows.map((row) => {
            if ("steps" in row) return <Steps key={row.steps[0].key} items={row.steps} />;
            const it = row.item;
            switch (it.t) {
              case "user":
                return <UserText key={it.key} session={id} text={it.text} images={it.images} />;
              case "agent": {
                const after = st.items[row.at + 1];
                return <AgentText key={it.key} session={id} text={it.text} answer={after ? after.t === "user" : !running} />;
              }
              case "thought":
                return <Thought key={it.key} text={it.text} />;
              case "plan":
                return <Plan key={it.key} entries={it.entries} />;
              case "tool":
                return <ToolCard key={it.key} tool={it.tool} />;
              case "permission":
                return it !== pendingPerm && <Answered key={it.key} item={it} />;
              case "notice":
                return it.level === "error" ? <ErrorText key={it.key} error={it.text} />
                  : it.level === "warn" ? <Caution key={it.key}>{it.text}</Caution>
                  : null; // progress: see below
              case "switched":
                if (it.reason === "limit") {
                  const what = it.limit ? it.limit.replace(/^[A-Z](?=[a-z])/, (c) => c.toLowerCase()) : "plan limit";
                  return (
                    <div key={it.key} className="rounded-tile px-3.5 py-2.5 shadow-hairline" data-testid="fallback">
                      <p className="text-label">⇄ Continued with {agentName(it.to)}</p>
                      <p className="mt-0.5 text-ink-soft">
                        {agentName(it.from)}'s {what} ran out. {agentName(it.to)} picked up from here{it.resent ? " and got your last message again." : "."}
                      </p>
                    </div>
                  );
                }
                return (
                  <div key={it.key} className="flex items-center gap-3 text-caption text-ink-soft" role="separator" aria-label={`Switched from ${agentName(it.from)} to ${agentName(it.to)}`}>
                    <span className="h-px flex-1 bg-line" />
                    Switched from {agentName(it.from)} to {agentName(it.to)}
                    <span className="h-px flex-1 bg-line" />
                  </div>
                );
              case "turn":
                return it.error ? <ErrorText key={it.key} error={`The turn failed: ${it.error}`} />
                  : <p key={it.key} className="text-caption text-ink-soft">{it.stop === "cancelled" ? "Stopped" : `The turn ended early: ${it.stop}`}</p>;
            }
          })}
          {st.live.thought && <Thought text={st.live.thought} live />}
          {st.live.agent && <AgentText session={id} text={st.live.agent} streaming />}
          {unsent && <UserText session={id} text={unsent.text} images={unsent.images} unsent />}
          {status === "starting" && (
            <div className="flex flex-col gap-2" data-testid="setting-up">
              <div className="flex items-center gap-2 text-ink-soft">
                <Spinner className="size-3.5" /> {progress ?? "Setting up the session…"}
              </div>
              {st.setupOutput && (
                <pre className="on-machine max-h-32 overflow-auto whitespace-pre-wrap break-all rounded-tile bg-machine px-3 py-2.5 text-code text-machine-ink-soft" aria-label="Output of the script">{st.setupOutput}</pre>
              )}
            </div>
          )}
          {running && !st.live.agent && !pendingPerm && (
            <div className="flex items-center gap-2 text-ink-soft">
              <Spinner className="size-3.5" /> Working…
            </div>
          )}
        </div>
      </div>
      {/* Floats over the messages; the space below the last one keeps it readable. */}
      <div className="pointer-events-none absolute inset-x-0 bottom-0 @container">
      {/* "Jump to latest" is centered, and moves right if the left side needs the room. */}
      <div className={cx("mx-auto grid w-full max-w-3xl items-end gap-2 px-3 pb-2 sm:px-5", away && "grid-cols-[1fr_auto_1fr]")}>
      {away && (
        <button type="button" className={cx(floatCls, "pointer-events-auto col-start-2 row-start-1 inline-flex h-8 items-center gap-1.5 rounded-pill! px-3.5 text-label font-normal")}
          onClick={() => { stick.current = true; setAway(false); const el = scroller.current!; el.scrollTop = el.scrollHeight; }}>
          Jump to latest <Chevron open className="-mr-0.5" />
        </button>
      )}
      {!details && !running && status !== "starting" && sess.data && <GitActions s={sess.data} />}
      </div>
      </div>
      </div>

      {(pendingPerm || offline) && (
        <div className="mx-auto w-full max-w-3xl px-3 pt-1 sm:px-5">
          {offline && (
            <p className="flex items-center gap-1.5 pb-2 text-caption text-ink-soft">
              {conn === "error" ? "This session no longer exists." : <><Spinner className="size-3" /> {loaded ? "Reconnecting…" : "Loading the conversation…"}</>}
            </p>
          )}
          {pendingPerm && <Approval item={pendingPerm} busy={answer.isPending} planShown={planShown} onShowPlan={onShowPlan} onAnswer={(o) => answer.mutate({ request_id: pendingPerm.requestId, option_id: o })} />}
        </div>
      )}
      <Composer
        id={id}
        status={status}
        running={running}
        commands={st.commands}
        queue={queue}
        onStop={() => cancel.mutate()}
        stopping={cancel.isPending}
        left={<OptionSelects part="mode" {...options} />}
      >
        <PlanMeter harness={sess.data?.harness} />
        <ContextMeter
          usage={st.usage ?? sess.data?.usage}
          busy={running || status === "starting" || compact.isPending}
          onCompact={st.commands.some((c) => c.name === "compact") ? () => compact.mutate() : undefined}
        />
        <AgentPicker harness={sess.data?.harness} disabled={running || status === "starting" || switchAgent.isPending} onPick={(h) => switchAgent.mutate(h)} />
        <OptionSelects part="options" {...options} />
      </Composer>
    </div>
  );
}
