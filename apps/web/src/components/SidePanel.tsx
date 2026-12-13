import { useEffect, useRef, useState, type ReactNode } from "react";

// The panel beside the chat. Its width is a share of the space, so that it
// suits every window, and is remembered. Where there is no room for both, it
// covers the chat. It floats over the page as a card; the gap before it is the
// handle.

const KEY = "cot.side-panel";
const HALF = 50;
const limit = (pct: number) => Math.min(75, Math.max(25, pct));

export function SidePanel({ children }: { children: ReactNode }) {
  const bar = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(() => limit(Number(localStorage.getItem(KEY)) || HALF));
  const change = (to: (pct: number) => number) => setWidth((w) => limit(to(w)));
  useEffect(() => localStorage.setItem(KEY, width.toFixed(1)), [width]);
  return (
    <>
      <div ref={bar} role="separator" aria-orientation="vertical" aria-label="Resize side panel" tabIndex={0}
        aria-valuenow={Math.round(width)} aria-valuemin={25} aria-valuemax={75} title="Drag to resize, double-click to reset"
        className="group relative hidden w-2 shrink-0 cursor-col-resize touch-none xl:block"
        onPointerDown={(e) => { if (e.button === 0) { e.preventDefault(); e.currentTarget.setPointerCapture(e.pointerId); } }}
        onPointerMove={(e) => {
          if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
          const box = bar.current!.parentElement!.getBoundingClientRect();
          const pct = ((box.right - e.clientX) / box.width) * 100;
          change(() => pct);
        }}
        onDoubleClick={() => change(() => HALF)}
        onKeyDown={(e) => {
          const step = e.key === "ArrowLeft" ? 2 : e.key === "ArrowRight" ? -2 : 0;
          if (step) { e.preventDefault(); change((w) => w + step); }
        }}>
        {/* Wider than the gap, to be easy to grab. */}
        <span className="absolute inset-y-0 -inset-x-1 z-10" />
        <span className="absolute top-1/2 left-1/2 h-8 w-0.75 -translate-1/2 rounded-pill bg-ink-soft opacity-0 transition-opacity duration-150 group-hover:opacity-100 group-active:opacity-100" />
      </div>
      <div data-side-panel className="mr-2 mb-2 ml-2 min-w-0 flex-1 overflow-hidden rounded-card bg-ground shadow-float xl:ml-0 xl:w-(--side) xl:flex-none xl:max-w-[calc(100%-22rem)] xl:min-w-80 xl:shrink-0" style={{ "--side": `${width}%` } as React.CSSProperties}>
        {children}
      </div>
    </>
  );
}
