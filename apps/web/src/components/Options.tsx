import type { ConfigOption, Mode, Usage } from "../lib/api";
import { cx } from "./ui";

// Model, effort, mode: whatever the agent offers.

const selectCls =
  "max-w-44 truncate rounded-md border border-transparent bg-transparent px-1.5 py-1 text-xs text-slate-300 hover:border-slate-700 hover:bg-slate-800 focus:border-sky-500 focus:outline-none disabled:opacity-60 [&>option]:bg-slate-900 [&>optgroup]:bg-slate-900";

// Config options without the mode, which has its own control.
export const choosable = (config?: ConfigOption[]) =>
  (config ?? []).filter((o) => o.type === "select" && o.category !== "mode" && o.id !== "mode");

type Choice = { value: string; name: string; description?: string };

function flat(o: ConfigOption): Choice[] {
  return (o.options ?? []).flatMap((x) => ("options" in x ? x.options : [x]));
}

export function OptionSelects({ config, values, modes, mode, disabled, onConfig, onMode }: {
  config?: ConfigOption[];
  values?: Record<string, string>; // overrides current values
  modes?: Mode[];
  mode?: string;
  disabled?: boolean;
  onConfig: (id: string, value: string) => void;
  onMode: (id: string) => void;
}) {
  return (
    <>
      {modes && modes.length > 0 && (
        <select aria-label="Mode" className={selectCls} disabled={disabled} value={mode} onChange={(e) => onMode(e.target.value)} title="Permission mode">
          {modes.map((m) => <option key={m.id} value={m.id} title={m.description}>{m.name}</option>)}
        </select>
      )}
      {choosable(config).map((o) => {
        const value = values?.[o.id] ?? o.currentValue;
        const choices = flat(o);
        // "Default" or "On" says nothing without the option's name.
        const label = (c: Choice) => (o.category === "model" ? c.name : `${o.name}: ${c.name}`);
        return (
          <select key={o.id} aria-label={o.name} className={selectCls} disabled={disabled} value={value} onChange={(e) => onConfig(o.id, e.target.value)}
            title={[o.name, choices.find((c) => c.value === value)?.description].filter(Boolean).join(": ")}>
            {choices.some((c) => c.value === value) || <option value={value}>{value}</option>}
            {choices.map((c) => <option key={c.value} value={c.value} title={c.description}>{label(c)}</option>)}
          </select>
        );
      })}
    </>
  );
}

const tokens = (n: number) => (n >= 1e6 ? `${+(n / 1e6).toFixed(1)}M` : n >= 1000 ? `${Math.round(n / 1000)}k` : String(n));

// How full the agent's context window is, with a way to free it.
export function ContextMeter({ usage, onCompact, busy }: { usage?: Usage | null; onCompact?: () => void; busy?: boolean }) {
  if (!usage?.size) return null;
  const part = Math.min(1, usage.used / usage.size);
  const pct = Math.round(part * 100);
  const color = part > 0.85 ? "text-rose-400" : part > 0.65 ? "text-amber-400" : "text-sky-400";
  const r = 7;
  const len = 2 * Math.PI * r;
  return (
    <details className="group relative" data-testid="context">
      <summary className="flex cursor-pointer list-none items-center gap-1.5 rounded-md px-1.5 py-1 text-xs text-slate-400 hover:bg-slate-800" aria-label={`Context ${pct}% used`}>
        <svg viewBox="0 0 18 18" className={cx("size-4 -rotate-90", color)} aria-hidden>
          <circle cx="9" cy="9" r={r} fill="none" stroke="currentColor" strokeOpacity="0.2" strokeWidth="2.5" />
          <circle cx="9" cy="9" r={r} fill="none" stroke="currentColor" strokeWidth="2.5" strokeDasharray={`${part * len} ${len}`} />
        </svg>
        {pct}%
      </summary>
      <div className="absolute bottom-full right-0 z-20 mb-2 w-64 rounded-lg border border-slate-700 bg-slate-900 p-3 text-xs text-slate-300 shadow-xl">
        <p className="font-medium text-slate-100">{tokens(usage.used)} of {tokens(usage.size)} tokens in context</p>
        <p className="mt-1 text-slate-400">When it fills up, the agent summarizes the conversation by itself. You can also do it now, for example before a new task.</p>
        {onCompact && (
          <button className="mt-2 rounded-md border border-slate-700 bg-slate-800 px-2.5 py-1 font-medium text-slate-100 hover:bg-slate-700 disabled:opacity-50" disabled={busy}
            onClick={(e) => { e.currentTarget.closest("details")?.removeAttribute("open"); onCompact(); }}>
            Compact now
          </button>
        )}
      </div>
    </details>
  );
}
