// Schedules as people pick them, and the cron expressions Cot stores.

export type Every = "hour" | "day" | "weekdays" | "week" | "custom";
export type Pick = { every: Every; minute: number; time: string; day: number; cron: string };

export const days = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

export const defaultPick: Pick = { every: "weekdays", minute: 0, time: "09:00", day: 1, cron: "0 9 * * 1-5" };

const hm = (t: string) => {
  const [h, m] = t.split(":").map(Number);
  return { h: h || 0, m: m || 0 };
};
const pad = (n: number) => String(n).padStart(2, "0");

export function toCron(p: Pick): string {
  const { h, m } = hm(p.time);
  switch (p.every) {
    case "hour": return `${p.minute} * * * *`;
    case "day": return `${m} ${h} * * *`;
    case "weekdays": return `${m} ${h} * * 1-5`;
    case "week": return `${m} ${h} * * ${p.day}`;
    default: return p.cron.trim();
  }
}

// The pick that writes this expression, else a custom one.
export function fromCron(cron: string): Pick {
  const f = cron.trim().split(/\s+/);
  const num = (s: string, max: number) => (/^\d+$/.test(s) && +s <= max ? +s : -1);
  const custom: Pick = { ...defaultPick, every: "custom", cron: cron.trim() };
  if (f.length !== 5) return custom;
  const [mi, ho, dom, mon, dow] = f;
  const m = num(mi, 59), h = num(ho, 23);
  if (m < 0 || dom !== "*" || mon !== "*") return custom;
  if (ho === "*" && dow === "*") return { ...custom, every: "hour", minute: m };
  if (h < 0) return custom;
  const time = `${pad(h)}:${pad(m)}`;
  if (dow === "*") return { ...custom, every: "day", time };
  if (dow === "1-5") return { ...custom, every: "weekdays", time };
  const d = num(dow, 7);
  return d < 0 ? custom : { ...custom, every: "week", time, day: d % 7 };
}

export function describe(cron: string): string {
  const p = fromCron(cron);
  switch (p.every) {
    case "hour": return p.minute === 0 ? "Every hour" : `Every hour at :${pad(p.minute)}`;
    case "day": return `Every day at ${p.time}`;
    case "weekdays": return `Weekdays at ${p.time}`;
    case "week": return `${days[p.day]}s at ${p.time}`;
    default: return cron;
  }
}

export const localZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

// A run time in the automation's own zone, such as "Mon 14 Dec, 09:00".
export function runTime(iso: string, zone: string): string {
  return new Intl.DateTimeFormat(undefined, { timeZone: zone, weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(new Date(iso));
}
