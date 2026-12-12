import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useReducer, useRef, useState } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { diffLines } from "diff";
import { get, post, streamSession, type Session, type SessionEvent } from "../lib/api";
import { Badge, Button, cx, ErrorText, Spinner, useToast } from "./ui";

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
type PlanEntry = { content: string; status: string; priority?: string };

type Item =
  | { t: "user"; key: string; text: string }
  | { t: "agent"; key: string; text: string }
  | { t: "thought"; key: string; text: string }
  | { t: "plan"; key: string; entries: PlanEntry[] }
  | { t: "tool"; key: string; tool: Tool }
  | { t: "permission"; key: string; requestId: string; tool: Tool; options: PermOption[]; resolved?: { option_id?: string; outcome: string } }
  | { t: "notice"; key: string; text: string; level?: string }
  | { t: "turn"; key: string; stop?: string; error?: string }
  | { t: "started"; key: string; agent?: string; resumed?: boolean };

type State = {
  items: Item[];
  live: { agent: string; thought: string };
  lastId: number;
  status?: string;
  planKey?: string;
};

const initial: State = { items: [], live: { agent: "", thought: "" }, lastId: 0 };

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

function reduce(s: State, e: SessionEvent | "reset"): State {
  if (e === "reset") return initial;
  if (e.id && e.id <= s.lastId) return s;
  const p = e.payload ?? {};
  const key = e.id ? `e${e.id}` : `x${Math.random()}`;
  const next: State = { ...s, lastId: Math.max(s.lastId, e.id || 0) };
  const push = (it: Item) => (next.items = [...s.items, it]);
  switch (e.kind) {
    case "session.status":
      next.status = p.status;
      return next;
    case "agent.delta":
      next.live = { ...s.live, agent: s.live.agent + (p.text ?? "") };
      return next;
    case "thought.delta":
      next.live = { ...s.live, thought: s.live.thought + (p.text ?? "") };
      return next;
    case "user.message":
      push({ t: "user", key, text: p.text });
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
        next.items = s.items.map((it) => (it.key === s.planKey ? { ...it, entries } as Item : it));
      } else {
        push({ t: "plan", key, entries });
        next.planKey = key;
      }
      return next;
    }
    case "tool.start":
    case "tool.update": {
      const tool = p as Tool;
      const idx = s.items.findIndex((it) => it.t === "tool" && it.tool.tool_call_id === tool.tool_call_id);
      if (idx >= 0) {
        const items = s.items.slice();
        const it = items[idx] as Extract<Item, { t: "tool" }>;
        items[idx] = { ...it, tool: mergeTool(it.tool, tool) };
        next.items = items;
      } else {
        push({ t: "tool", key, tool });
      }
      // Keep permission cards in sync with their tool call.
      next.items = next.items.map((it) =>
        it.t === "permission" && it.tool.tool_call_id === tool.tool_call_id ? { ...it, tool: mergeTool(it.tool, tool) } : it,
      );
      return next;
    }
    case "permission.requested":
      push({ t: "permission", key, requestId: p.request_id, tool: p.tool ?? {}, options: p.options ?? [] });
      return next;
    case "permission.resolved":
      next.items = s.items.map((it) =>
        it.t === "permission" && it.requestId === p.request_id ? { ...it, resolved: { option_id: p.option_id, outcome: p.outcome } } : it,
      );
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
    case "session.started":
      push({ t: "started", key, agent: [p.agent_name, p.agent_version].filter(Boolean).join(" "), resumed: p.resumed });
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

const toolIcon: Record<string, string> = {
  read: "📖",
  edit: "✏️",
  delete: "🗑",
  move: "↔",
  search: "🔎",
  execute: "▶",
  think: "💭",
  fetch: "🌐",
};

function StatusDot({ status }: { status?: string }) {
  const c =
    status === "completed"
      ? "bg-emerald-400"
      : status === "failed"
        ? "bg-rose-400"
        : status === "in_progress"
          ? "bg-sky-400 animate-pulse"
          : "bg-slate-500";
  return <span className={cx("inline-block size-2 shrink-0 rounded-full", c)} title={status} />;
}

