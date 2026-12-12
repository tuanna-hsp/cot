import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { del, get, post, put, type User } from "../lib/api";
import { useMe } from "../lib/hooks";
import { Badge, Button, Card, ErrorText, Field, inputCls, Modal, PageHeader, Spinner, useToast } from "../components/ui";

function AddUserModal({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const [f, setF] = useState({ id: "", unix_uid: "", display_name: "", git_name: "", git_email: "", role: "member" });
  const add = useMutation({
    mutationFn: () => post("/users", { ...f, unix_uid: f.unix_uid ? Number(f.unix_uid) : undefined }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["users"] }); onClose(); },
  });
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => setF({ ...f, [k]: e.target.value });
  return (
    <Modal title="Add user" onClose={onClose}>
      <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
        <Field label="User id"><input className={inputCls} value={f.id} onChange={set("id")} autoFocus /></Field>
        <Field label="Unix uid" hint="Their account on this machine (id -u). Twinbox identifies them by it."><input className={inputCls} value={f.unix_uid} onChange={set("unix_uid")} inputMode="numeric" /></Field>
        <Field label="Display name"><input className={inputCls} value={f.display_name} onChange={set("display_name")} /></Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Git name"><input className={inputCls} value={f.git_name} onChange={set("git_name")} /></Field>
          <Field label="Git email"><input className={inputCls} value={f.git_email} onChange={set("git_email")} /></Field>
        </div>
        <Field label="Role">
          <select className={inputCls} value={f.role} onChange={set("role")}><option value="member">member</option><option value="admin">admin</option></select>
        </Field>
        <ErrorText error={add.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={add.isPending}>Add user</Button>
        </div>
      </form>
    </Modal>
  );
}

export function UsersPage() {
  const qc = useQueryClient();
  const toast = useToast();
  const me = useMe();
  const q = useQuery({ queryKey: ["users"], queryFn: () => get<User[]>("/users") });
  const [open, setOpen] = useState(false);
  const role = useMutation({
    mutationFn: (v: { id: string; role: string }) => put(`/users/${v.id}/role`, { role: v.role }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["users"] }),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const remove = useMutation({
    mutationFn: (id: string) => del<{ sandboxes_destroyed: string[]; errors?: string[] }>(`/users/${id}`),
    onSuccess: (r) => { qc.invalidateQueries({ queryKey: ["users"] }); toast(`Offboarded. Sandboxes destroyed: ${r.sandboxes_destroyed.join(", ") || "none"}`); },
    onError: (e) => toast((e as Error).message, "error"),
  });
  return (
    <div className="h-full overflow-y-auto">
      <PageHeader title="Users" subtitle="People who can use this Twinbox." actions={<Button variant="primary" onClick={() => setOpen(true)}>Add user</Button>} />
      <div className="p-6">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        <Card>
          <table className="w-full text-sm">
            <thead className="text-left text-xs text-slate-500">
              <tr className="border-b border-slate-800">
                <th className="px-4 py-2 font-medium">User</th><th className="px-4 py-2 font-medium">Unix uid</th><th className="px-4 py-2 font-medium">Role</th><th className="px-4 py-2 font-medium">Status</th><th />
              </tr>
            </thead>
            <tbody>
              {q.data?.map((u) => (
                <tr key={u.id} className="border-b border-slate-800/60 last:border-0">
                  <td className="px-4 py-2"><div className="text-slate-100">{u.display_name || u.id}</div><div className="text-xs text-slate-500">{u.id}{u.git_email ? ` · ${u.git_email}` : ""}</div></td>
                  <td className="px-4 py-2 font-mono text-slate-300">{u.unix_uid ?? "—"}</td>
                  <td className="px-4 py-2"><Badge status={u.role} /></td>
                  <td className="px-4 py-2 text-slate-400">{u.status}</td>
                  <td className="px-4 py-2 text-right">
                    {u.status === "active" && u.id !== me.data?.id && (
                      <div className="flex justify-end gap-1.5">
                        <Button size="sm" variant="ghost" onClick={() => role.mutate({ id: u.id, role: u.role === "admin" ? "member" : "admin" })}>
                          Make {u.role === "admin" ? "member" : "admin"}
                        </Button>
                        <Button size="sm" variant="ghost" className="text-rose-300" onClick={() => confirm(`Offboard ${u.id}? Their sandboxes and credentials are destroyed.`) && remove.mutate(u.id)}>
                          Offboard
                        </Button>
                      </div>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      </div>
      {open && <AddUserModal onClose={() => setOpen(false)} />}
    </div>
  );
}
