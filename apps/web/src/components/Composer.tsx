import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo, useRef, useState, type ReactNode } from "react";
import { del, get, post, type Command, type ImageData, type QueuedMessage } from "../lib/api";
import { useDraft } from "../lib/draft";
import { loadImages, useImages } from "../lib/images";
import { AttachButton, Attachments } from "./Attachments";
import { Button, cx, ErrorText, floatCls, Spinner, useToast } from "./ui";
import { ariaKeys, useCommands, useShortcut, withKeys } from "../lib/keys";

type Suggestion = { insert: string; label: string; note?: string };

// What is being typed at the cursor: "/command" at the start or "@file".
function trigger(text: string, at: number): { kind: "/" | "@"; query: string; from: number } | null {
  const before = text.slice(0, at);
  const cmd = /^\/(\S*)$/.exec(before);
  if (cmd) return { kind: "/", query: cmd[1], from: 0 };
  const file = /(?:^|\s)@(\S*)$/.exec(before);
  return file ? { kind: "@", query: file[1], from: at - file[1].length - 1 } : null;
}

// Messages that wait for the agent, or that a stopped turn left behind.
function Queue({ id, queue, running, onEdit }: { id: string; queue: QueuedMessage[]; running: boolean; onEdit: (m: QueuedMessage) => Promise<void> }) {
  const qc = useQueryClient();
  const toast = useToast();
  const act = useMutation({
    mutationFn: ({ what, m }: { what: "edit" | "send" | "remove"; m: QueuedMessage }) =>
      what === "edit" ? onEdit(m) : what === "send" ? post(`/sessions/${id}/queue/${m.id}/send`) : del(`/sessions/${id}/queue/${m.id}`),
    onError: (e) => toast((e as Error).message, "error"),
    onSettled: () => qc.invalidateQueries({ queryKey: ["session", id] }),
  });
  return (
    <section className="mb-2 rounded-tile px-3 py-2 shadow-hairline" aria-label="Waiting messages" data-testid="queue">
      <h2 className="text-caption text-ink-soft">{running ? "Sent when the agent is done" : "Not sent yet"}</h2>
      <ul>
        {queue.map((m) => (
          <li key={m.id} className="flex flex-wrap items-center gap-x-2">
            <span className="min-w-0 flex-1 basis-40 truncate" title={m.text}>{m.text}{m.images && <span className="text-ink-soft"> {m.images.length === 1 ? "1 image" : `${m.images.length} images`}</span>}</span>
            <span className="-mr-2 flex">
              <Button size="sm" variant="ghost" disabled={act.isPending} onClick={() => act.mutate({ what: "edit", m })}>Edit</Button>
              <Button size="sm" variant="ghost" disabled={act.isPending} onClick={() => act.mutate({ what: "remove", m })}>Remove</Button>
              <Button size="sm" variant="ghost" disabled={act.isPending} onClick={() => act.mutate({ what: "send", m })}>{running ? "Stop and send" : "Send"}</Button>
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

export function Composer({ id, status, running, commands, queue, onStop, stopping, children }: {
  id: string;
  status?: string;
  running: boolean;
  commands: Command[];
  queue: QueuedMessage[];
  onStop: () => void;
  stopping: boolean;
  children?: ReactNode; // options, left of the button
}) {
  const qc = useQueryClient();
  const [text, setText] = useDraft(id, "");
  const img = useImages();
  const [at, setAt] = useState(0);
  const [pick, setPick] = useState(0);
  const [closed, setClosed] = useState(false);
  const box = useRef<HTMLTextAreaElement>(null);

  const send = useMutation({
    mutationFn: (m: { text: string; images: ImageData[] }) => post(`/sessions/${id}/prompt`, m),
    // Cleared at once, so that the next message can be typed meanwhile.
    onMutate: () => { setText(""); img.setImages([]); },
    onError: (_, m) => { setText((t) => t || m.text); img.setImages((l) => (l.length ? l : m.images)); },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["sessions"] });
      qc.invalidateQueries({ queryKey: ["session", id] });
    },
  });
  const starting = status === "starting" && !send.isPending;
  const submit = () => {
    const t = text.trim();
    if ((t || img.images.length) && !starting && !send.isPending) send.mutate({ text: t, images: img.images });
  };
  const edit = async (m: QueuedMessage) => {
    const images = await loadImages(id, m.images);
    await del(`/sessions/${id}/queue/${m.id}`); // fails if it was sent meanwhile
    setText((t) => [m.text, t].filter(Boolean).join("\n\n"));
    img.setImages((l) => [...images, ...l]);
    box.current?.focus();
  };
  const empty = !text.trim() && !img.images.length;
  const write = () => box.current?.focus();
  useShortcut("compose", write);
  useCommands([{ id: "compose", label: "Write a message", group: "Message", keys: "compose", run: write }]);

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
    <div className="mx-auto w-full max-w-3xl px-3 pt-2 pb-3 sm:px-5 sm:pb-4">
      <div className="relative">
        {(send.error || img.error) && <div className="mb-2"><ErrorText error={send.error ?? img.error} /></div>}
        {queue.length > 0 && !starting && <Queue id={id} queue={queue} running={running} onEdit={edit} />}
        {options.length > 0 && (
          <ul role="listbox" aria-label="Suggestions" className={cx(floatCls, "absolute bottom-full left-0 z-20 mb-1.5 w-full max-w-xl overflow-hidden p-1.5")}>
            {options.map((o, i) => (
              <li key={o.label} role="option" aria-selected={i === sel} className={cx("flex cursor-pointer gap-3 rounded-code px-2.5 py-1", i === sel ? "bg-fill-hover" : "hover:bg-fill")}
                onMouseDown={(e) => { e.preventDefault(); accept(o); }}>
                <span className="shrink-0 truncate font-mono text-code-small">{o.label}</span>
                <span className="truncate text-caption leading-4.5 text-ink-soft">{o.note}</span>
              </li>
            ))}
          </ul>
        )}
        <div className="rounded-card bg-raised p-2 shadow-float has-[textarea:focus-visible]:outline-1 has-[textarea:focus-visible]:-outline-offset-1 has-[textarea:focus-visible]:outline-ink-soft" {...img.drop}>
          <Attachments images={img.images} onRemove={img.remove} />
          <textarea
            ref={box}
            aria-label="Message"
            aria-keyshortcuts={ariaKeys("compose")}
            className="max-h-60 min-h-9 w-full resize-none px-2 py-1 text-prose outline-none"
            rows={Math.min(8, Math.max(1, text.split("\n").length))}
            placeholder={starting ? "Setting up…" : status === "ended" ? "Send a message to continue…" : running ? "Add a message for when the agent is done" : "Message the agent (@ file, / command)"}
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
                if (e.key === "Escape") { e.preventDefault(); setClosed(true); return; }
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
              // While the agent works, Escape stops it instead.
              if (e.key === "Escape" && !running && !starting) e.currentTarget.blur();
            }}
          />
          <div className="flex items-center gap-1">
            <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1"><AttachButton onFiles={img.add} />{children}</div>
            {(running || starting) && <Button size="sm" variant="secondary" onClick={onStop} busy={stopping} title={running ? withKeys("Stop the agent", "stop") : undefined}>Stop</Button>}
            {(!(running || starting) || (running && !empty)) && (
              <button type="button" aria-label={running ? "Send when the agent is done" : "Send"} onClick={submit} disabled={send.isPending || empty}
                className="grid size-7 shrink-0 place-items-center rounded-pill bg-ink text-on-ink transition duration-150 enabled:hover:opacity-88 enabled:active:scale-[0.94] disabled:opacity-35">
                {send.isPending ? <Spinner className="size-3.5" /> : (
                  <svg className="size-3.5" viewBox="0 0 14 14" fill="none" aria-hidden><path d="M7 11.5v-9M3.2 6.2 7 2.4l3.8 3.8" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" /></svg>
                )}
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
