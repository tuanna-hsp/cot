import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { ariaKeys, dialogOpen, keyCaps, keyText, shortcuts, tip as tipProps, useShortcut, type ShortcutId } from "../lib/keys";

export function cx(...c: (string | false | null | undefined)[]) {
  return c.filter(Boolean).join(" ");
}

type BtnProps = React.ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: "primary" | "secondary" | "ghost" | "danger";
  size?: "sm" | "md";
  busy?: boolean;
};

export function Button({ variant = "secondary", size = "md", busy, className, children, disabled, ...rest }: BtnProps) {
  const base =
    "inline-flex items-center justify-center gap-1.5 rounded-control text-label whitespace-nowrap transition duration-150 enabled:active:scale-[0.97] disabled:opacity-45";
  const sizes = { sm: "h-7 px-2.5", md: "h-8 px-3" };
  const variants = {
    primary: "bg-action text-on-action enabled:hover:opacity-90",
    secondary: "bg-raised font-medium text-ink shadow-edge enabled:hover:bg-fill",
    ghost: "font-normal text-ink-soft enabled:hover:bg-fill enabled:hover:text-ink",
    danger: "bg-danger-text text-on-ink enabled:hover:opacity-88",
  };
  return (
    <button className={cx(base, sizes[size], variants[variant], className)} disabled={disabled || busy} {...rest}>
      {busy && <Spinner className="size-3.5" />}
      {children}
    </button>
  );
}

// The round button that sends a message.
export const sendCls = "grid size-8 shrink-0 place-items-center rounded-pill bg-action text-on-action transition duration-150 enabled:hover:opacity-90 enabled:active:scale-[0.94] disabled:bg-fill-hover disabled:text-ink-soft";

export function SendIcon() {
  return <svg className="size-3.5" viewBox="0 0 14 14" fill="none" aria-hidden><path d="M7 11.5v-9M3.2 6.2 7 2.4l3.8 3.8" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" /></svg>;
}

export function Spinner({ className }: { className?: string }) {
  return (
    <svg className={cx("animate-spin", className ?? "size-4")} viewBox="0 0 24 24" fill="none" aria-hidden>
      <circle cx="12" cy="12" r="9" stroke="currentColor" strokeOpacity="0.25" strokeWidth="2.5" />
      <path d="M21 12a9 9 0 0 0-9-9" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" />
    </svg>
  );
}

