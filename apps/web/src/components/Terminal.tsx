import { useEffect, useRef, useState } from "react";
import { Terminal as XTerm } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { terminalURL } from "../lib/api";
import { onThemeChange, terminalTheme } from "../lib/theme";
import { Button } from "./ui";

// A browser terminal over cotd's WebSocket PTY bridge.
export function Terminal({ kind, name, root }: { kind: "sessions" | "templates"; name: string; root?: boolean }) {
  const el = useRef<HTMLDivElement>(null);
  const [state, setState] = useState<"connecting" | "open" | "closed">("connecting");
  const [reason, setReason] = useState("");
  const [gen, setGen] = useState(0);

  useEffect(() => {
    const term = new XTerm({
      cursorBlink: true,
      fontFamily: "ui-monospace, monospace",
      fontSize: 13,
      lineHeight: 1.3,
      theme: terminalTheme(),
      scrollback: 5000,
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(el.current!);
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
    ws.onmessage = (e) => {
      if (e.data instanceof ArrayBuffer) term.write(new Uint8Array(e.data));
      else term.write(e.data);
    };
    ws.onclose = (e) => {
      setState("closed");
      setReason(e.reason || (e.code === 1006 ? "connection lost" : ""));
      term.write("\r\n\x1b[2m[session closed]\x1b[0m\r\n");
    };
    const data = term.onData((d) => ws.readyState === WebSocket.OPEN && ws.send(enc.encode(d)));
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

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center justify-between min-h-10 px-4 py-1.5 text-caption text-ink-soft">
        <span>
          {state === "open" ? (
            <><span className="text-live" aria-hidden>●</span> connected</>
          ) : state === "connecting" ? (
            "connecting…"
          ) : (
            <span>disconnected{reason ? ` (${reason})` : ""}</span>
          )}
          <span className="ml-3">
            {root ? "root" : "dev"}{kind === "templates" && ` @ ${name}`}
          </span>
        </span>
        {state === "closed" && (
          <Button size="sm" onClick={() => setGen((g) => g + 1)}>
            Reconnect
          </Button>
        )}
      </div>
      <div className="mx-1.5 mb-1.5 min-h-0 flex-1 overflow-hidden rounded-tile bg-terminal shadow-machine" ref={el} data-testid="terminal" />
    </div>
  );
}
