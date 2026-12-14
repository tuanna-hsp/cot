import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { del, get, post, put, type User } from "../lib/api";
import { useMe } from "../lib/hooks";
import { Badge, Button, Card, ConfirmModal, cx, ErrorText, Field, inputCls, menuItemCls, Modal, Page, Popover, Spinner, useToast } from "../components/ui";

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
                <th className="px-4 py-2 font-medium">User</th><th className="px-4 py-2 font-medium">Role</th><th className="px-4 py-2 font-medium">Tailscale login</th><th className="px-4 py-2 font-medium whitespace-nowrap">Sessions at once</th><th />
              </tr>
            </thead>
            <tbody>
              {q.data?.map((u) => (
                <tr key={u.id} className="border-b border-line last:border-0">
                  <td className="px-4 py-2">
                    <div className="flex items-center gap-2">{u.display_name || u.id}{u.status !== "active" && <Badge status={u.status} tone="neutral">{u.status.charAt(0).toUpperCase() + u.status.slice(1)}</Badge>}</div>
                    <div className="text-caption text-ink-soft">{[u.id, u.unix_uid != null && `uid ${u.unix_uid}`, u.git_email].filter(Boolean).join(" · ")}</div>
                  </td>
                  <td className="px-4 py-2"><Badge status={u.role} /></td>
                  <td className="px-4 py-2">{u.tailscale_login || <span className="text-ink-soft">Not set</span>}</td>
                  <td className="px-4 py-2 tabular-nums">{u.max_running_sandboxes || <span className="text-ink-soft">No limit</span>}</td>
                  <td className="px-2 py-2 text-right">
                    {u.status === "active" && (
                      <Popover label={`Change ${u.id}`} panelClass="top-full right-0 mt-1 w-52 p-1.5"
                        buttonClass="grid size-7 place-items-center rounded-pill text-ink-soft transition-colors duration-150 hover:bg-fill hover:text-ink"
                        button={<svg className="size-4" viewBox="0 0 16 16" fill="currentColor" aria-hidden><circle cx="3.5" cy="8" r="1.2" /><circle cx="8" cy="8" r="1.2" /><circle cx="12.5" cy="8" r="1.2" /></svg>}>
                        {(close) => (
                          <>
                            <button type="button" className={menuItemCls} onClick={() => { close(); setTailscale(u); }}>Set Tailscale login…</button>
                            <button type="button" className={menuItemCls} onClick={() => { close(); setCap(u); }}>Set session limit…</button>
                            {u.id !== me.data?.id && <>
                              <button type="button" className={menuItemCls} onClick={() => { close(); role.mutate({ id: u.id, role: u.role === "admin" ? "member" : "admin" }); }}>Make {u.role === "admin" ? "member" : "admin"}</button>
                              <button type="button" className={cx(menuItemCls, "text-danger-text")} onClick={() => { close(); setLeaving(u.id); }}>Offboard…</button>
                            </>}
                          </>
                        )}
                      </Popover>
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