export function Chevron({ open, className }: { open: boolean; className?: string }) {
  return (
    <svg className={cx("size-3 shrink-0 transition-transform duration-240 ease-slide", open && "rotate-90", className)} viewBox="0 0 12 12" fill="none" aria-hidden>
      <path d="M4.5 2.5 8 6l-3.5 3.5" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function CloseIcon() {
  return (
    <svg className="size-3" viewBox="0 0 12 12" fill="none" aria-hidden>
      <path d="m2.5 2.5 7 7m0-7-7 7" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
  );
}

// Color means status only: see DESIGN.md.
type Tone = "neutral" | "live" | "busy" | "success" | "warning" | "danger" | "merged";
const tones: Record<string, Tone> = {
  running: "live", starting: "busy", provisioning: "busy", creating: "busy", ok: "success",
  waiting_permission: "warning", error: "danger", unreachable: "danger",
};

export function Badge({ status, tone = tones[status] ?? "neutral", children }: { status: string; tone?: Tone; children?: ReactNode }) {
  const pill = { neutral: "", live: "", busy: "", success: "bg-success-tint text-success-text", warning: "bg-warning-tint text-warning-text", danger: "bg-danger-tint text-danger-text", merged: "bg-merged-tint text-merged-text" }[tone];
  return (
    <span className={cx("inline-flex shrink-0 items-center gap-1.5 rounded-pill px-2.25 py-0.75 text-caption leading-3.5 whitespace-nowrap", pill || "bg-fill text-ink-medium")}>
      {tone !== "neutral" && tone !== "success" && tone !== "merged" && (
        <span className={cx("size-1.25 rounded-full", tone === "live" || tone === "busy" ? "bg-live" : "bg-current", tone === "busy" && "animate-live")} />
      )}
      {children ?? status.charAt(0).toUpperCase() + status.slice(1)}
    </span>
  );
}

// A finished session: a shape of its own, so that it is not mistaken for the
// dot of one that works.
export function DoneMark() {
  return (
    <svg className="size-3 shrink-0 text-success-text" viewBox="0 0 12 12" fill="none" role="img" aria-label="Finished">
      <path d="m2.2 6.4 2.6 2.6 5-6" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

// Text with `code` in backticks, as in hints from the server.
export function Inline({ text }: { text: string }) {
  return <>{text.split("`").map((t, i) => (i % 2 ? <code key={i} className="rounded-[4px] bg-fill px-1 py-px font-mono text-code-small text-ink-medium">{t}</code> : t))}</>;
}

// A surface that stands alone on the page.
export function Panel({ className, children, ...rest }: React.HTMLAttributes<HTMLDivElement>) {
  return <div className={cx("min-w-0 rounded-card bg-raised shadow-hairline", className)} {...rest}>{children}</div>;
}

export function Card({ className, children }: { className?: string; children: ReactNode }) {
  return <div className={cx("rounded-tile bg-raised shadow-hairline", className)}>{children}</div>;
}

// The row at the top of the main pane: a session's header, a shell's. It moves
// the Mac app's window, and leaves room for the corner's buttons.
export const barCls = "flex min-h-13 shrink-0 flex-wrap items-center gap-x-3 gap-y-1 py-2 pr-3 pl-4 md:railless:pl-[84px] md:edge:pl-[158px]";

// A page other than a session: it scrolls on the canvas.
export function Page({ title, subtitle, actions, children }: { title: string; subtitle?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-4xl px-5 py-7 sm:px-7 md:railless:pt-14">
        <div data-tauri-drag-region="deep" className="mb-6 flex flex-wrap items-start justify-between gap-4">
          <div className="max-w-2xl min-w-0 flex-1 basis-72">
            <h1 className="text-heading">{title}</h1>
            {subtitle && <p className="mt-1 text-ink-soft">{subtitle}</p>}
          </div>
          {actions}
        </div>
        {children}
      </div>
    </div>
  );
}

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <label className="block">
      <span className="mb-1.5 block text-label">{label}</span>
      {children}
      {hint && <span className="mt-1.5 block text-caption text-ink-soft">{hint}</span>}
    </label>
  );
}

// Form fields have the shape of buttons.
export const inputCls = "w-full rounded-control bg-raised px-3 py-1.5 text-body text-ink shadow-edge";
export const textareaCls = "block w-full rounded-control bg-raised px-3 py-2 text-body text-ink shadow-edge";

// A select that looks like a button.
// As wide as the chosen option, not the longest one.
const pillBase = "h-7 max-w-48 truncate rounded-control px-2.5 [field-sizing:content] text-caption text-ink transition-colors duration-150 enabled:hover:bg-fill disabled:opacity-60";
// Outlined, like a secondary button.
export const pillSelectCls = cx(pillBase, "bg-raised shadow-edge");
// Inside a box that has its own edge, such as the composer: text and a chevron.
export const quietSelectCls = cx(pillBase, "bg-transparent");
export const quietPillCls = "flex h-7 max-w-full items-center gap-1.5 rounded-control px-2.5 text-caption text-ink transition-colors duration-150 enabled:hover:bg-fill disabled:opacity-60";

export const floatCls = "rounded-card bg-raised text-ink shadow-float";

// A button that opens a floating panel. It closes on Escape, on a click
// elsewhere and when its content calls close(). The arrow keys move between
// its buttons; opened from the keyboard, the chosen one, or else the first,
// has the focus.
export function Popover({ button, label, buttonClass, panelClass, tip, disabled, testId, shortcut, children }: {
  button: ReactNode;
  label?: string;
  buttonClass?: string;
  panelClass: string; // position and size
  tip?: string; // the tooltip, with the shortcut's keys
  disabled?: boolean;
  testId?: string;
  shortcut?: ShortcutId; // opens and closes it
  children: (close: () => void) => ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const byKey = useRef(false);
  useEffect(() => {
    if (!open) return;
    const away = (e: MouseEvent) => !root.current?.contains(e.target as Node) && setOpen(false);
    // Also when the focus is no longer inside, as when its button got disabled.
    const esc = (e: KeyboardEvent) => e.key === "Escape" && !e.defaultPrevented && !dialogOpen() && (e.preventDefault(), setOpen(false));
    document.addEventListener("mousedown", away);
    document.addEventListener("keydown", esc);
    return () => { document.removeEventListener("mousedown", away); document.removeEventListener("keydown", esc); };
  }, [open]);
  const items = () => [...(panel.current?.querySelectorAll<HTMLElement>("button:not(:disabled), a[href]") ?? [])];
  useEffect(() => {
    if (!open || !byKey.current) return;
    byKey.current = false;
    (panel.current?.querySelector<HTMLElement>("[aria-checked=true]:not(:disabled)") ?? items()[0])?.focus();
  }, [open]);
  const close = () => { setOpen(false); trigger.current?.focus(); };
  // Its button may sit anywhere in a row that wraps: keep the panel in the window.
  useLayoutEffect(() => {
    const p = panel.current;
    if (!open || !p) return;
    const r = p.getBoundingClientRect();
    const by = r.right > innerWidth - 8 ? Math.max(8 - r.left, innerWidth - 8 - r.right) : Math.max(0, 8 - r.left);
    if (by) p.style.translate = `${by}px`;
  }, [open]);
  useShortcut(shortcut ?? "model", () => {
    if (open) close();
    else { byKey.current = true; setOpen(true); }
  }, !!shortcut && !disabled);
  return (
    // Its menu opens inside headers that move the Mac app's window.
    <div ref={root} className="relative min-w-0" data-testid={testId} data-tauri-drag-region="false"
      onKeyDown={(e) => {
        if (!open) return;
        if (e.key === "Escape") { e.preventDefault(); close(); return; }
        const t = e.target as HTMLElement;
        if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key) || t.matches("select, input, textarea")) return;
        const list = items();
        if (!list.length) return;
        e.preventDefault();
        const at = list.indexOf(t);
        const next = e.key === "Home" ? 0 : e.key === "End" ? list.length - 1
          : at < 0 ? (e.key === "ArrowDown" ? 0 : list.length - 1)
          : (at + (e.key === "ArrowDown" ? 1 : list.length - 1)) % list.length;
        list[next].focus();
      }}>
      <button ref={trigger} type="button" aria-label={label} aria-expanded={open} disabled={disabled} className={buttonClass}
        aria-keyshortcuts={shortcut && ariaKeys(shortcut)} {...((tip || shortcut) && !open && tipProps(tip ?? "", shortcut))}
        // e.detail is 0 for Enter and Space.
        onClick={(e) => { byKey.current = e.detail === 0; setOpen(!open); }}>{button}</button>
      {open && <div ref={panel} className={cx(floatCls, "absolute z-30", panelClass)}>{children(close)}</div>}
    </div>
  );
}

// One tooltip for the whole page: controls ask for it with tip() from
// lib/keys, which adds the keys of their shortcut. It shows after a short
// rest of the pointer, at once while another one is shown, and at once for
// keyboard focus. It floats above everything, so no panel cuts it off.
const REST = 500; // ms
const WARM = 400; // ms after one hides, the next shows at once

export function Tooltips() {
  const [at, setAt] = useState<HTMLElement | null>(null);
  const box = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);
  useEffect(() => {
    let timer = 0;
    let warmUntil = 0;
    let shown: HTMLElement | null = null;
    const set = (el: HTMLElement | null) => {
      if (shown && !el) warmUntil = performance.now() + WARM;
      shown = el;
      setAt(el);
    };
    const target = (e: Event) => (e.target instanceof Element ? e.target.closest<HTMLElement>("[data-tip]") : null);
    const usable = (el: HTMLElement) => !el.closest("dialog") && !dialogOpen();
    const over = (e: PointerEvent) => {
      if (e.pointerType === "touch") return;
      const el = target(e);
      if (el === shown) return;
      clearTimeout(timer);
      if (!el || !usable(el)) return set(null);
      if (performance.now() < warmUntil || shown) set(el);
      else { set(null); timer = window.setTimeout(() => set(el), REST); }
    };
    const focus = (e: FocusEvent) => {
      const el = target(e);
      clearTimeout(timer);
      // Not for fields, which a click also gives :focus-visible.
      set(el && usable(el) && el.matches(":focus-visible") && !el.matches("input, textarea, select") ? el : null);
    };
    const hide = () => { clearTimeout(timer); set(null); };
    document.addEventListener("pointerover", over);
    document.addEventListener("focusin", focus);
    document.addEventListener("focusout", hide);
    document.addEventListener("pointerdown", hide, true);
    document.addEventListener("keydown", hide, true);
    window.addEventListener("scroll", hide, true);
    window.addEventListener("blur", hide);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("pointerover", over);
      document.removeEventListener("focusin", focus);
      document.removeEventListener("focusout", hide);
      document.removeEventListener("pointerdown", hide, true);
      document.removeEventListener("keydown", hide, true);
      window.removeEventListener("scroll", hide, true);
      window.removeEventListener("blur", hide);
    };
  }, []);
  // Below the control, or above it where there is no room; always inside the window.
  useLayoutEffect(() => {
    if (!at || !box.current) return setPos(null);
    const r = at.getBoundingClientRect();
    const b = box.current.getBoundingClientRect();
    const gap = 6;
    const margin = 8;
    const below = r.bottom + gap + b.height + margin <= innerHeight;
    const left = Math.min(Math.max(margin, r.left + r.width / 2 - b.width / 2), innerWidth - b.width - margin);
    setPos({ left, top: below ? r.bottom + gap : r.top - gap - b.height });
  }, [at]);
  // It may go away under the tooltip, as a panel does that the key closed.
  useEffect(() => {
    if (!at) return;
    const t = setInterval(() => !at.isConnected && setAt(null), 250);
    return () => clearInterval(t);
  }, [at]);
  if (!at) return null;
  const keys = at.dataset.tipKeys as ShortcutId | undefined;
  // A label the control already shows is not repeated: only its keys are.
  const label = at.dataset.tip && at.dataset.tip !== at.innerText.trim() ? at.dataset.tip : "";
  const withKeys = !!keys && !!shortcuts[keys];
  if (!label && !withKeys) return null;
  return createPortal(
    <div ref={box} role="tooltip" aria-hidden
      className={cx(floatCls, "pointer-events-none fixed z-[70] flex max-w-72 items-center gap-2.5 rounded-code! px-2.5 py-1.5 text-caption", !pos && "invisible")}
      style={pos ?? { left: 0, top: 0 }}>
      {label && <span>{label}</span>}
      {withKeys && <span className="shrink-0 tracking-wider whitespace-nowrap text-ink-soft">{keyText(keys)}</span>}
    </div>,
    document.body,
  );
}

