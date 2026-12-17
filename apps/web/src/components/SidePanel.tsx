import { useEffect, useState, type ReactNode } from "react";
import { cx } from "./ui";

// The panel beside the chat. It is flat and takes the full height of the
// window, beside the session's header too; a line, which is also the handle,
// divides it from the chat. Its width is a share of the space, so that it
// suits every window, and is remembered. Where there is no room for both, it
// covers the chat.

const KEY = "cot.side-panel";
const HALF = 50;
const limit = (pct: number) => Math.min(75, Math.max(25, pct));

// The page lays the panel out, so the width lives there.
export function useSidePanelWidth() {
  const [width, setWidth] = useState(() => limit(Number(localStorage.getItem(KEY)) || HALF));
  useEffect(() => localStorage.setItem(KEY, width.toFixed(1)), [width]);
  return {
    width,
    change: (to: (pct: number) => number) => setWidth((w) => limit(to(w))),
    // A grid column: the share, wide enough for a panel's top row beside the
    // page's panel buttons over it, and leaving 22rem to the chat.
    column: `min(max(calc(var(--panel-buttons, 7rem) + 17rem), ${width.toFixed(1)}%), calc(100% - 22rem))`,
  };
}

export function SidePanel({ width, change, className, children }: {
  width: number;
  change: (to: (pct: number) => number) => void;
  className?: string;
  children: ReactNode;
}) {
  return (
    <section data-side-panel className={cx("relative min-h-0 min-w-0 bg-canvas xl:border-l xl:border-line", className)}>
      <div role="separator" aria-orientation="vertical" aria-label="Resize side panel" tabIndex={0}
        aria-valuenow={Math.round(width)} aria-valuemin={25} aria-valuemax={75} title="Drag to resize, double-click to reset"
        // Wider than the line, to be easy to grab.
        className="group absolute inset-y-0 -left-1.5 z-10 hidden w-3 cursor-col-resize touch-none xl:block"
        onPointerDown={(e) => { if (e.button === 0) { e.preventDefault(); e.currentTarget.setPointerCapture(e.pointerId); } }}
        onPointerMove={(e) => {
          if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
          const box = e.currentTarget.parentElement!.parentElement!.getBoundingClientRect();
          change(() => ((box.right - e.clientX) / box.width) * 100);
        }}
        onDoubleClick={() => change(() => HALF)}
        onKeyDown={(e) => {
          const step = e.key === "ArrowLeft" ? 2 : e.key === "ArrowRight" ? -2 : 0;
          if (step) { e.preventDefault(); change((w) => w + step); }
        }}>
        <span className="absolute top-1/2 left-1/2 h-8 w-0.75 -translate-1/2 rounded-pill bg-ink-soft opacity-0 transition-opacity duration-150 group-hover:opacity-100 group-focus-visible:opacity-100 group-active:opacity-100" />
      </div>
      {/* Lines its top row up with the header beside it. */}
      <div className="h-full xl:pt-1">{children}</div>
    </section>
  );
}

// The top row of a panel: its name, then its own controls. On wide screens it
// leaves room on the right for the page's panel buttons, which sit over it.
export function PanelBar({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="flex min-h-11 flex-nowrap items-center gap-2 py-1.5 pr-2 pl-4 whitespace-nowrap xl:pr-[calc(var(--panel-buttons,7rem)+1.25rem)]">
      <h2 className="min-w-0 truncate text-title">{title}</h2>
      {children}
    </div>
  );
}
