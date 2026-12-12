import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";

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
    "inline-flex items-center justify-center gap-1.5 rounded-pill text-label whitespace-nowrap transition duration-150 enabled:active:scale-[0.97] disabled:opacity-45";
  const sizes = { sm: "h-7 px-3", md: "h-8 px-3.5" };
  const variants = {
    primary: "bg-ink text-on-ink enabled:hover:opacity-88",
    secondary: "bg-fill font-normal text-ink-medium enabled:hover:bg-fill-hover enabled:hover:text-ink",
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
type Tone = "neutral" | "live" | "busy" | "success" | "warning" | "danger";
const tones: Record<string, Tone> = {
  running: "live", starting: "busy", provisioning: "busy", creating: "busy", ok: "success",
  waiting_permission: "warning", error: "danger", unreachable: "danger",
};

export function Badge({ status, tone = tones[status] ?? "neutral", children }: { status: string; tone?: Tone; children?: ReactNode }) {
  const pill = { neutral: "", live: "", busy: "", success: "bg-success-tint text-success-text", warning: "bg-warning-tint text-warning-text", danger: "bg-danger-tint text-danger-text" }[tone];
  return (
    <span className={cx("inline-flex shrink-0 items-center gap-1.5 rounded-pill px-2.25 py-0.75 text-caption leading-3.5 whitespace-nowrap", pill || "bg-fill text-ink-medium")}>
      {tone !== "neutral" && tone !== "success" && (
        <span className={cx("size-1.25 rounded-full", tone === "live" || tone === "busy" ? "bg-live" : "bg-current", tone === "busy" && "animate-live")} />
      )}
      {children ?? status.charAt(0).toUpperCase() + status.slice(1)}
    </span>
  );
}

// A rounded surface of the shell. The gap to the next one separates them.
export function Panel({ className, children, ...rest }: React.HTMLAttributes<HTMLDivElement>) {
  return <div className={cx("min-w-0 rounded-card bg-ground", className)} {...rest}>{children}</div>;
}

export function Card({ className, children }: { className?: string; children: ReactNode }) {
  return <div className={cx("rounded-tile bg-raised shadow-hairline", className)}>{children}</div>;
}

// A page other than a session: one scrolling panel.
export function Page({ title, subtitle, actions, children }: { title: string; subtitle?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <Panel className="h-full overflow-y-auto">
      <div className="mx-auto max-w-4xl px-5 py-7 sm:px-7">
        <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
          <div className="max-w-2xl min-w-0 flex-1 basis-72">
            <h1 className="text-lead">{title}</h1>
            {subtitle && <p className="mt-1 text-ink-soft">{subtitle}</p>}
          </div>
          {actions}
        </div>
        {children}
      </div>
    </Panel>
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

export const inputCls = "w-full rounded-tile bg-raised px-3 py-1.5 text-body text-ink shadow-hairline";

// A select that looks like a quiet pill.
export const pillSelectCls =
  "h-7 max-w-48 truncate rounded-pill bg-fill px-2.5 text-caption text-ink-medium transition-colors duration-150 enabled:hover:bg-fill-hover enabled:hover:text-ink disabled:opacity-60";

export const floatCls = "rounded-card bg-raised text-ink shadow-float";

// A button that opens a floating panel. It closes on Escape, on a click
// elsewhere and when its content calls close().
export function Popover({ button, label, buttonClass, panelClass, title, disabled, testId, children }: {
  button: ReactNode;
  label?: string;
  buttonClass?: string;
  panelClass: string; // position and size
  title?: string;
  disabled?: boolean;
  testId?: string;
  children: (close: () => void) => ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    const away = (e: MouseEvent) => !root.current?.contains(e.target as Node) && setOpen(false);
    document.addEventListener("mousedown", away);
    return () => document.removeEventListener("mousedown", away);
  }, [open]);
  return (
    <div ref={root} className="relative min-w-0" data-testid={testId}
      onKeyDown={(e) => {
        if (e.key !== "Escape" || !open) return;
        e.preventDefault();
        setOpen(false);
        trigger.current?.focus();
      }}>
      <button ref={trigger} type="button" aria-label={label} aria-expanded={open} title={title} disabled={disabled} className={buttonClass} onClick={() => setOpen(!open)}>{button}</button>
      {open && <div className={cx(floatCls, "absolute z-30", panelClass)}>{children(() => setOpen(false))}</div>}
    </div>
  );
}

export const menuItemCls = "flex w-full items-center gap-2 rounded-code px-2.5 py-1.5 text-left text-body transition-colors duration-150 hover:bg-fill disabled:opacity-45";

export function CopyButton({ text, label = "Copy", className }: { text: () => string; label?: string; className?: string }) {
  const [done, setDone] = useState(false);
  const toast = useToast();
  return (
    <button type="button" aria-label={label} className={cx("inline-flex h-6 items-center rounded-pill px-2 text-caption transition duration-150", className)}
      onClick={() => navigator.clipboard.writeText(text()).then(
        () => { setDone(true); setTimeout(() => setDone(false), 1500); },
        () => toast("The browser did not allow copying.", "error"),
      )}>
      {done ? "Copied" : "Copy"}
    </button>
  );
}

// Something the user should know before going on.
export function Caution({ children, ...rest }: React.HTMLAttributes<HTMLDivElement>) {
  return <div className="rounded-tile bg-warning-tint px-3 py-2 text-warning-text" {...rest}>{children}</div>;
}

export function Modal({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", k);
    return () => window.removeEventListener("keydown", k);
  }, [onClose]);
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-scrim p-4" onMouseDown={onClose}>
      <div role="dialog" aria-modal="true" aria-label={title} className={cx(floatCls, "max-h-full w-full max-w-md overflow-y-auto p-5")} onMouseDown={(e) => e.stopPropagation()}>
        <div className="mb-4 flex items-center justify-between gap-3">
          <h2 className="text-title">{title}</h2>
          <IconButton label="Close" onClick={onClose}><CloseIcon /></IconButton>
        </div>
        {children}
      </div>
    </div>
  );
}

export function IconButton({ label, className, children, ...rest }: React.ButtonHTMLAttributes<HTMLButtonElement> & { label: string }) {
  return (
    <button type="button" aria-label={label} className={cx("grid size-7 shrink-0 place-items-center rounded-pill text-ink-soft transition-colors duration-150 enabled:hover:bg-fill enabled:hover:text-ink disabled:opacity-45", className)} {...rest}>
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
    <div className="max-w-xl py-4">
      <p className="text-lead">{title} <span className="text-ink-soft">{children}</span></p>
      {action && <div className="mt-5">{action}</div>}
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
