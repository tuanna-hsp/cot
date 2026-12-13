import type { ConfigOption, Mode, Usage } from "../lib/api";
import { Button, Chevron, cx, menuItemCls, pillSelectCls, Popover } from "./ui";
import { useCommands, withKeys } from "../lib/keys";

// Model, effort, mode: whatever the agent offers.

// Config options without the mode, which has its own control.
export const choosable = (config?: ConfigOption[]) =>
  (config ?? []).filter((o) => o.type === "select" && o.category !== "mode" && o.id !== "mode");

type Choice = { value: string; name: string; description?: string };

function flat(o: ConfigOption): Choice[] {
  return (o.options ?? []).flatMap((x) => ("options" in x ? x.options : [x]));
}

// "Default (recommended)" does not say which model it is; its description does.
function modelName({ name, value, choices }: { name: string; value: string; choices: Choice[] }) {
  const about = choices.find((c) => c.value === value)?.description?.split(" · ")[0];
  return /^default/i.test(name) && about && about.length <= 24 ? about : name;
}

// Some descriptions begin with the name shown right above them.
function aboutModel({ name, description }: Choice) {
  return description?.split(" · ").filter((part, i) => i > 0 || part.trim().toLowerCase() !== name.trim().toLowerCase()).join(" · ");
}

// The permission mode, and one button for the model and everything else.
export function OptionSelects({ config, values, modes, mode, disabled, onConfig, onMode }: {
  config?: ConfigOption[];
  values?: Record<string, string>; // overrides current values
  modes?: Mode[];
  mode?: string;
  disabled?: boolean;
  onConfig: (id: string, value: string) => void;
  onMode: (id: string) => void;
}) {
  const options = choosable(config).map((o) => {
    const value = values?.[o.id] ?? o.currentValue;
    const choices = flat(o);
    return { o, value, choices, name: choices.find((c) => c.value === value)?.name ?? value };
  });
  const model = options.find((x) => x.o.category === "model");
  const others = options.filter((x) => x !== model);
  // Only what differs from the usual: "Default" and "Off" say nothing.
  const summary = [model && modelName(model), ...others.filter((x) => !/^(default|off)$/i.test(x.name)).map((x) => (/^on$/i.test(x.name) ? x.o.name : x.name))].filter(Boolean).join(" · ") || "Options";
  // Every choice but the current one, model first.
  useCommands(disabled ? [] : [
    ...options.flatMap(({ o, value, choices }) => choices.filter((c) => c.value !== value).map((c) => ({
      id: `${o.id}=${c.value}`, label: `${o === model?.o ? "Model" : o.name}: ${c.name}`, group: "Options", run: () => onConfig(o.id, c.value),
    }))),
    ...(modes ?? []).filter((m) => m.id !== mode).map((m) => ({ id: `mode=${m.id}`, label: `Mode: ${m.name}`, group: "Options", run: () => onMode(m.id) })),
  ]);
  return (
    <>
      {modes && modes.length > 0 && (
        <select aria-label="Mode" className={pillSelectCls} disabled={disabled} value={mode} onChange={(e) => onMode(e.target.value)} title="Permission mode">
          {modes.map((m) => <option key={m.id} value={m.id} title={m.description}>{m.name}</option>)}
        </select>
      )}
      {options.length > 0 && (
        <Popover label={`Model and options: ${summary}`} title={withKeys("Model and options", "model")} shortcut="model" disabled={disabled} panelClass="bottom-full left-0 mb-2 max-h-[min(26rem,50vh)] w-72 max-w-[calc(100vw-3rem)] overflow-y-auto p-1.5"
          buttonClass="flex h-7 max-w-full items-center gap-1.5 rounded-pill bg-fill px-3 text-caption text-ink-medium transition-colors duration-150 enabled:hover:bg-fill-hover enabled:hover:text-ink disabled:opacity-60"
          button={<><span className="truncate">{summary}</span><Chevron open={false} className="rotate-90" /></>}>
          {() => (
            <>
              {model && (
                <div role="radiogroup" aria-label={model.o.name}>
                  {model.choices.map((c) => (
                    <button key={c.value} type="button" role="radio" aria-checked={c.value === model.value} aria-label={c.name} disabled={disabled} className={menuItemCls} onClick={() => onConfig(model.o.id, c.value)}>
                      <span className="min-w-0 flex-1">
                        <span className="block truncate">{c.name}</span>
                        {aboutModel(c) && <span className="block text-caption text-ink-soft">{aboutModel(c)}</span>}
                      </span>
                      {c.value === model.value && <span aria-hidden>✓</span>}
                    </button>
                  ))}
                </div>
              )}
              {others.length > 0 && (
                <div className={cx("space-y-1 px-2.5 py-1.5", model && "mt-1.5 border-t border-line pt-3")}>
                  {others.map(({ o, value, choices }) => (
                    <label key={o.id} className="flex items-center justify-between gap-3">
                      {o.name}
                      <select aria-label={o.name} className={pillSelectCls} disabled={disabled} value={value} onChange={(e) => onConfig(o.id, e.target.value)}>
                        {choices.some((c) => c.value === value) || <option value={value}>{value}</option>}
                        {choices.map((c) => <option key={c.value} value={c.value} title={c.description}>{c.name}</option>)}
                      </select>
                    </label>
                  ))}
                </div>
              )}
            </>
          )}
        </Popover>
      )}
    </>
  );
}

const tokens = (n: number) => (n >= 1e6 ? `${+(n / 1e6).toFixed(1)}M` : n >= 1000 ? `${Math.round(n / 1000)}k` : String(n));

// How full the agent's context window is, with a way to free it. Shown from
// the start so the figure is where people expect it; empty until the agent
// reports one.
export function ContextMeter({ usage, onCompact, busy }: { usage?: Usage | null; onCompact?: () => void; busy?: boolean }) {
  const known = !!usage?.size;
  const part = known ? Math.min(1, usage!.used / usage!.size) : 0;
  const pct = Math.round(part * 100);
  const color = part > 0.85 ? "text-danger-text" : part > 0.65 ? "text-warning-text" : "text-ink-medium";
  const r = 7;
  const len = 2 * Math.PI * r;
  return (
    <Popover testId="context" label={known ? `Context ${pct}% used` : "Context usage"} panelClass="right-0 bottom-full mb-2 w-72 p-3.5"
      buttonClass="flex items-center gap-1.5 rounded-pill px-2 py-1 text-caption text-ink-soft tabular-nums transition-colors duration-150 hover:bg-fill hover:text-ink"
      button={<>
        <svg viewBox="0 0 18 18" className={cx("size-3.5 -rotate-90", color)} aria-hidden>
          <circle cx="9" cy="9" r={r} fill="none" stroke="currentColor" strokeOpacity="0.2" strokeWidth="2.5" />
          <circle cx="9" cy="9" r={r} fill="none" stroke="currentColor" strokeWidth="2.5" strokeDasharray={`${part * len} ${len}`} />
        </svg>
        {known ? `${pct}%` : "–"}
      </>}>
      {(close) => (
        <>
          <p className="text-label">{known ? `${tokens(usage!.used)} of ${tokens(usage!.size)} tokens in context` : "Context usage"}</p>
          {!known && <p className="mt-1 text-ink-soft">The agent reports how full its context is after it replies.</p>}
          {known && <p className="mt-1 text-ink-soft">When it fills up, the agent summarizes the conversation by itself. You can also do it now, for example before a new task.</p>}
          {known && onCompact && <Button size="sm" className="mt-3" disabled={busy} onClick={() => { close(); onCompact(); }}>Compact now</Button>}
        </>
      )}
    </Popover>
  );
}
