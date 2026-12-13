import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { del, get, put, type AuthStatus } from "../lib/api";
import { Terminal } from "../components/Terminal";
import { Badge, Button, Card, ConfirmModal, ErrorText, Inline, inputCls, Page, Panel, Spinner, timeAgo, useToast } from "../components/ui";

const statusText: Record<string, string> = { ok: "Connected", unverified: "Not checked yet", expired: "Expired", error: "Rejected" };
const tone = { ok: "success", unverified: "neutral", expired: "warning", error: "danger" } as const;

// What is known about the credential, and since when.
function history(h: AuthStatus, c: NonNullable<AuthStatus["connection"]>) {
  const on = (ts?: string) => (ts ? timeAgo(ts) : "");
  return [
    c.account_label,
    c.updated_at && `Added ${on(c.updated_at)}`,
    c.status === "ok" && c.last_verified_at && `Last worked ${on(c.last_verified_at)}`,
    c.status === "error" && "It did not work the last time it was used. Replace it.",
    c.status === "unverified" && (h.id === "gh" ? "Cot checks it when you next pick a repository." : h.acp_command ? "Cot sees whether it works when the agent next uses it." : "Cot cannot check this one."),
  ].filter(Boolean).map((t) => String(t).replace(/\.$/, "")).join(". ") + ".";
}

function Row({ h, signIn }: { h: AuthStatus; signIn: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [token, setToken] = useState("");
  const [editing, setEditing] = useState(false);
  const save = useMutation({
    mutationFn: () => put(`/auth/${h.id}/token`, { token }),
    onSuccess: () => { setToken(""); setEditing(false); qc.invalidateQueries({ queryKey: ["auth"] }); toast(`${h.display_name} connected`); },
  });
  const [removing, setRemoving] = useState(false);
  const tokenBased = h.strategy === "env_token";
  return (
    <Card className="p-4">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-title">{h.display_name}</h2>
        {h.connection ? <Badge status={h.connection.status} tone={tone[h.connection.status as keyof typeof tone]}>{statusText[h.connection.status]}</Badge> : <Badge status="stopped">{h.optional ? "Optional" : "Not connected"}</Badge>}
        <span className="text-caption text-ink-soft">{h.strategy === "env_token" ? "Token" : "Login kept in your vault"}</span>
        <div className="ml-auto flex gap-2">
          {h.login_cmd && <Button size="sm" variant={h.connection ? "secondary" : "primary"} onClick={signIn}>{h.connection ? "Sign in again" : "Sign in"}</Button>}
          {tokenBased && !editing && <Button size="sm" onClick={() => setEditing(true)}>{h.login_cmd ? (h.connection ? "Replace token" : "Add token") : h.connection ? "Replace token" : "Connect"}</Button>}
          {h.connection && <Button size="sm" variant="ghost" onClick={() => setRemoving(true)}>Disconnect</Button>}
        </div>
      </div>
      <p className="mt-1 text-ink-soft"><Inline text={h.login_hint ?? ""} /></p>
      {h.connection && <p className="mt-1 text-caption text-ink-soft">{history(h, h.connection)}</p>}
      {editing && (
        <form className="mt-3 flex gap-2" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
          <input type="password" autoComplete="off" className={inputCls} placeholder="Paste token" value={token} onChange={(e) => setToken(e.target.value)} autoFocus />
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!token.trim()}>Save</Button>
          <Button type="button" variant="ghost" onClick={() => setEditing(false)}>Cancel</Button>
        </form>
      )}
      {save.error && <div className="mt-2"><ErrorText error={save.error} /></div>}
      {removing && (
        <ConfirmModal title={`Disconnect ${h.display_name}?`} action="Disconnect" onClose={() => setRemoving(false)}
          run={() => del(`/auth/${h.id}`).then(() => qc.invalidateQueries({ queryKey: ["auth"] }))}>
          This deletes the credential from your vault. Sessions can no longer use it.
        </ConfirmModal>
      )}
    </Card>
  );
}

// The agent's own sign-in, in a temporary sandbox that Cot deletes after it.
function SignIn({ h, onClose }: { h: AuthStatus; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  return (
    <Panel className="flex h-full flex-col">
      <div className="flex flex-wrap items-center gap-3 px-4 pt-3 pb-1">
        <h1 className="text-title">Sign in to {h.display_name}</h1>
        <span className="text-ink-soft">Open the link, sign in, and paste the code back here if it asks for one.</span>
        <div className="ml-auto"><Button size="sm" variant="ghost" onClick={onClose}>Close</Button></div>
      </div>
      <div className="min-h-0 flex-1">
        <Terminal kind="login" name={h.id} onExit={(code) => {
          qc.invalidateQueries({ queryKey: ["auth"] });
          if (code === 0) { toast(`Signed in to ${h.display_name}`); onClose(); }
        }} />
      </div>
    </Panel>
  );
}

export function CredentialsPage() {
  const q = useQuery({ queryKey: ["auth"], queryFn: () => get<AuthStatus[]>("/auth") });
  const [signingIn, setSigningIn] = useState<AuthStatus | null>(null);
  if (signingIn) return <SignIn h={signingIn} onClose={() => setSigningIn(null)} />;
  return (
    <Page title="Credentials" subtitle="Your agent logins and tokens. They are stored in your private vault and only reach your own sessions.">
      <div className="space-y-2.5">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        {q.data?.map((h) => <Row key={h.id} h={h} signIn={() => setSigningIn(h)} />)}
      </div>
    </Page>
  );
}