function Diff({ c }: { c: ToolContent }) {
  const parts = useMemo(() => diffLines(c.old_text ?? "", c.new_text ?? ""), [c.old_text, c.new_text]);
  return (
    <div className="overflow-hidden rounded-md border border-slate-800">
      <div className="border-b border-slate-800 bg-slate-900 px-3 py-1 font-mono text-xs text-slate-300">
        {c.path} {c.old_text == null && <span className="ml-1 text-emerald-300">(new file)</span>}
      </div>
      <pre className="max-h-96 overflow-auto bg-slate-950 py-1 font-mono text-xs leading-5">
        {parts.map((part, i) =>
          part.value
            .replace(/\n$/, "")
            .split("\n")
            .map((line, j) => (
              <div
                key={`${i}-${j}`}
                className={cx(
                  "px-3 whitespace-pre",
                  part.added && "bg-emerald-500/10 text-emerald-200",
                  part.removed && "bg-rose-500/10 text-rose-200",
                  !part.added && !part.removed && "text-slate-400",
                )}
              >
                {part.added ? "+ " : part.removed ? "- " : "  "}
                {line}
              </div>
            )),
        )}
      </pre>
    </div>
  );
}

function ToolBody({ tool }: { tool: Tool }) {
  return (
    <div className="space-y-2 px-3 pb-3">
      {tool.content?.map((c, i) =>
        c.type === "diff" ? (
          <Diff key={i} c={c} />
        ) : c.type === "text" ? (
          <pre key={i} className="max-h-72 overflow-auto rounded-md bg-slate-950 p-2 font-mono text-xs text-slate-300 whitespace-pre-wrap">
            {c.text}
          </pre>
        ) : null,
      )}
      {!tool.content?.length && tool.raw_input != null && (
        <pre className="max-h-48 overflow-auto rounded-md bg-slate-950 p-2 font-mono text-xs text-slate-400">
          {JSON.stringify(tool.raw_input, null, 2)}
        </pre>
      )}
    </div>
  );
}

function ToolCard({ tool }: { tool: Tool }) {
  const hasDiff = tool.content?.some((c) => c.type === "diff");
  const [open, setOpen] = useState<boolean | null>(null);
  const isOpen = open ?? (hasDiff || tool.status === "failed");
  return (
    <div className="rounded-lg border border-slate-800 bg-slate-900/50" data-testid="tool-call">
      <button className="flex w-full items-center gap-2 px-3 py-2 text-left text-sm" onClick={() => setOpen(!isOpen)}>
        <StatusDot status={tool.status} />
        <span className="w-5 text-center">{toolIcon[tool.kind ?? ""] ?? "•"}</span>
        <span className="min-w-0 flex-1 truncate text-slate-200">{tool.title || tool.kind || "tool call"}</span>
        <span className="text-xs text-slate-500">{tool.status}</span>
        <span className="text-slate-500">{isOpen ? "▾" : "▸"}</span>
      </button>
      {isOpen && <ToolBody tool={tool} />}
    </div>
  );
}

function PermissionCard({ item, onAnswer, busy }: { item: Extract<Item, { t: "permission" }>; onAnswer?: (opt: string) => void; busy?: boolean }) {
  const pending = !item.resolved;
  const chosen = item.options.find((o) => o.option_id === item.resolved?.option_id);
  return (
    <div
      className={cx("rounded-lg border", pending ? "border-violet-500/50 bg-violet-500/10" : "border-slate-800 bg-slate-900/40")}
      data-testid="permission"
    >
      <div className="flex items-center gap-2 px-3 py-2 text-sm">
        <span>{pending ? "🔐" : item.resolved?.outcome === "cancelled" ? "⏹" : chosen?.kind?.startsWith("reject") ? "🚫" : "✅"}</span>
        <span className="flex-1 text-slate-200">
          {pending ? "Approval needed: " : ""}
          <span className="font-medium">{item.tool.title || "tool call"}</span>
        </span>
        {!pending && <span className="text-xs text-slate-400">{item.resolved?.outcome === "cancelled" ? "cancelled" : chosen?.name}</span>}
      </div>
      {pending && (
        <>
          <ToolBody tool={item.tool} />
          <div className="flex flex-wrap gap-2 px-3 pb-3">
            {item.options.map((o) => (
              <Button
                key={o.option_id}
                size="sm"
                variant={o.kind === "allow_once" ? "primary" : o.kind.startsWith("reject") ? "danger" : "secondary"}
                disabled={busy || !onAnswer}
                onClick={() => onAnswer?.(o.option_id)}
              >
                {o.name}
              </Button>
            ))}
          </div>
        </>
      )}
    </div>
  );
}

function Thought({ text, live }: { text: string; live?: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="text-sm text-slate-400">
      <button className="flex items-center gap-1.5 hover:text-slate-200" onClick={() => setOpen(!open)}>
        <span>💭</span>
        <span className="italic">{live ? "Thinking…" : "Thought"}</span>
        <span>{open ? "▾" : "▸"}</span>
      </button>
      {(open || live) && <div className="mt-1 border-l-2 border-slate-700 pl-3 whitespace-pre-wrap italic">{text}</div>}
    </div>
  );
}

