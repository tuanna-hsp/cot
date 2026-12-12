import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { get, type AuditEvent } from "../lib/api";
import { Card, Chevron, ErrorText, Page, Spinner } from "../components/ui";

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

export function AuditPage() {
  const q = useQuery({ queryKey: ["audit"], queryFn: () => get<AuditEvent[]>("/audit?limit=300"), refetchInterval: 10000 });
  const th = "px-4 py-2 font-medium";
  return (
    <Page title="Audit log" subtitle="Append-only record of security-relevant actions.">
      {q.isLoading && <Spinner />}
      <ErrorText error={q.error} />
      <Card className="overflow-x-auto">
        <table className="w-full min-w-3xl table-fixed">
          <colgroup><col className="w-44" /><col className="w-24" /><col className="w-36" /><col className="w-52" /><col /></colgroup>
          <thead className="text-left text-caption text-ink-soft">
            <tr className="border-b border-line"><th className={th}>Time</th><th className={th}>Actor</th><th className={th}>Action</th><th className={th}>Resource</th><th className={th}>Details</th></tr>
          </thead>
          <tbody>
            {q.data?.map((e) => (
              <tr key={e.id} className="border-b border-line align-baseline last:border-0">
                <td className="px-4 py-1.5 text-caption whitespace-nowrap text-ink-soft tabular-nums">{new Date(e.ts).toLocaleString()}</td>
                <td className="truncate px-4 py-1.5">{e.actor_user_id}</td>
                <td className="px-4 py-1.5 font-mono text-code-small">{e.action}</td>
                <td className="px-4 py-1.5 text-caption text-ink-medium [overflow-wrap:anywhere]">{e.resource_type}/{e.resource_id}</td>
                <td className="px-4 py-1.5 font-mono text-code-small text-ink-soft"><Details e={e} /></td>
              </tr>
            ))}
          </tbody>
        </table>
      </Card>
    </Page>
  );
}