// Keys as they are printed on the keyboard.
export function Kbd({ keys, className }: { keys: string; className?: string }) {
  return (
    <span className={cx("inline-flex items-center gap-1", className)}>
      {keyCaps(keys).map((step, i) => (
        <span key={i} className="inline-flex items-center gap-1">
          {i > 0 && <span className="text-caption text-ink-soft">then</span>}
          {step.map((k, j) => <kbd key={j} className="inline-grid h-5 min-w-5 place-items-center rounded-[5px] bg-fill px-1 font-sans text-caption text-ink-medium shadow-hairline">{k}</kbd>)}
        </span>
      ))}
    </span>
  );
}

export const menuItemCls = "flex w-full items-center gap-2 rounded-code px-2.5 py-1.5 text-left text-body transition-colors duration-150 hover:bg-fill disabled:opacity-45";

export function CopyButton({ text, label = "Copy", className }: { text: () => string; label?: string; className?: string }) {
  const [done, setDone] = useState(false);
  const toast = useToast();
  return (
    <button type="button" aria-label={label} className={cx("inline-flex h-6 items-center rounded-control px-2 text-caption transition duration-150", className)}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text()); // missing on plain http
          setDone(true);
          setTimeout(() => setDone(false), 1500);
        } catch {
          toast(window.isSecureContext ? "The browser did not allow copying." : "Copying needs https or localhost.", "error");
        }
      }}>
      {done ? "Copied" : "Copy"}
    </button>
  );
}

