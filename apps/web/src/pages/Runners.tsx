import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { del, get, post, put, type PendingRunner, type Runner, type RunnerInvite, type User } from "../lib/api";
import { Badge, Button, Card, ConfirmModal, CopyButton, Empty, ErrorText, Field, inputCls, Modal, Page, Spinner, timeAgo, useToast } from "../components/ui";

// Who may use a runner: everyone, or the users ticked.
function UsersChoice({ value, onChange }: { value: string[]; onChange: (v: string[]) => void }) {
  const users = useQuery({ queryKey: ["users"], queryFn: () => get<User[]>("/users") });
  const everyone = value.length === 0;
  return (
    <fieldset className="space-y-2">
      <legend className="mb-1.5 text-label">Who can use it</legend>
      <label className="flex items-center gap-2"><input type="radio" checked={everyone} onChange={() => onChange([])} />Everyone</label>
      <label className="flex items-center gap-2">
        <input type="radio" checked={!everyone} onChange={() => everyone && users.data?.[0] && onChange([users.data[0].id])} />Only these people
      </label>
      {!everyone && (
        <div className="ml-6 flex flex-wrap gap-x-4 gap-y-1.5">
          {users.data?.filter((u) => u.status === "active").map((u) => (
            <label key={u.id} className="flex items-center gap-1.5">
              <input type="checkbox" checked={value.includes(u.id)}
                onChange={(e) => onChange(e.target.checked ? [...value, u.id] : value.filter((x) => x !== u.id))} />
              {u.display_name || u.id}
            </label>
          ))}
        </div>
      )}
    </fieldset>
  );
}

function AddRunnerModal({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [users, setUsers] = useState<string[]>([]);
  const add = useMutation({
    mutationFn: () => post<RunnerInvite>("/runners", { name, users }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["runners"] }); qc.invalidateQueries({ queryKey: ["runner-invites"] }); },
  });
  const inv = add.data;
  if (inv) {
    // The runner reaches cotd through the tailnet, not at this page's address.
    const server = inv.server || location.origin;
    // A release of cotd installs the same release on the runner.
    const release = inv.version && /^v\d+\.\d+\.\d+$/.test(inv.version) ? ` --version ${inv.version}` : "";
    const join = `curl -fsSL https://github.com/tuanna-hsp/cot/releases/latest/download/install.sh | sudo bash -s -- --runner --server ${server} --token ${inv.token}${release}`;
    return (
      <Modal title={`Join ${inv.name}`} onClose={onClose}>
        <div className="space-y-4">
          <p>On the new machine (Debian 12+ or Ubuntu 24.04+), run this within an hour. It installs Incus and Cot, joins, and starts the runner:</p>
          <div className="flex items-start gap-2 rounded-tile bg-fill p-3">
            <code className="min-w-0 flex-1 font-mono text-code-small break-all">{join}</code>
            <CopyButton text={() => join} />
          </div>
          <p className="text-ink-soft">The runner connects to Cot at this address and keeps the connection open, so it needs no open port of its own.</p>
          {!inv.server && <p className="text-caption text-warning-text">Cot has no address that other machines reach, so this one may not work there. Start cotd with --tailscale-hostname or --public-url, or put in an address that the runner reaches.</p>}
          <p className="text-ink-soft">The token works once, and Cot does not show it again.</p>
          <div className="flex justify-end"><Button variant="primary" onClick={onClose}>Done</Button></div>
        </div>
      </Modal>
    );
  }
  return (
    <Modal title="Add runner" onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
        <p className="text-ink-soft">A runner is another Linux machine that runs sessions, such as one with more memory. Any environment can run there.</p>
        <Field label="Name"><input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="gpu-box" autoFocus autoCapitalize="off" spellCheck={false} /></Field>
        <UsersChoice value={users} onChange={setUsers} />
        <ErrorText error={add.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={add.isPending} disabled={!name}>Add runner</Button>
        </div>
      </form>
    </Modal>
  );
}

function UsersModal({ r, onClose }: { r: Runner; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [users, setUsers] = useState<string[]>(r.users ?? []);
  const save = useMutation({
    mutationFn: () => put(`/runners/${r.name}/users`, { users }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["runners"] }); toast("Access saved"); onClose(); },
  });
  return (
    <Modal title={`Access to ${r.name}`} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <UsersChoice value={users} onChange={setUsers} />
        <p className="text-caption text-ink-soft">Sessions that already run there keep running.</p>
        <ErrorText error={save.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={save.isPending}>Save</Button>
        </div>
      </form>
    </Modal>
  );
}

