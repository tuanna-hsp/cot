import { useQuery } from "@tanstack/react-query";
import { get, type AuditEvent } from "../lib/api";
import { Card, ErrorText, Page, Spinner } from "../components/ui";

export function AuditPage() {
  const q = useQuery({ queryKey: ["audit"], queryFn: () => get<AuditEvent[]>("/audit?limit=300"), refetchInterval: 10000 });
  return (
    <Page title="Audit log" subtitle="Append-only record of security-relevant actions.">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        <Card className="overflow-x-auto">
          <table className="w-full">
            <thead className="text-left text-caption text-ink-soft">
              <tr className="border-b border-line"><th className="px-4 py-2 font-medium">Time</th><th className="px-4 py-2 font-medium">Actor</th><th className="px-4 py-2 font-medium">Action</th><th className="px-4 py-2 font-medium">Resource</th><th className="px-4 py-2 font-medium">Details</th></tr>
            </thead>
            <tbody>
              {q.data?.map((e) => (
                <tr key={e.id} className="border-b border-line align-baseline last:border-0">
                  <td className="whitespace-nowrap px-4 py-1.5 text-caption text-ink-soft tabular-nums">{new Date(e.ts).toLocaleString()}</td>
                  <td className="px-4 py-1.5">{e.actor_user_id}</td>
                  <td className="px-4 py-1.5 font-mono text-code-small">{e.action}</td>
                  <td className="px-4 py-1.5 text-caption text-ink-medium">{e.resource_type}/{e.resource_id}</td>
                  <td className="max-w-md truncate px-4 py-1.5 font-mono text-code-small text-ink-soft" title={e.details_json}>{e.details_json}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
    </Page>
  );
}
