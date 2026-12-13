import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { del, get, post, put, type User } from "../lib/api";
import { useMe } from "../lib/hooks";
import { Badge, Button, Card, ConfirmModal, ErrorText, Field, inputCls, Modal, Page, Spinner, useToast } from "../components/ui";

function AddUserModal({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const [f, setF] = useState({ id: "", unix_uid: "", tailscale_login: "", display_name: "", git_name: "", git_email: "", role: "member" });
  const add = useMutation({
    mutationFn: () => post("/users", { ...f, unix_uid: f.unix_uid ? Number(f.unix_uid) : undefined }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["users"] }); onClose(); },
  });
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => setF({ ...f, [k]: e.target.value });
  return (
    <Modal title="Add user" onClose={onClose}>
      <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
        <Field label="User id"><input className={inputCls} value={f.id} onChange={set("id")} autoFocus /></Field>
        <Field label="Unix uid" hint="Their account on this machine (id -u). Cot identifies them by it, or by their Tailscale login."><input className={inputCls} value={f.unix_uid} onChange={set("unix_uid")} inputMode="numeric" /></Field>
        <Field label="Tailscale login" hint="For access from their own devices, such as alice@example.com."><input className={inputCls} value={f.tailscale_login} onChange={set("tailscale_login")} autoCapitalize="off" spellCheck={false} /></Field>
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

function TailscaleModal({ user, onClose }: { user: User; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [login, setLogin] = useState(user.tailscale_login ?? "");
  const save = useMutation({
    mutationFn: () => put(`/users/${user.id}/tailscale`, { login }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["users"] }); toast("Tailscale login saved"); onClose(); },
  });
  return (
    <Modal title={`Tailscale login of ${user.id}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <Field label="Login" hint={`Devices signed in to Tailscale with it open Cot as ${user.id}. Leave it empty to stop that.`}>
          <input className={inputCls} value={login} onChange={(e) => setLogin(e.target.value)} placeholder="alice@example.com" autoCapitalize="off" spellCheck={false} />
        </Field>
        <ErrorText error={save.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={save.isPending}>Save</Button>
        </div>
      </form>
    </Modal>
  );
}

function CapModal({ user, onClose }: { user: User; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [n, setN] = useState(String(user.max_running_sandboxes || ""));
  const save = useMutation({
    mutationFn: () => put(`/users/${user.id}/max-running`, { max_running_sandboxes: Number(n) }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["users"] }); qc.invalidateQueries({ queryKey: ["quota"] }); toast("Limit saved"); onClose(); },
  });
  return (
    <Modal title={`Running sessions of ${user.id}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <Field label="At most" hint="When they start another, Cot pauses their longest-idle session. Lowering it pauses nothing now.">
          <input className={inputCls} type="number" min={1} max={64} value={n} onChange={(e) => setN(e.target.value)} />
        </Field>
        <ErrorText error={save.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!(Number(n) >= 1)}>Save</Button>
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
  const [tailscale, setTailscale] = useState<User | null>(null);
  const [cap, setCap] = useState<User | null>(null);
  const [leaving, setLeaving] = useState<string | null>(null);
  const offboard = (id: string) => del<{ sandboxes_destroyed: string[]; errors?: string[] }>(`/users/${id}`)
    .then((r) => { qc.invalidateQueries({ queryKey: ["users"] }); toast(`Offboarded. Sessions destroyed: ${r.sandboxes_destroyed.length}`); });
  return (
    <Page title="Users" subtitle="People who can use this Cot." actions={<Button variant="primary" onClick={() => setOpen(true)}>Add user</Button>}>
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        <Card className="overflow-x-auto">
          <table className="w-full">
            <thead className="text-left text-caption text-ink-soft">
              <tr className="border-b border-line">
                <th className="px-4 py-2 font-medium">User</th><th className="px-4 py-2 font-medium">Unix uid</th><th className="px-4 py-2 font-medium">Tailscale</th><th className="px-4 py-2 font-medium">Running at once</th><th className="px-4 py-2 font-medium">Role</th><th className="px-4 py-2 font-medium">Status</th><th />
              </tr>
            </thead>
            <tbody>
              {q.data?.map((u) => (
                <tr key={u.id} className="border-b border-line last:border-0">
                  <td className="px-4 py-2"><div>{u.display_name || u.id}</div><div className="text-caption text-ink-soft">{u.id}{u.git_email ? ` · ${u.git_email}` : ""}</div></td>
                  <td className="px-4 py-2 font-mono text-ink-medium">{u.unix_uid ?? "—"}</td>
                  <td className="px-4 py-2 text-ink-medium">
                    {u.tailscale_login}
                    {u.status === "active" && <Button size="sm" variant="ghost" aria-label={`Set the Tailscale login of ${u.id}`} onClick={() => setTailscale(u)}>{u.tailscale_login ? "Edit" : "Set"}</Button>}
                  </td>
                  <td className="px-4 py-2 text-ink-medium">
                    {u.max_running_sandboxes || "No limit"}
                    {u.status === "active" && <Button size="sm" variant="ghost" aria-label={`Set how many sessions ${u.id} may run`} onClick={() => setCap(u)}>Edit</Button>}
                  </td>
                  <td className="px-4 py-2"><Badge status={u.role} /></td>
                  <td className="px-4 py-2 text-ink-soft">{u.status}</td>
                  <td className="px-4 py-2 text-right">
                    {u.status === "active" && u.id !== me.data?.id && (
                      <div className="flex justify-end gap-1.5">
                        <Button size="sm" variant="ghost" onClick={() => role.mutate({ id: u.id, role: u.role === "admin" ? "member" : "admin" })}>
                          Make {u.role === "admin" ? "member" : "admin"}
                        </Button>
                        <Button size="sm" variant="ghost" onClick={() => setLeaving(u.id)}>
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
      {cap && <CapModal user={cap} onClose={() => setCap(null)} />}
      {leaving && (
        <ConfirmModal title={`Offboard ${leaving}?`} action="Offboard" onClose={() => setLeaving(null)} run={() => offboard(leaving)}>
          This permanently deletes their sessions and credentials.
        </ConfirmModal>
      )}
      {tailscale && <TailscaleModal user={tailscale} onClose={() => setTailscale(null)} />}
      {open && <AddUserModal onClose={() => setOpen(false)} />}
    </Page>
  );
}