// Something the user should know before going on.
export function Caution({ children, ...rest }: React.HTMLAttributes<HTMLDivElement>) {
  return <div className="rounded-tile bg-warning-tint px-3 py-2 whitespace-pre-line text-warning-text [overflow-wrap:anywhere]" {...rest}>{children}</div>;
}

// A native dialog: it keeps the keyboard inside and the page behind it inert.
// data-autofocus marks what gets the focus, else it is the first field.
export function Modal({ title, onClose, children, wide }: { title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const d = ref.current!;
    const before = document.activeElement as HTMLElement | null;
    d.showModal();
    (d.querySelector<HTMLElement>("[data-autofocus]") ?? d.querySelector<HTMLElement>("input, textarea, select") ?? d).focus();
    return () => { d.close(); before?.focus(); };
  }, []);
  return (
    <dialog ref={ref} aria-modal="true" aria-label={title} tabIndex={-1}
      className={cx(floatCls, "m-auto max-h-[calc(100%-2rem)] w-[calc(100%-2rem)] overflow-y-auto", wide ? "max-w-4xl" : "max-w-md", "p-5 outline-none backdrop:bg-scrim")}
      onCancel={(e) => { e.preventDefault(); onClose(); }}
      onMouseDown={(e) => {
        if (e.target !== e.currentTarget) return;
        const r = e.currentTarget.getBoundingClientRect(); // its padding is not the backdrop
        if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) onClose();
      }}>
      <div className="mb-4 flex items-center justify-between gap-3">
        <h2 className="text-title">{title}</h2>
        <IconButton label="Close" onClick={onClose}><CloseIcon /></IconButton>
      </div>
      {children}
    </dialog>
  );
}

