import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { del, get, put, type AuthStatus } from "../lib/api";
import { Badge, Button, Card, ErrorText, inputCls, PageHeader, Spinner, timeAgo, useToast } from "../components/ui";

function Row({ h }: { h: AuthStatus }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [token, setToken] = useState("");
  const [editing, setEditing] = useState(false);
  const save = useMutation({
    mutationFn: () => put(`/auth/${h.id}/token`, { token }),
    onSuccess: () => { setToken(""); setEditing(false); qc.invalidateQueries({ queryKey: ["auth"] }); toast(`${h.display_name} connected`); },
  });
  const remove = useMutation({
    mutationFn: () => del(`/auth/${h.id}`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["auth"] }),
    onError: (e) => toast((e as Error).message, "error"),
  });
  const tokenBased = h.strategy === "env_token";
  return (
    <Card className="p-4">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-medium">{h.display_name}</h3>
        {h.connection ? <Badge status={h.connection.status} /> : <Badge status="stopped">not connected</Badge>}
        <span className="text-xs text-slate-500">{h.strategy === "env_token" ? "token" : "login kept in your vault"}</span>
        <div className="ml-auto flex gap-2">
          {tokenBased && !editing && <Button size="sm" onClick={() => setEditing(true)}>{h.connection ? "Replace token" : "Connect"}</Button>}
          {h.connection && <Button size="sm" variant="ghost" className="text-rose-300" busy={remove.isPending} onClick={() => confirm(`Disconnect ${h.display_name}? The credential is deleted from your vault.`) && remove.mutate()}>Disconnect</Button>}
        </div>
      </div>
      <p className="mt-1 text-sm text-slate-400">{h.login_hint}</p>
      {h.connection && <p className="mt-1 text-xs text-slate-500">updated {timeAgo(h.connection.updated_at)}</p>}
      {editing && (
        <form className="mt-3 flex gap-2" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
          <input type="password" autoComplete="off" className={inputCls} placeholder="Paste token" value={token} onChange={(e) => setToken(e.target.value)} autoFocus />
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!token.trim()}>Save</Button>
          <Button type="button" variant="ghost" onClick={() => setEditing(false)}>Cancel</Button>
        </form>
      )}
      {save.error && <div className="mt-2"><ErrorText error={save.error} /></div>}
    </Card>
  );
}

export function CredentialsPage() {
  const q = useQuery({ queryKey: ["auth"], queryFn: () => get<AuthStatus[]>("/auth") });
  return (
    <div className="h-full overflow-y-auto">
      <PageHeader title="Credentials" subtitle="Your agent logins and tokens. They are stored in your private vault and only reach your own sandboxes." />
      <div className="space-y-3 p-6">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        {q.data?.map((h) => <Row key={h.id} h={h} />)}
      </div>
    </div>
  );
}
