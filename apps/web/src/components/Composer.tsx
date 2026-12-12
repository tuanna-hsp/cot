import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { get, post, type Command } from "../lib/api";
import { Button, cx, ErrorText } from "./ui";

type Suggestion = { insert: string; label: string; note?: string };

// What is being typed at the cursor: "/command" at the start or "@file".
function trigger(text: string, at: number): { kind: "/" | "@"; query: string; from: number } | null {
  const before = text.slice(0, at);
  const cmd = /^\/(\S*)$/.exec(before);
  if (cmd) return { kind: "/", query: cmd[1], from: 0 };
  const file = /(?:^|\s)@(\S*)$/.exec(before);
  return file ? { kind: "@", query: file[1], from: at - file[1].length - 1 } : null;
}

export function Composer({ id, status, running, commands, draft, onStop, stopping, children }: {
  id: string;
  status?: string;
  running: boolean;
  commands: Command[];
  draft?: string; // a message that was not sent
  onStop: () => void;
  stopping: boolean;
  children?: ReactNode; // options, left of the button
}) {
  const qc = useQueryClient();
  const [text, setText] = useState("");
  const [at, setAt] = useState(0);
  const [pick, setPick] = useState(0);
  const [closed, setClosed] = useState(false);
  const box = useRef<HTMLTextAreaElement>(null);
  useEffect(() => { if (draft) setText((t) => t || draft); }, [draft]);

  const send = useMutation({
    mutationFn: (t: string) => post(`/sessions/${id}/prompt`, { text: t }),
    onSuccess: () => {
      setText("");
      qc.invalidateQueries({ queryKey: ["sessions"] });
      qc.invalidateQueries({ queryKey: ["session", id] });
    },
  });
  const starting = status === "starting" && !send.isPending;
  const submit = () => {
    const t = text.trim();
    if (t && !running && !starting && !send.isPending) send.mutate(t);
  };

  const tr = closed ? null : trigger(text, at);
  const files = useQuery({ queryKey: ["files", id], queryFn: () => get<string[]>(`/sessions/${id}/files`), enabled: tr?.kind === "@", staleTime: 15_000 });
  const query = tr?.query.toLowerCase();
  const options = useMemo<Suggestion[]>(() => {
    if (!tr) return [];
    if (tr.kind === "/") return commands.filter((c) => c.name.toLowerCase().includes(query!)).slice(0, 8).map((c) => ({ insert: `/${c.name} `, label: `/${c.name}`, note: c.description }));
    // Matches in the file name first.
    const rank = (f: string) => (f.slice(f.lastIndexOf("/") + 1).toLowerCase().includes(query!) ? 0 : 1);
    return (files.data ?? []).filter((f) => f.toLowerCase().includes(query!)).sort((a, b) => rank(a) - rank(b) || a.length - b.length).slice(0, 8).map((f) => ({ insert: `@${f} `, label: f }));
  }, [tr?.kind, query, commands, files.data]); // eslint-disable-line
  const sel = Math.min(pick, options.length - 1);
  const accept = (s: Suggestion) => {
    const next = text.slice(0, tr!.from) + s.insert;
    setText(next + text.slice(at));
    setAt(next.length);
    requestAnimationFrame(() => { box.current?.focus(); box.current?.setSelectionRange(next.length, next.length); });
  };

  return (
    <div className="border-t border-slate-800 bg-slate-950/40 px-5 py-3">
      <div className="relative mx-auto max-w-3xl">
        {send.error && <div className="mb-2"><ErrorText error={send.error} /></div>}
        {options.length > 0 && (
          <ul role="listbox" aria-label="Suggestions" className="absolute bottom-full left-0 z-20 mb-1 w-full max-w-xl overflow-hidden rounded-lg border border-slate-700 bg-slate-900 py-1 shadow-xl">
            {options.map((o, i) => (
              <li key={o.label} role="option" aria-selected={i === sel} className={cx("flex cursor-pointer gap-3 px-3 py-1 text-sm", i === sel ? "bg-slate-800" : "hover:bg-slate-800/60")}
                onMouseDown={(e) => { e.preventDefault(); accept(o); }}>
                <span className="shrink-0 truncate font-mono text-xs leading-5 text-slate-100">{o.label}</span>
                <span className="truncate text-xs leading-5 text-slate-500">{o.note}</span>
              </li>
            ))}
          </ul>
        )}
        <div className="rounded-xl border border-slate-700 bg-slate-900 p-2 focus-within:border-sky-500">
          <textarea
            ref={box}
            aria-label="Message"
            className="max-h-60 min-h-10 w-full resize-none bg-transparent px-2 py-1.5 text-[15px] text-slate-100 placeholder:text-slate-500 focus:outline-none"
            rows={Math.min(8, Math.max(1, text.split("\n").length))}
            placeholder={starting ? "Setting up…" : status === "ended" ? "Send a message to continue…" : running ? "The agent is working…" : "Message the agent. @ mentions a file, / runs a command"}
            value={text}
            onChange={(e) => { setText(e.target.value); setAt(e.target.selectionStart); setPick(0); setClosed(false); }}
            onSelect={(e) => setAt(e.currentTarget.selectionStart)}
            onKeyDown={(e) => {
              if (e.nativeEvent.isComposing) return;
              if (options.length > 0) {
                if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                  e.preventDefault();
                  setPick((sel + (e.key === "ArrowDown" ? 1 : options.length - 1)) % options.length);
                  return;
                }
                if (e.key === "Escape") { setClosed(true); return; }
                // Enter sends a command that is already complete.
                if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && options[sel].insert.trim() !== text.trim())) {
                  e.preventDefault();
                  accept(options[sel]);
                  return;
                }
              }
              if (e.key === "Enter" && !e.shiftKey) {
                e.preventDefault();
                submit();
              }
            }}
          />
          <div className="flex items-center gap-1">
            <div className="flex min-w-0 flex-1 flex-wrap items-center gap-0.5">{children}</div>
            {running || starting ? (
              <Button size="sm" variant="secondary" onClick={onStop} busy={stopping}>Stop</Button>
            ) : (
              <Button size="sm" variant="primary" onClick={submit} busy={send.isPending} disabled={!text.trim()}>Send</Button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
