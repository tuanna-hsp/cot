import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { del, get, post, type Sandbox, type Snapshot } from "../lib/api";
import { Badge, Button, Card, Empty, ErrorText, Field, inputCls, Modal, PageHeader, Spinner, timeAgo, useToast } from "../components/ui";

export function useSandboxes() {
  return useQuery({ queryKey: ["sandboxes"], queryFn: () => get<Sandbox[]>("/sandboxes"), refetchInterval: 5000 });
}

export function NewSandboxModal({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const nav = useNavigate();
  const snaps = useQuery({ queryKey: ["snapshots"], queryFn: () => get<Snapshot[]>("/snapshots") });
  const [snap, setSnap] = useState("");
  const [name, setName] = useState("");
  const create = useMutation({
    mutationFn: () => {
      const s = snaps.data?.find((x) => x.id === snap) ?? snaps.data?.[snaps.data.length - 1];
      return post<Sandbox>("/sandboxes", { template: s?.template, label: s?.label, name: name || undefined });
    },
    onSuccess: (x) => {
      qc.invalidateQueries({ queryKey: ["sandboxes"] });
      onClose();
      nav(`/sandboxes/${x.name}`);
    },
  });
  const list = snaps.data ?? [];
  return (
    <Modal title="New sandbox" onClose={onClose}>
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault();
          create.mutate();
        }}
      >
        <Field label="Snapshot" hint="Sandboxes are fast clones of a template snapshot.">
          {snaps.isLoading ? (
            <Spinner />
          ) : list.length === 0 ? (
            <p className="text-sm text-slate-400">No snapshots yet. A template maintainer has to take one first.</p>
          ) : (
            <select className={inputCls} value={snap || list[list.length - 1].id} onChange={(e) => setSnap(e.target.value)}>
              {list.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.template}@{s.label} {s.notes ? `— ${s.notes}` : ""}
                </option>
              ))}
            </select>
          )}
        </Field>
        <Field label="Name" hint="Lowercase letters, digits and dashes. Leave empty for a generated name.">
          <input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="feature-login" autoFocus />
        </Field>
        <ErrorText error={create.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" variant="primary" busy={create.isPending} disabled={list.length === 0}>
            Create sandbox
          </Button>
        </div>
      </form>
    </Modal>
  );
}

export function SandboxActions({ x, compact }: { x: Sandbox; compact?: boolean }) {
  const qc = useQueryClient();
  const toast = useToast();
  const nav = useNavigate();
  const act = useMutation({
    mutationFn: (a: "start" | "stop" | "delete") => (a === "delete" ? del(`/sandboxes/${x.name}`) : post(`/sandboxes/${x.name}/${a}`)),
    onSuccess: (_, a) => {
      qc.invalidateQueries({ queryKey: ["sandboxes"] });
      qc.invalidateQueries({ queryKey: ["sessions", x.name] });
      if (a === "delete") nav("/sandboxes");
    },
    onError: (e) => toast((e as Error).message, "error"),
  });
  const size = compact ? "sm" : "md";
  return (
    <div className="flex gap-2">
      {x.status === "running" ? (
        <Button size={size} busy={act.isPending && act.variables === "stop"} onClick={() => act.mutate("stop")}>
          Stop
        </Button>
      ) : (
        <Button size={size} busy={act.isPending && act.variables === "start"} onClick={() => act.mutate("start")} disabled={x.status === "error"}>
          Start
        </Button>
      )}
      <Button
        size={size}
        variant="ghost"
        className="text-rose-300 hover:text-rose-200"
        busy={act.isPending && act.variables === "delete"}
        onClick={() => confirm(`Delete sandbox ${x.name}? Its files and sessions are destroyed.`) && act.mutate("delete")}
      >
        Delete
      </Button>
    </div>
  );
}

export function SandboxesPage() {
  const q = useSandboxes();
  const [open, setOpen] = useState(false);
  return (
    <div className="h-full overflow-y-auto">
      <PageHeader
        title="Sandboxes"
        subtitle="Your private clones of team templates. Only you can see and use them."
        actions={
          <Button variant="primary" onClick={() => setOpen(true)}>
            New sandbox
          </Button>
        }
      />
      <div className="p-6">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        {q.data && q.data.length === 0 && (
          <Empty title="No sandboxes yet">
            Create one from a template snapshot to start coding with an agent.
            <div className="mt-4">
              <Button variant="primary" onClick={() => setOpen(true)}>
                New sandbox
              </Button>
            </div>
          </Empty>
        )}
        <div className="grid gap-3 [grid-template-columns:repeat(auto-fill,minmax(300px,1fr))]">
          {q.data?.map((x) => (
            <Card key={x.id} className="flex flex-col p-4">
              <div className="flex items-start justify-between gap-2">
                <Link to={`/sandboxes/${x.name}`} className="min-w-0 font-medium text-slate-100 hover:text-sky-300">
                  <span className="truncate">{x.name}</span>
                </Link>
                <Badge status={x.status} />
              </div>
              <p className="mt-1 text-xs text-slate-400">
                from <span className="font-mono text-slate-300">{x.snapshot || "deleted snapshot"}</span> · {timeAgo(x.created_at)}
              </p>
              {x.error && <p className="mt-2 text-xs text-rose-300">{x.error}</p>}
              <div className="mt-4 flex items-center justify-between">
                <Link to={`/sandboxes/${x.name}`} className="text-sm text-sky-300 hover:text-sky-200">
                  Open →
                </Link>
                <SandboxActions x={x} compact />
              </div>
            </Card>
          ))}
        </div>
      </div>
      {open && <NewSandboxModal onClose={() => setOpen(false)} />}
    </div>
  );
}
