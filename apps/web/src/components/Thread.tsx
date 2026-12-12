import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { diffLines } from "diff";
import { get, imageURL, post, streamSession, type Command, type Session, type SessionEvent, type Usage } from "../lib/api";
import { Badge, Button, Caution, Chevron, CopyButton, cx, ErrorText, Spinner, useToast } from "./ui";
import { Totals } from "./Changes";
import { Composer } from "./Composer";
import { ContextMeter, OptionSelects } from "./Options";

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
  | { t: "user"; key: string; text: string; images?: string[] }
  | { t: "agent"; key: string; text: string }
  | { t: "thought"; key: string; text: string }
  | { t: "plan"; key: string; entries: PlanEntry[] }
  | { t: "tool"; key: string; tool: Tool }
  | { t: "permission"; key: string; requestId: string; tool: Tool; options: PermOption[]; resolved?: { option_id?: string; outcome: string } }
  | { t: "notice"; key: string; text: string; level?: string }
  | { t: "turn"; key: string; stop?: string; error?: string };

type State = {
  items: Item[];
  live: { agent: string; thought: string };
  lastId: number;
  status?: string;
  planKey?: string;
  usage?: Usage;
  commands: Command[];
};

const initial: State = { commands: [], items: [], live: { agent: "", thought: "" }, lastId: 0 };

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
    case "session.ended":
      next.live = { agent: "", thought: "" };
      if (p.error || p.stderr) push({ t: "notice", key, text: [p.error, p.stderr].filter(Boolean).join("\n"), level: "error" });
      return next;
  }
  return next;
}

// ---------------------------------------------------------------------------
// Rendering

function StatusDot({ status }: { status?: string }) {
  const c =
    status === "completed" ? "bg-live" : status === "failed" ? "bg-danger-text" : status === "in_progress" ? "bg-live animate-live" : "bg-ink-soft";
  return <span className={cx("size-1.5 shrink-0 rounded-full", c)} />;
}

const statusWord: Record<string, string> = { pending: "Waiting", in_progress: "Running", failed: "Failed" };

const diffParts = (c: ToolContent) => diffLines(c.old_text ?? "", c.new_text ?? "");

function Diff({ c }: { c: ToolContent }) {
  const parts = useMemo(() => diffParts(c), [c.old_text, c.new_text]); // eslint-disable-line
  return (
    <div>
      <div className="pb-1.5 font-mono text-code-small break-all text-machine-ink-soft">
        {c.path} {c.old_text == null && "(new file)"}
      </div>
      <pre className="max-h-96 overflow-auto text-code-small">
        <div className="w-max min-w-full">
          {parts.map((part, i) =>
            part.value
              .replace(/\n$/, "")
              .split("\n")
              .map((line, j) => (
                <div
                  key={`${i}-${j}`}
                  className={cx("px-1.5", part.added ? "bg-diff-add-tint text-diff-add" : part.removed ? "bg-diff-del-tint text-diff-del" : "text-machine-ink-soft")}
                >
                  {part.added ? "+ " : part.removed ? "- " : "  "}
                  {line}
                </div>
              )),
          )}
        </div>
      </pre>
    </div>
  );
}

