import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { get, type AuditEvent } from "../lib/api";
import { Card, Chevron, ErrorText, Page, pillSelectCls, Spinner } from "../components/ui";

// The fields of details_json, or one nameless field if it is something else.
function fields(json?: string): [string, string][] {
  if (!json) return [];
  try {
    const v: unknown = JSON.parse(json);
    if (typeof v === "object" && v && !Array.isArray(v)) return Object.entries(v).map(([k, x]) => [k, typeof x === "string" ? x : JSON.stringify(x)]);
  } catch {
    // shown as it is
  }
  return [["", json]];
}

function Details({ e }: { e: AuditEvent }) {
  const [open, setOpen] = useState(false);
  const all = fields(e.details_json);
  if (!all.length) return null;
  return (
    <>
      <button type="button" aria-expanded={open} aria-label={`Details of ${e.action}`} onClick={() => setOpen(!open)} className="flex w-full items-center gap-1.5 rounded-code text-left hover:text-ink">
        <Chevron open={open} />
        {!open && <span className="min-w-0 truncate">{all.map(([k, v]) => [k, v].filter(Boolean).join(": ")).join(", ")}</span>}
      </button>
      {open && (
        <dl className="mt-1 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 pl-4.5">
          {all.map(([k, v]) => <div key={k} className="contents"><dt>{k}</dt><dd className="text-ink [overflow-wrap:anywhere]">{v}</dd></div>)}
        </dl>
      )}
    </>
  );
}

// What happened, in words; the raw name stays in the tooltip.
const phrases: Record<string, string> = {
  "auth.connect": "Connected a credential", "auth.disconnect": "Disconnected a credential",
  "automation.delete": "Deleted an automation", "automation.run": "Ran an automation",
  "environment.agents": "Installed agents", "environment.break_lock": "Broke an edit lock", "environment.create": "Created an environment",
  "environment.delete": "Deleted an environment", "environment.egress": "Changed network access", "environment.lock": "Took the edit lock",
  "environment.shell": "Opened a shell", "environment.startup": "Changed the startup script", "environment.unlock": "Released the edit lock",
  "mcp.delete": "Deleted an MCP server", "mcp.set": "Saved an MCP server",
  "runner.invite": "Invited a runner", "runner.invite_cancel": "Cancelled a runner invitation", "runner.join": "Runner joined",
  "runner.remove": "Removed a runner", "runner.users": "Changed who may use a runner",
  "sandbox.create": "Created a sandbox", "sandbox.delete": "Deleted a sandbox",
  "secret.set": "Saved a secret", "secret.delete": "Deleted a secret",
  "session.create": "Started a session", "session.delete": "Deleted a session",
  "skill.delete": "Deleted a skill", "skill.set": "Saved a skill",
  "snapshot.create": "Took a snapshot", "snapshot.delete": "Deleted a snapshot", "snapshot.scan_blocked": "Snapshot refused: credentials found",
  "user.add": "Added a user", "user.offboard.start": "Started offboarding", "user.offboard.done": "Finished offboarding",
  "user.set_max_running": "Changed a session limit", "user.set_role": "Changed a role", "user.set_tailscale_login": "Changed a Tailscale login", "user.set_signin_email": "Changed a Google account",
  "auth.signin": "Signed in", "auth.signout": "Signed out",
};
const phrase = (a: string) => phrases[a] ?? (a.charAt(0).toUpperCase() + a.slice(1)).replace(/[._]/g, " ");
const kind = (a: string) => a.split(".")[0];
const day = (ts: string) => new Date(ts).toLocaleDateString(undefined, { weekday: "short", year: "numeric", month: "short", day: "numeric" });

export function AuditPage() {
  const q = useQuery({ queryKey: ["audit"], queryFn: () => get<AuditEvent[]>("/audit?limit=300"), refetchInterval: 10000 });
  const [actor, setActor] = useState("");
  const [area, setArea] = useState("");
  const all = q.data ?? [];
  const actors = [...new Set(all.map((e) => e.actor_user_id))].sort();
  const areas = [...new Set(all.map((e) => kind(e.action)))].sort();
  const shown = all.filter((e) => (!actor || e.actor_user_id === actor) && (!area || kind(e.action) === area));
  const days: { day: string; events: AuditEvent[] }[] = [];
  for (const e of shown) {
    const d = day(e.ts);
    if (days[days.length - 1]?.day !== d) days.push({ day: d, events: [] });
    days[days.length - 1].events.push(e);
  }
  const th = "px-4 py-2 font-medium";
  return (
    <Page title="Audit log" subtitle="Security-relevant actions, newest first. Entries cannot be changed or deleted."
      actions={all.length > 0 && (
        <div className="flex gap-2">
          <select aria-label="Who" className={pillSelectCls} value={actor} onChange={(e) => setActor(e.target.value)}>
            <option value="">Everyone</option>
            {actors.map((a) => <option key={a} value={a}>{a}</option>)}
          </select>
          <select aria-label="What" className={pillSelectCls} value={area} onChange={(e) => setArea(e.target.value)}>
            <option value="">Everything</option>
            {areas.map((a) => <option key={a} value={a}>{a.charAt(0).toUpperCase() + a.slice(1)}s</option>)}
          </select>
        </div>
      )}>
      {q.isLoading && <Spinner />}
      <ErrorText error={q.error} />
      {q.data && shown.length === 0 && <p className="text-ink-soft">{all.length ? "Nothing matches these filters." : "Nothing recorded yet."}</p>}
      {days.length > 0 && (
        <Card className="overflow-x-auto">
          <table className="w-full min-w-3xl table-fixed">
            <colgroup><col className="w-24" /><col className="w-24" /><col className="w-60" /><col className="w-52" /><col /></colgroup>
            <thead className="text-left text-caption text-ink-soft">
              <tr className="border-b border-line"><th className={th}>Time</th><th className={th}>Who</th><th className={th}>What</th><th className={th}>On</th><th className={th}>Details</th></tr>
            </thead>
            {days.map((d) => (
              <tbody key={d.day}>
                <tr className="border-b border-line bg-fill"><th colSpan={5} className="px-4 py-1.5 text-left text-caption font-medium text-ink-medium">{d.day}</th></tr>
                {d.events.map((e) => (
                  <tr key={e.id} className="border-b border-line align-baseline last:border-0">
                    <td className="px-4 py-1.5 text-caption whitespace-nowrap text-ink-soft tabular-nums" title={new Date(e.ts).toLocaleString()}>{new Date(e.ts).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })}</td>
                    <td className="truncate px-4 py-1.5">{e.actor_user_id}</td>
                    <td className="px-4 py-1.5" title={e.action}>{phrase(e.action)}</td>
                    <td className="px-4 py-1.5 text-caption text-ink-medium [overflow-wrap:anywhere]">{e.resource_id}</td>
                    <td className="px-4 py-1.5 font-mono text-code-small text-ink-soft"><Details e={e} /></td>
                  </tr>
                ))}
              </tbody>
            ))}
          </table>
        </Card>
      )}
    </Page>
  );
}
