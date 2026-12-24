import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { get, post, type Session } from "../lib/api";
import { parsePlace, placeOf, placeText, savedPlace, savePlace, type Place } from "../lib/preview";
import { PanelBar } from "./SidePanel";
import { Button, cx, ErrorText, IconButton, inputCls, Spinner } from "./ui";

const icon = { className: "size-3.5", viewBox: "0 0 16 16", fill: "none", stroke: "currentColor", strokeWidth: 1.4, strokeLinecap: "round", strokeLinejoin: "round", "aria-hidden": true } as const;

// Shows a web app that runs in the session. The app has an origin of its own,
// a port next to Cot's, so its code cannot reach Cot (see internal/preview).
export function PreviewPanel({ s }: { s: Session }) {
  const qc = useQueryClient();
  const frame = useRef<HTMLIFrameElement>(null);
  const [shown, setShown] = useState<{ origin: string; at: Place; port: number; gen: number } | null>(null);
  const [now, setNow] = useState<Place | null>(() => savedPlace(s.id)); // where the page went since
  const [back, setBack] = useState(false);
  const [text, setText] = useState(now ? placeText(now) : "");
  const [bad, setBad] = useState(false);

  // Asks for the port each time: Cot may have lent it to another app, and a
  // paused session has to resume.
  const open = useMutation({
    mutationFn: (at: Place) => post<{ port: number }>(`/sessions/${s.id}/preview`, { port: at.port }),
    onSuccess: ({ port }, at) => {
      qc.invalidateQueries({ queryKey: ["sessions"] });
      setBack(false);
      setShown((v) => ({ origin: `${location.protocol}//${location.hostname}:${port}`, at, port: at.port, gen: (v?.gen ?? 0) + 1 }));
    },
  });
  const go = (at: Place) => { setBad(false); setNow(at); setText(placeText(at)); savePlace(s.id, at); open.mutate(at); };
  const resume = useMutation({ mutationFn: () => post<Session>(`/sessions/${s.id}/resume`) });
  const start = () => (now ? go(now) : resume.mutate());
  useEffect(start, []); // eslint-disable-line react-hooks/exhaustive-deps

  const ports = useQuery({
    queryKey: ["ports", s.id], queryFn: () => get<number[]>(`/sessions/${s.id}/ports`),
    enabled: !now && resume.isSuccess, refetchInterval: 3000, retry: false, gcTime: 0,
  });

  // The page says where it is (preview.js).
  useEffect(() => {
    if (!shown) return;
    const on = (e: MessageEvent) => {
      if (e.source !== frame.current?.contentWindow || e.origin !== shown.origin || e.data?.cot !== "preview" || typeof e.data.path !== "string") return;
      const at = placeOf(e.data.path, shown.port);
      setNow(at);
      setBack(e.data.back === true);
      savePlace(s.id, at);
      if (document.activeElement?.getAttribute("aria-label") !== "Address") setText(placeText(at));
    };
    window.addEventListener("message", on);
    return () => window.removeEventListener("message", on);
  }, [shown, s.id]);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const at = parsePlace(text, now?.port);
    if (at) go(at);
    else setBad(true);
  };
  const close = () => { savePlace(s.id, null); setNow(null); setShown(null); setText(""); setBad(false); open.reset(); resume.mutate(); };
  // Outside the panel the same address works, for sign-ins that refuse frames.
  const outside = shown && now && shown.origin + (now.port === shown.port ? now.path : `/__cot/port/${now.port}${now.path}`);
  const error = open.error ?? (now ? null : resume.error ?? ports.error);
  return (
    <div className="flex h-full flex-col" data-testid="preview">
      <PanelBar title="Preview">
        {now && <Button size="sm" className="ml-auto" onClick={close}>Other app</Button>}
      </PanelBar>
      <form className="flex items-center gap-0.5 px-2 pb-1.5" onSubmit={submit}>
        <IconButton label="Back" disabled={!back} onClick={() => frame.current?.contentWindow?.postMessage({ cot: "back" }, shown!.origin)}>
          <svg {...icon}><path d="M13 8H3M7 4 3 8l4 4" /></svg>
        </IconButton>
        <IconButton label="Reload" disabled={!now || open.isPending} onClick={() => now && go(now)}>
          <svg {...icon}><path d="M13 8a5 5 0 1 1-1.5-3.5L13 6M13 3v3h-3" /></svg>
        </IconButton>
        <input aria-label="Address" aria-invalid={bad || undefined} placeholder="localhost:3000" autoCapitalize="off" autoCorrect="off" spellCheck={false}
          className={cx(inputCls, "mx-1 min-w-0 flex-1 py-1! font-mono text-code-small")} value={text}
          onChange={(e) => { setText(e.target.value); setBad(false); }} onFocus={(e) => e.target.select()} />
        <IconButton label="Open in a browser tab" disabled={!outside} onClick={() => outside && window.open(outside, "_blank", "noopener,noreferrer")}>
          <svg {...icon}><path d="M9 3h4v4M13 3 7.5 8.5M11 9.5V12a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1h2.5" /></svg>
        </IconButton>
      </form>
      {bad && <p role="alert" className="px-4 pb-2 text-caption text-danger-text">Enter an address in this session, such as localhost:3000. Other sites do not open here.</p>}
      {error ? (
        <div className="space-y-2 px-4 py-1.5"><ErrorText error={error} /><Button size="sm" onClick={() => { if (!now && resume.isSuccess) ports.refetch(); else start(); }}>Try again</Button></div>
      ) : shown && now ? (
        <div className="min-h-0 flex-1 border-t border-line">
        <iframe key={shown.gen} ref={frame} title="Preview of the app" src={shown.origin + shown.at.path} data-testid="preview-frame"
          // Everything an app needs, except moving Cot's own page.
          sandbox="allow-scripts allow-same-origin allow-forms allow-modals allow-popups allow-popups-to-escape-sandbox allow-downloads"
          allow="clipboard-write; fullscreen"
          // As in a browser tab, a page without colours is black on white.
          style={{ colorScheme: "light", background: "Canvas" }}
          className="block h-full w-full" />
        </div>
      ) : now || !ports.data ? (
        <p className="flex items-center gap-2 px-4 py-1.5 text-ink-soft"><Spinner /> {s.workspace_status === "running" ? "Looking for apps…" : "Opening the environment…"}</p>
      ) : ports.data.length === 0 ? (
        <p className="px-4 py-1.5">No app is running yet. <span className="text-ink-soft">Start one in the terminal, or ask the agent to. It shows here once it listens on a port.</span></p>
      ) : (
        <div className="min-h-0 flex-1 space-y-2 overflow-y-auto px-4 py-1.5">
          <p>Choose an app. <span className="text-ink-soft">These ports are open in the session; some may be databases or other services.</span></p>
          <div className="flex flex-wrap gap-2">
            {ports.data.map((p) => <Button key={p} size="sm" className="font-mono" onClick={() => go({ port: p, path: "/" })}>localhost:{p}</Button>)}
          </div>
        </div>
      )}
    </div>
  );
}
