import { useQuery } from "@tanstack/react-query";
import { useRef } from "react";
import { get } from "../lib/api";

type Sample = { running: boolean; at: string; cpu_ns: number; cpu_allocated: number; memory: number; memory_total: number; disk: number; disk_total: number };

export function bytes(n: number) {
  if (n >= 1 << 30) return `${(n / (1 << 30)).toFixed(n >= 10 * (1 << 30) ? 0 : 1)} GB`;
  return `${Math.max(1, Math.round(n / (1 << 20)))} MB`;
}

// CPU, memory and disk of a session's sandbox, read every few seconds while
// shown. CPU use is the change between two reads.
export function SessionUsage({ id }: { id: string }) {
  // The last sample and the CPU use worked out when it arrived.
  const last = useRef<{ s: Sample; cpu: number | null } | null>(null);
  const q = useQuery({ queryKey: ["usage", id], queryFn: () => get<Sample>(`/sessions/${id}/usage`), refetchInterval: 3000, gcTime: 0 });
  const u = q.data;
  if (!u) return null;
  if (!u.running) return <p>Paused: uses no CPU or memory</p>;
  if (last.current?.s.at !== u.at) {
    const p = last.current?.s;
    let cpu: number | null = null;
    const secs = p ? (Date.parse(u.at) - Date.parse(p.at)) / 1000 : 0;
    if (p?.running && secs > 0 && u.cpu_allocated > 0) cpu = Math.min(100, Math.max(0, ((u.cpu_ns - p.cpu_ns) / (secs * u.cpu_allocated)) * 100));
    last.current = { s: u, cpu };
  }
  const cpu = last.current.cpu;
  const of = (n: number, total: number) => (total > 0 ? `${bytes(n)} of ${bytes(total)}` : bytes(n));
  return (
    <dl className="grid grid-cols-[auto_1fr] gap-x-3">
      <dt>CPU</dt><dd className="text-right font-mono">{cpu === null ? "…" : `${Math.round(cpu)}%`}</dd>
      <dt>Memory</dt><dd className="text-right font-mono">{of(u.memory, u.memory_total)}</dd>
      {u.disk > 0 && <><dt>Disk</dt><dd className="text-right font-mono">{of(u.disk, u.disk_total)}</dd></>}
    </dl>
  );
}