function Plan({ entries }: { entries: PlanEntry[] }) {
  return (
    <div className="rounded-lg border border-slate-800 bg-slate-900/40 px-3 py-2" data-testid="plan">
      <div className="mb-1 text-xs font-semibold uppercase tracking-wide text-slate-500">Plan</div>
      <ul className="space-y-0.5 text-sm">
        {entries.map((e, i) => (
          <li key={i} className={cx("flex gap-2", e.status === "completed" ? "text-slate-500 line-through" : "text-slate-200")}>
            <span>{e.status === "completed" ? "☑" : e.status === "in_progress" ? "◐" : "☐"}</span>
            {e.content}
          </li>
        ))}
      </ul>
    </div>
  );
}

function AgentText({ text, streaming }: { text: string; streaming?: boolean }) {
  return (
    <div className="prose-tb text-[15px] text-slate-100" data-testid={streaming ? "agent-streaming" : "agent-message"}>
      <Markdown remarkPlugins={[remarkGfm]}>{text}</Markdown>
      {streaming && <span className="ml-0.5 inline-block h-4 w-1.5 animate-pulse bg-slate-300 align-middle" />}
    </div>
  );
}

// ---------------------------------------------------------------------------

const statusText: Record<string, string> = { ended: "paused", running: "working", waiting_permission: "needs approval", idle: "ready" };

export function SessionBadge({ s }: { s: string }) {
  return <Badge status={s}>{statusText[s] ?? s}</Badge>;
}