export function RunnersPage() {
  const qc = useQueryClient();
  const toast = useToast();
  const q = useQuery({ queryKey: ["runners"], queryFn: () => get<Runner[]>("/runners"), refetchInterval: 10_000 });
  const [adding, setAdding] = useState(false);
  const [access, setAccess] = useState<Runner | null>(null);
  const [removing, setRemoving] = useState<Runner | null>(null);
  const remote = q.data?.filter((r) => r.mode === "remote") ?? [];
  const pending = useQuery({ queryKey: ["runner-invites"], queryFn: () => get<PendingRunner[]>("/runner-invites"), refetchInterval: 10_000 });
  const [cancelling, setCancelling] = useState<string | null>(null);
  return (
    <Page title="Runners" subtitle="The machines that run sessions." actions={<Button variant="primary" onClick={() => setAdding(true)}>Add runner</Button>}>
      {q.isLoading && <Spinner />}
      <ErrorText error={q.error} />
      {q.data && (
        <Card className="divide-y divide-line">
          {q.data.map((r) => (
            <div key={r.id} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
              <div className="min-w-0 flex-1 basis-60">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-label">{r.mode === "embedded" ? "This machine" : r.name}</span>
                  <Badge status={r.status} tone={r.status === "online" ? "success" : "danger"} />
                </div>
                <p className="mt-0.5 text-caption text-ink-soft">
                  {[r.os && `${r.os}/${r.arch}`, r.addr, r.mode === "remote" && (r.users?.length ? `for ${r.users.join(", ")}` : "for everyone"),
                    r.status !== "online" && r.last_seen_at && `last seen ${timeAgo(r.last_seen_at)}`].filter(Boolean).join(" · ")}
                </p>
                {r.status !== "online" && r.error && <p className="mt-1 text-caption text-danger-text">{r.error}</p>}
              </div>
              {r.mode === "remote" && (
                <div className="flex gap-1.5">
                  <Button size="sm" variant="ghost" onClick={() => setAccess(r)}>Access</Button>
                  <Button size="sm" variant="ghost" onClick={() => setRemoving(r)}>Remove</Button>
                </div>
              )}
            </div>
          ))}
        </Card>
      )}
      {!!pending.data?.length && (
        <section className="mt-6">
          <h2 className="mb-2 text-title">Waiting to join</h2>
          <Card className="divide-y divide-line">
            {pending.data.map((p) => (
              <div key={p.name} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
                <div className="min-w-0 flex-1 basis-60">
                  <span className="text-label">{p.name}</span>
                  <p className="mt-0.5 text-caption text-ink-soft">
                    {[`invited by ${p.created_by}`, p.users?.length ? `for ${p.users.join(", ")}` : "for everyone", `the join command works until ${new Date(p.expires_at).toLocaleString()}`].join(" · ")}
                  </p>
                </div>
                <Button size="sm" variant="ghost" onClick={() => setCancelling(p.name)}>Cancel invitation</Button>
              </div>
            ))}
          </Card>
        </section>
      )}
      {cancelling && (
        <ConfirmModal title={`Cancel the invitation for ${cancelling}?`} action="Cancel invitation" onClose={() => setCancelling(null)}
          run={() => del(`/runner-invites/${cancelling}`).then(() => qc.invalidateQueries({ queryKey: ["runner-invites"] }))}>
          Its join command stops working. You can invite the machine again.
        </ConfirmModal>
      )}
      {q.data && remote.length === 0 && !pending.data?.length && (
        <div className="mt-4">
          <Empty title="No other machines yet">
            Add a runner to run sessions on another Linux machine in your tailnet, such as one with more memory or a GPU.
          </Empty>
        </div>
      )}
      {adding && <AddRunnerModal onClose={() => setAdding(false)} />}
      {access && <UsersModal r={access} onClose={() => setAccess(null)} />}
      {removing && (
        <ConfirmModal title={`Remove ${removing.name}?`} action="Remove" onClose={() => setRemoving(null)}
          run={() => del(`/runners/${removing.name}`).then(() => { qc.invalidateQueries({ queryKey: ["runners"] }); toast(`${removing.name} removed`); })}>
          {removing.status === "online"
            ? "Cot stops using it. Delete its environments first, so that nothing is left on the machine."
            : "It is offline, so Cot forgets its environments and their sessions too, and leaves what is on the machine there."}
          {" "}To use the machine again, add it again and run the new join command there.
        </ConfirmModal>
      )}
    </Page>
  );
}
