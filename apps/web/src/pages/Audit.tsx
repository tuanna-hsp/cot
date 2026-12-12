import { useQuery } from "@tanstack/react-query";
import { get, type AuditEvent } from "../lib/api";
import { Card, ErrorText, PageHeader, Spinner } from "../components/ui";

export function AuditPage() {
  const q = useQuery({ queryKey: ["audit"], queryFn: () => get<AuditEvent[]>("/audit?limit=300"), refetchInterval: 10000 });
  return (
    <div className="h-full overflow-y-auto">
      <PageHeader title="Audit log" subtitle="Append-only record of security-relevant actions." />
      <div className="p-6">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        <Card>
          <table className="w-full text-sm">
            <thead className="text-left text-xs text-slate-500">
              <tr className="border-b border-slate-800"><th className="px-4 py-2 font-medium">Time</th><th className="px-4 py-2 font-medium">Actor</th><th className="px-4 py-2 font-medium">Action</th><th className="px-4 py-2 font-medium">Resource</th><th className="px-4 py-2 font-medium">Details</th></tr>
            </thead>
            <tbody>
              {q.data?.map((e) => (
                <tr key={e.id} className="border-b border-slate-800/60 align-top last:border-0">
                  <td className="whitespace-nowrap px-4 py-1.5 text-xs text-slate-400">{new Date(e.ts).toLocaleString()}</td>
                  <td className="px-4 py-1.5 text-slate-200">{e.actor_user_id}</td>
                  <td className="px-4 py-1.5 font-mono text-xs text-sky-300">{e.action}</td>
                  <td className="px-4 py-1.5 text-xs text-slate-300">{e.resource_type}/{e.resource_id}</td>
                  <td className="max-w-md truncate px-4 py-1.5 font-mono text-xs text-slate-500" title={e.details_json}>{e.details_json}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      </div>
    </div>
  );
}