// What a tool was asked to do: a command, an edit or else its fields.
function ToolInput({ input }: { input: unknown }) {
  if (typeof input !== "object" || !input) return <pre className="overflow-auto text-code-small whitespace-pre-wrap">{String(input)}</pre>;
  const v = input as Record<string, unknown>;
  const text = (k: string) => (typeof v[k] === "string" ? (v[k] as string) : undefined);
  const path = text("file_path") ?? text("path");
  if (Array.isArray(v.command) || text("command") !== undefined) {
    return (
      <>
        {text("description") && <p className="text-caption text-machine-ink-soft">{text("description")}</p>}
        <pre className="overflow-auto text-code-small whitespace-pre-wrap"><span className="text-machine-ink-soft select-none">$ </span>{Array.isArray(v.command) ? v.command.join(" ") : text("command")}</pre>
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
  const c = useMemo(() => {
    const n = { additions: 0, deletions: 0 };
    for (const p of diffs.flatMap(diffParts)) {
      if (p.added) n.additions += p.count ?? 0;
      if (p.removed) n.deletions += p.count ?? 0;
    }
    return n;
  }, [diffs]);
  return <Totals c={c} />;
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
        className="-mx-2 flex w-[calc(100%+1rem)] items-center gap-2.5 rounded-code px-2 py-1 text-left text-ink-soft transition-colors duration-150 enabled:hover:bg-fill enabled:hover:text-ink disabled:cursor-default"
        aria-expanded={isOpen} disabled={empty} onClick={() => setOpen(!isOpen)}
      >
        <StatusDot status={tool.status} />
        <span className="min-w-0 truncate">{tool.title || tool.kind || "Tool call"}</span>
        {!empty && <Chevron open={isOpen} />}
        <span className="ml-auto shrink-0 pl-2 text-caption">
          {tool.status && statusWord[tool.status]} {diffs.length > 0 && <DiffTotals diffs={diffs} />}
        </span>
      </button>
      {isOpen && <div className="on-machine mt-1.5 rounded-tile bg-machine px-3 py-2.5 text-machine-ink shadow-machine"><ToolBody tool={tool} /></div>}
    </div>
  );
}

type Permission = Extract<Item, { t: "permission" }>;

// Only a refusal is worth a line: the step itself shows what was allowed.
function Answered({ item }: { item: Permission }) {
  const chosen = item.options.find((o) => o.option_id === item.resolved?.option_id);
  if (!chosen?.kind.startsWith("reject")) return null;
  return <p className="text-caption text-ink-soft" data-testid="rejected">You rejected: {item.tool.title || "Tool call"}</p>;
}

// Deny first, the plain "allow" last.
const rank = (o: PermOption) => (o.kind.startsWith("reject") ? 0 : o.kind === "allow_once" ? 2 : 1);

// The request the agent waits for, above the composer.
function Approval({ item, onAnswer, busy }: { item: Permission; onAnswer: (opt: string) => void; busy: boolean }) {
  const hasBody = !!item.tool.content?.length || item.tool.raw_input != null;
  const input = item.tool.raw_input as { plan?: unknown } | undefined;
  const plan = typeof input?.plan === "string" ? input.plan : undefined;
  return (
    <div role="group" aria-label="Approval needed" className="rounded-tile bg-raised p-3 shadow-hairline" data-testid="permission">
      <div className="flex items-start gap-2.5">
        <Badge status="waiting_permission">Needs approval</Badge>
        <span className="min-w-0 flex-1 font-mono text-code break-words">{item.tool.title || "Tool call"}</span>
      </div>
      {plan ? <div className="markdown mt-2.5 max-h-80 overflow-y-auto px-1">{<Markdown remarkPlugins={[remarkGfm]}>{plan}</Markdown>}</div>
        : hasBody && <div className="on-machine mt-2.5 max-h-60 overflow-y-auto rounded-code bg-machine px-3 py-2.5 text-machine-ink shadow-machine"><ToolBody tool={item.tool} /></div>}
      <div className="mt-3 flex flex-wrap justify-end gap-2">
        {[...item.options].sort((a, b) => rank(a) - rank(b)).map((o) => (
          <Button key={o.option_id} size="sm" variant={o.kind === "allow_once" ? "primary" : "secondary"} disabled={busy} onClick={() => onAnswer(o.option_id)}>
            {o.name}
          </Button>
        ))}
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

const markdownParts = { pre: ({ children }: { children?: ReactNode }) => <CodeBlock>{children}</CodeBlock> };

// The last text of a turn is the answer: it can be copied.
function AgentText({ text, streaming, answer }: { text: string; streaming?: boolean; answer?: boolean }) {
  return (
    <div className="group/answer">
      <div className="markdown text-prose" data-testid={streaming ? "agent-streaming" : "agent-message"}>
        <Markdown remarkPlugins={[remarkGfm]} components={markdownParts}>{text}</Markdown>
      </div>
      {answer && <CopyButton label="Copy answer" text={() => text} className="mt-1 -ml-2 text-ink-soft opacity-0 group-hover/answer:opacity-100 hover:bg-fill hover:text-ink focus-visible:opacity-100" />}
    </div>
  );
}

function UserText({ session, text, images, unsent }: { session: string; text: string; images?: string[]; unsent?: boolean }) {
  return (
    <div className={cx("max-w-[85%] self-end rounded-tile bg-raised px-3.5 py-2 text-prose whitespace-pre-wrap shadow-hairline [overflow-wrap:anywhere]", unsent && "text-ink-soft")} data-testid={unsent ? undefined : "user-message"}>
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

export function Thread({ id }: { id: string }) {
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
        if (e.kind === "session.changes") qc.invalidateQueries({ queryKey: ["changes", id] });
        if (["session.status", "session.started", "session.mode_changed", "session.config", "session.changes", "session.queue"].includes(e.kind)) {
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

  const answer = useMutation({
    mutationFn: (v: { request_id: string; option_id: string }) => post(`/sessions/${id}/permission`, v),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const cancel = useMutation({
    mutationFn: () => post(`/sessions/${id}/${status === "starting" ? "stop" : "cancel"}`),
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

  // Escape stops the agent, unless it closes something.
  const { mutate: stop } = cancel;
  useEffect(() => {
    if (!running) return;
    const k = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement;
      const elsewhere = t.matches("input, select, textarea, [contenteditable]") && t.getAttribute("aria-label") !== "Message";
      if (e.key !== "Escape" || e.defaultPrevented || e.isComposing || elsewhere || document.querySelector("[aria-modal=true]")) return;
      stop();
    };
    window.addEventListener("keydown", k);
    return () => window.removeEventListener("keydown", k);
  }, [running, stop]);

  return (
    <div className="flex h-full flex-col">
      <div
        ref={scroller}
        className="min-h-0 flex-1 overflow-y-auto"
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
      >
        <div className="mx-auto flex max-w-3xl flex-col gap-3 px-5 py-6">
          {queue.length === 0 && st.items.every((it) => it.t === "notice" && it.level === "info") && conn === "live" && status !== "starting" && (
            <p className="py-4 text-lead">This session is ready. <span className="text-ink-soft">Send a message to start.</span></p>
          )}
          {st.items.map((it, n) => {
            switch (it.t) {
              case "user":
                return <UserText key={it.key} session={id} text={it.text} images={it.images} />;
              case "agent": {
                const after = st.items[n + 1];
                return <AgentText key={it.key} text={it.text} answer={after ? after.t === "user" : !running} />;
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
              case "turn":
                return it.error ? <ErrorText key={it.key} error={`The turn failed: ${it.error}`} />
                  : <p key={it.key} className="text-caption text-ink-soft">{it.stop === "cancelled" ? "Stopped" : `The turn ended early: ${it.stop}`}</p>;
            }
          })}
          {st.live.thought && <Thought text={st.live.thought} live />}
          {st.live.agent && <AgentText text={st.live.agent} streaming />}
          {unsent && <UserText session={id} text={unsent.text} images={unsent.images} unsent />}
          {status === "starting" && (
            <div className="flex items-center gap-2 text-ink-soft" data-testid="setting-up">
              <Spinner className="size-3.5" /> {progress ?? "Setting up the session…"}
            </div>
          )}
          {running && !st.live.agent && !pendingPerm && (
            <div className="flex items-center gap-2 text-ink-soft">
              <Spinner className="size-3.5" /> Working…
            </div>
          )}
        </div>
      </div>

      {(pendingPerm || offline) && (
        <div className="mx-auto w-full max-w-3xl px-3 pt-1 sm:px-5">
          {offline && (
            <p className="flex items-center gap-1.5 pb-2 text-caption text-ink-soft">
              {conn === "error" ? "This session no longer exists." : <><Spinner className="size-3" /> Reconnecting…</>}
            </p>
          )}
          {pendingPerm && <Approval item={pendingPerm} busy={answer.isPending} onAnswer={(o) => answer.mutate({ request_id: pendingPerm.requestId, option_id: o })} />}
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
      >
        <OptionSelects
          config={sess.data?.config}
          values={setConfig.isPending ? { [setConfig.variables.id]: setConfig.variables.value } : undefined}
          modes={sess.data?.modes?.availableModes}
          mode={setMode.isPending ? setMode.variables : sess.data?.mode_id || sess.data?.modes?.currentModeId}
          disabled={status === "starting" || setConfig.isPending || setMode.isPending}
          onConfig={(id, value) => setConfig.mutate({ id, value })}
          onMode={(m) => setMode.mutate(m)}
        />
        <span className="ml-auto" />
        <ContextMeter
          usage={st.usage ?? sess.data?.usage}
          busy={running || status === "starting" || compact.isPending}
          onCompact={st.commands.some((c) => c.name === "compact") ? () => compact.mutate() : undefined}
        />
      </Composer>
    </div>
  );
}