// Asks before something that cannot be undone. An error stays in the dialog.
export function ConfirmModal({ title, children, action, run, onClose }: { title: string; children: ReactNode; action: string; run: () => Promise<unknown>; onClose: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  return (
    <Modal title={title} onClose={onClose}>
      <div className="space-y-4">
        <p>{children}</p>
        <ErrorText error={error} />
        <div className="flex justify-end gap-2">
          <Button variant="ghost" data-autofocus onClick={onClose}>Cancel</Button>
          <Button variant="danger" busy={busy} onClick={() => { setBusy(true); run().then(onClose, (e) => { setError(e); setBusy(false); }); }}>{action}</Button>
        </div>
      </div>
    </Modal>
  );
}

// Only an icon: its label is its tooltip, unless tip says more.
export function IconButton({ label, tip, keys, className, children, ...rest }: React.ButtonHTMLAttributes<HTMLButtonElement> & { label: string; tip?: string; keys?: ShortcutId }) {
  return (
    <button type="button" aria-label={label} {...tipProps(tip ?? label, keys)} className={cx("grid size-7 shrink-0 place-items-center rounded-control text-ink-soft transition-colors duration-150 enabled:hover:bg-fill enabled:hover:text-ink disabled:opacity-45", className)} {...rest}>
      {children}
    </button>
  );
}

export function ErrorText({ error }: { error: unknown }) {
  if (!error) return null;
  const msg = error instanceof Error ? error.message : String(error);
  return <p role="alert" className="rounded-tile bg-danger-tint px-3 py-2 whitespace-pre-wrap text-danger-text">{msg}</p>;
}

// Two-tone: what is the case, then what to do about it.
export function Empty({ title, children, action }: { title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="max-w-xl py-2">
      <p>{title} <span className="text-ink-soft">{children}</span></p>
      {action && <div className="mt-3">{action}</div>}
    </div>
  );
}

export function timeAgo(ts: string) {
  const d = (Date.now() - new Date(ts).getTime()) / 1000;
  if (d < 60) return "just now";
  if (d < 3600) return `${Math.floor(d / 60)}m ago`;
  if (d < 86400) return `${Math.floor(d / 3600)}h ago`;
  return `${Math.floor(d / 86400)}d ago`;
}

// Toasts
type Toast = { id: number; text: string; kind: "info" | "error" };
const ToastCtx = createContext<(text: string, kind?: Toast["kind"]) => void>(() => {});
export const useToast = () => useContext(ToastCtx);

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const push = useCallback((text: string, kind: Toast["kind"] = "info") => {
    const id = Date.now() + Math.random();
    setToasts((t) => [...t, { id, text, kind }]);
    setTimeout(() => setToasts((t) => t.filter((x) => x.id !== id)), kind === "error" ? 7000 : 3500);
  }, []);
  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div role="status" className="pointer-events-none fixed bottom-4 right-4 z-[60] flex w-96 max-w-[calc(100vw-2rem)] flex-col gap-2">
        {toasts.map((t) => (
          <div
            key={t.id}
            className={cx(
              floatCls, "pointer-events-auto px-4 py-3 whitespace-pre-wrap", t.kind === "error" && "text-danger-text",
            )}
          >
            {t.text}
          </div>
        ))}
      </div>
    </ToastCtx.Provider>
  );
}