// firstPrompt is shown until the server has recorded it (the agent must start
// first).
export function Thread({ id, firstPrompt }: { id: string; firstPrompt?: string }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [st, dispatch] = useReducer(reduce, initial);
  const [conn, setConn] = useState<"connecting" | "live" | "error">("connecting");
  const sess = useQuery({ queryKey: ["session", id], queryFn: () => get<Session>(`/sessions/${id}`) });
  const scroller = useRef<HTMLDivElement>(null);
  const stick = useRef(true);

  useEffect(() => {
    dispatch("reset");
    return streamSession(
      id,
      (e) => {
        dispatch(e);
        if (e.kind === "session.status" || e.kind === "session.started" || e.kind === "session.mode_changed") {
          qc.invalidateQueries({ queryKey: ["session", id] });
          qc.invalidateQueries({ queryKey: ["sessions"] });
        }
      },
      setConn,
    );
  }, [id, qc]);

  useEffect(() => {
    const el = scroller.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  });

  const status = st.status ?? sess.data?.status;
  const unsent = !!firstPrompt && conn === "live" && !st.items.some((it) => it.t === "user" || (it.t === "notice" && it.level === "error"));
  const running = status === "running" || status === "waiting_permission";
  const pendingPerm = [...st.items].reverse().find((it) => it.t === "permission" && !it.resolved) as
    | Extract<Item, { t: "permission" }>
    | undefined;

  const answer = useMutation({
    mutationFn: (v: { request_id: string; option_id: string }) => post(`/sessions/${id}/permission`, v),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const cancel = useMutation({
    mutationFn: () => post(`/sessions/${id}/cancel`),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const setMode = useMutation({
    mutationFn: (mode_id: string) => post(`/sessions/${id}/mode`, { mode_id }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["session", id] }),
    onError: (e) => toast((e as Error).message, "error"),
  });

  return (
    <div className="flex h-full flex-col">
      <div className="flex min-h-10 items-center justify-end gap-3 px-5 py-1.5">
        {conn !== "live" && (
          <span className="flex items-center gap-1 text-xs text-amber-300">
            <Spinner className="size-3" /> {conn === "error" ? "unavailable" : "reconnecting"}
          </span>
        )}
        {status && <SessionBadge s={status} />}
        {sess.data?.modes && sess.data.modes.availableModes?.length > 0 && status !== "ended" && (
          <select
            aria-label="Mode"
            className="rounded-md border border-slate-700 bg-slate-900 px-2 py-1 text-xs"
            value={sess.data.mode_id || sess.data.modes.currentModeId}
            onChange={(e) => setMode.mutate(e.target.value)}
          >
            {sess.data.modes.availableModes.map((m) => (
              <option key={m.id} value={m.id} title={m.description}>
                {m.name}
              </option>
            ))}
          </select>
        )}
      </div>

      <div
        ref={scroller}
        className="min-h-0 flex-1 overflow-y-auto"
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
      >
        <div className="mx-auto flex max-w-3xl flex-col gap-4 px-5 py-6">
          {unsent && (
            <div className="self-end max-w-[85%] rounded-2xl rounded-br-md bg-sky-600/15 px-4 py-2.5 text-[15px] text-slate-300 whitespace-pre-wrap">{firstPrompt}</div>
          )}
          {st.items.length === 0 && conn === "live" && (
            <p className="py-10 text-center text-sm text-slate-500">
              {status === "starting" ? "Starting the agent…" : "Send a message to start."}
            </p>
          )}
          {st.items.map((it) => {
            switch (it.t) {
              case "user":
                return (
                  <div key={it.key} className="self-end max-w-[85%] rounded-2xl rounded-br-md bg-sky-600/25 px-4 py-2.5 text-[15px] text-slate-50 whitespace-pre-wrap" data-testid="user-message">
                    {it.text}
                  </div>
                );
              case "agent":
                return <AgentText key={it.key} text={it.text} />;
              case "thought":
                return <Thought key={it.key} text={it.text} />;
              case "plan":
                return <Plan key={it.key} entries={it.entries} />;
              case "tool":
                return <ToolCard key={it.key} tool={it.tool} />;
              case "permission":
                return (
                  <PermissionCard
                    key={it.key}
                    item={it}
                    busy={answer.isPending}
                    onAnswer={(o) => answer.mutate({ request_id: it.requestId, option_id: o })}
                  />
                );
              case "notice":
                return (
                  <div
                    key={it.key}
                    className={cx(
                      "rounded-md px-3 py-2 text-xs whitespace-pre-wrap",
                      it.level === "error" ? "bg-rose-500/10 text-rose-200" : it.level === "warn" ? "bg-amber-500/10 text-amber-200" : "text-slate-500",
                    )}
                  >
                    {it.text}
                  </div>
                );
              case "turn":
                return (
                  <div key={it.key} className="flex items-center gap-3 text-xs text-slate-500">
                    <div className="h-px flex-1 bg-slate-800" />
                    {it.error ? `turn failed: ${it.error}` : `turn ${it.stop}`}
                    <div className="h-px flex-1 bg-slate-800" />
                  </div>
                );
              case "started":
                return (
                  <div key={it.key} className="text-center text-xs text-slate-600">
                    {it.agent || "agent"} {it.resumed ? "resumed" : "started"}
                  </div>
                );
            }
          })}
          {st.live.thought && <Thought text={st.live.thought} live />}
          {st.live.agent && <AgentText text={st.live.agent} streaming />}
          {running && !st.live.agent && !pendingPerm && (
            <div className="flex items-center gap-2 text-sm text-slate-500">
              <Spinner className="size-3.5" /> Working…
            </div>
          )}
        </div>
      </div>

      <Composer id={id} status={status} running={running} onCancel={() => cancel.mutate()} cancelling={cancel.isPending} />
    </div>
  );
}

function Composer({ id, status, running, onCancel, cancelling }: { id: string; status?: string; running: boolean; onCancel: () => void; cancelling: boolean }) {
  const qc = useQueryClient();
  const [text, setText] = useState("");
  const send = useMutation({
    mutationFn: (t: string) => post(`/sessions/${id}/prompt`, { text: t }),
    onSuccess: () => {
      setText("");
      qc.invalidateQueries({ queryKey: ["sessions"] });
      qc.invalidateQueries({ queryKey: ["session", id] });
    },
  });
  const submit = () => {
    const t = text.trim();
    if (t && !running && !send.isPending) send.mutate(t);
  };
  return (
    <div className="border-t border-slate-800 bg-slate-950/40 px-5 py-3">
      <div className="mx-auto max-w-3xl">
        {send.error && (
          <div className="mb-2">
            <ErrorText error={send.error} />
          </div>
        )}
        <div className="flex items-end gap-2 rounded-xl border border-slate-700 bg-slate-900 p-2 focus-within:border-sky-500">
          <textarea
            aria-label="Message"
            className="max-h-60 min-h-10 flex-1 resize-none bg-transparent px-2 py-1.5 text-[15px] text-slate-100 placeholder:text-slate-500 focus:outline-none"
            rows={Math.min(8, Math.max(1, text.split("\n").length))}
            placeholder={status === "ended" ? "Send a message to continue…" : running ? "The agent is working…" : "Message the agent (Enter to send, Shift+Enter for a new line)"}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                submit();
              }
            }}
          />
          {running ? (
            <Button variant="secondary" onClick={onCancel} busy={cancelling}>
              Stop
            </Button>
          ) : (
            <Button variant="primary" onClick={submit} busy={send.isPending} disabled={!text.trim()}>
              Send
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}
