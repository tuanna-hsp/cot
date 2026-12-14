import { useEffect, useRef, useState } from "react";
import { Terminal as XTerm } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { terminalURL, type TerminalKind } from "../lib/api";
import { onThemeChange, terminalTheme } from "../lib/theme";
import { Button } from "./ui";
import { PanelBar } from "./SidePanel";
import { forCot } from "../lib/keys";

// Links that programs print open in a new tab, web addresses only.
function openLink(_: MouseEvent, uri: string) {
  if (/^https?:\/\//i.test(uri)) window.open(uri, "_blank", "noopener,noreferrer");
}

// A browser terminal over cotd's WebSocket PTY bridge. The shell of a session
// keeps running when this closes; the next one continues it. A sign-in
// ("login") runs once; onExit gets its exit code.
// With a title it is a side panel, which says only what is wrong.
export function Terminal({ kind, name, root, title, onExit }: { kind: TerminalKind; name: string; root?: boolean; title?: string; onExit?: (code: number) => void }) {
  const el = useRef<HTMLDivElement>(null);
  const [state, setState] = useState<"connecting" | "open" | "closed">("connecting");
  const [reason, setReason] = useState("");
  const [gen, setGen] = useState(0);
  const onExitRef = useRef(onExit);
  onExitRef.current = onExit;

  useEffect(() => {
    const term = new XTerm({
      cursorBlink: true,
      fontFamily: "ui-monospace, monospace",
      fontSize: 13,
      lineHeight: 1.3,
      theme: terminalTheme(),
      scrollback: 5000,
      linkHandler: { activate: openLink, allowNonHttpProtocols: false },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.loadAddon(new WebLinksAddon(openLink));
    term.open(el.current!);
    // Cot's own keys go past the shell, to close the panel for example.
    term.attachCustomKeyEventHandler((e) => !forCot(e));
    fit.fit();
    // xterm measures the font once: set it when it is there.
    let gone = false;
    const font = '13px "JetBrains Mono"';
    Promise.all([document.fonts.load(font), document.fonts.load(`bold ${font}`)]).catch(() => {}).then(() => {
      if (gone) return;
      term.options.fontFamily = '"JetBrains Mono", ui-monospace, monospace';
      fit.fit();
    });
    const stopTheme = onThemeChange(() => { term.options.theme = terminalTheme(); });
    setState("connecting");
    const ws = new WebSocket(terminalURL(kind, name, term.cols, term.rows, root));
    ws.binaryType = "arraybuffer";
    const enc = new TextEncoder();
    ws.onopen = () => {
      setState("open");
      term.focus();
      ws.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
    };
    // A session's terminal first sends its earlier output. Programs may have
    // asked the terminal something in it: do not answer again.
    let live = kind !== "sessions";
    ws.onmessage = (e) => term.write(e.data instanceof ArrayBuffer ? new Uint8Array(e.data) : e.data, () => { live = true; });
    ws.onclose = (e) => {
      if (gone) return;
      setState("closed");
      setReason(e.reason || (e.code === 1006 ? "connection lost" : ""));
      const exit = /^exit (\d+)$/.exec(e.reason);
      if (exit) onExitRef.current?.(Number(exit[1]));
      term.write("\r\n\x1b[2m[terminal closed]\x1b[0m\r\n");
    };
    const data = term.onData((d) => live && ws.readyState === WebSocket.OPEN && ws.send(enc.encode(d)));
    const resize = term.onResize(({ cols, rows }) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: "resize", cols, rows }));
    });
    const ro = new ResizeObserver(() => {
      try {
        fit.fit();
      } catch {
        /* element hidden */
      }
    });
    ro.observe(el.current!);
    return () => {
      gone = true;
      stopTheme();
      ro.disconnect();
      data.dispose();
      resize.dispose();
      ws.close();
      term.dispose();
    };
  }, [kind, name, root, gen]);

  const status = state === "open" ? null : state === "connecting" ? "Connecting…" : `Disconnected${reason ? ` (${reason})` : ""}`;
  const again = state === "closed" && <Button size="sm" className="ml-auto" onClick={() => setGen((g) => g + 1)}>{kind === "login" ? "Start again" : reason.startsWith("exit") ? "New terminal" : "Reconnect"}</Button>;
  return (
    <div className="flex h-full flex-col">
      {title ? (
        <PanelBar title={title}>
          {status && <span className="text-caption text-ink-soft">{status}</span>}
          {again}
        </PanelBar>
      ) : (
        <div className="flex min-h-11 items-center gap-3 py-1.5 pr-2 pl-4 text-caption text-ink-soft">
          <span>
            {status ?? <><span className="text-live" aria-hidden>●</span> Connected</>}
            {kind !== "login" && <span className="ml-3">{root ? "root" : "dev"}{kind === "environments" && ` @ ${name}`}</span>}
          </span>
          {again}
        </div>
      )}
      <div className="mx-1.5 mb-1.5 min-h-0 flex-1 overflow-hidden rounded-tile bg-terminal shadow-machine" ref={el} data-testid="terminal" data-state={state} />
    </div>
  );
}
