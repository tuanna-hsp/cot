import { useQuery } from "@tanstack/react-query";
import { get, type AuthStatus, type QuotaMeter } from "../lib/api";
import { cx, Popover, timeAgo } from "./ui";

// The meters of a plan's limits that say how much is used.
export function meters(a?: AuthStatus): QuotaMeter[] {
  return (a?.quota?.pools ?? []).filter((p) => p.state !== "unavailable").flatMap((p) => p.meters.filter((m) => m.usedPercent != null));
}

const tone = (m: QuotaMeter) =>
  m.status === "exceeded" || (m.usedPercent ?? 0) >= 100 ? "danger" : m.status === "warning" || (m.usedPercent ?? 0) >= 80 ? "warning" : "ok";

function resets(ts?: string) {
  if (!ts) return "";
  const m = Math.max(0, Math.round((Date.parse(ts) - Date.now()) / 60000));
  if (m < 60) return `resets in ${m}m`;
  if (m < 48 * 60) return `resets in ${Math.floor(m / 60)}h${m % 60 ? ` ${m % 60}m` : ""}`;
  return `resets ${new Date(ts).toLocaleDateString(undefined, { weekday: "short", hour: "numeric", minute: "2-digit" })}`;
}

function Bar({ m }: { m?: QuotaMeter }) {
  const t = m ? tone(m) : "ok";
  return (
    <span className="relative inline-block h-1.25 w-14 shrink-0 overflow-hidden rounded-pill bg-fill-hover" aria-hidden>
      <span className={cx("absolute inset-y-0 left-0 rounded-pill", t === "danger" ? "bg-danger-text" : t === "warning" ? "bg-warning-text" : "bg-ink-medium")}
        style={{ width: `${Math.min(100, m?.usedPercent ?? 0)}%` }} />
    </span>
  );
}

// One line per limit: name, bar, percent and when it resets.
export function PlanMeters({ a, className }: { a: AuthStatus; className?: string }) {
  const ms = meters(a);
  if (!ms.length) return null;
  return (
    <div className={cx("flex flex-wrap gap-x-5 gap-y-1 text-caption text-ink-soft", className)}>
      {ms.map((m) => (
        <span key={m.meterId} className="inline-flex items-center gap-2">
          {m.label ?? m.meterId}
          <Bar m={m} />
          <span className={cx("tabular-nums", tone(m) === "danger" ? "text-danger-text" : tone(m) === "warning" ? "text-warning-text" : "text-ink-medium")}>{Math.round(m.usedPercent!)}%</span>
          {resets(m.resetsAt)}
        </span>
      ))}
    </div>
  );
}

// Next to the composer: the agent's most used plan limit. Shown from the start;
// empty until the agent reports its limits, and some agents never do.
export function PlanMeter({ harness }: { harness?: string }) {
  const q = useQuery({ queryKey: ["auth"], queryFn: () => get<AuthStatus[]>("/auth") });
  const a = q.data?.find((x) => x.id === harness);
  const ms = meters(a);
  const top = ms.reduce<QuotaMeter | undefined>((b, m) => (!b || (m.usedPercent ?? 0) > (b.usedPercent ?? 0) ? m : b), undefined);
  if (!harness) return null;
  if (!a || !top) {
    const name = a?.display_name ?? "The agent";
    return (
      <Popover testId="plan" label="Plan usage" panelClass="right-0 bottom-full mb-2 w-72 p-3.5"
        buttonClass="flex items-center gap-1.5 rounded-pill px-2 py-1 text-caption text-ink-soft tabular-nums transition-colors duration-150 hover:bg-fill hover:text-ink"
        button={<><Bar />Plan –</>}>
        {() => (
          <>
            <p className="text-label">Plan usage</p>
            <p className="mt-1 text-ink-soft">{name} has not reported its plan limits. Claude Code and Codex report them once a session starts; other agents may not.</p>
          </>
        )}
      </Popover>
    );
  }
  const t = tone(top);
  return (
    <Popover testId="plan" label={`${a.display_name}: ${top.label ?? "limit"} ${Math.round(top.usedPercent!)}% used`} panelClass="right-0 bottom-full mb-2 w-80 p-3.5"
      buttonClass={cx("flex items-center gap-1.5 rounded-pill px-2 py-1 text-caption tabular-nums transition-colors duration-150 hover:bg-fill hover:text-ink",
        t === "danger" ? "text-danger-text" : t === "warning" ? "text-warning-text" : "text-ink-soft")}
      button={<><Bar m={top} />{top.label?.replace(/ limit$/, "") ?? "Plan"} {Math.round(top.usedPercent!)}%</>}>
      {() => (
        <>
          <p className="text-label">{a.display_name} plan usage</p>
          <div className="mt-2 space-y-1">
            {ms.map((m) => (
              <div key={m.meterId} className="flex items-center gap-2 text-caption">
                <span className="min-w-0 flex-1 truncate">{m.label ?? m.meterId}</span>
                <Bar m={m} />
                <span className="w-9 text-right tabular-nums">{Math.round(m.usedPercent!)}%</span>
              </div>
            ))}
          </div>
          {top.resetsAt && <p className="mt-2 text-caption text-ink-soft">{top.label ?? "The limit"} {resets(top.resetsAt)}.</p>}
          {a.quota && <p className="mt-1 text-caption text-ink-soft">Reported by the agent {timeAgo(a.quota.updated_at)}.</p>}
        </>
      )}
    </Popover>
  );
}
