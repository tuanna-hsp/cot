import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState, type FormEvent } from "react";
import { del, get, put, type Secret, type Environment } from "../lib/api";
import { useMe } from "../lib/hooks";
import { Button, Card, ConfirmModal, cx, ErrorText, Field, inputCls, textareaCls, Modal, Page, Spinner, timeAgo, useToast } from "../components/ui";

type Where = { scope: Secret["scope"]; environment?: string };

const query = (s: Where & { name: string }) => new URLSearchParams({ scope: s.scope, environment: s.environment ?? "", name: s.name }).toString();

function SecretModal({ at, replace, onClose }: { at: Where; replace?: Secret; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState(replace?.name ?? "");
  const [value, setValue] = useState("");
  const [network, setNetwork] = useState(!!replace?.hosts?.length);
  const [hosts, setHosts] = useState((replace?.hosts ?? []).join("\n"));
  const hostList = hosts.split(/[\s,]+/).filter(Boolean);
  const save = useMutation({
    mutationFn: () => put("/secrets", { ...at, name: name.trim(), value, hosts: network ? hostList : [] }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["secrets"] }); toast(`${name.trim()} saved`); onClose(); },
  });
  return (
    <Modal title={replace ? `Replace ${replace.name}` : "Add a secret"} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e: FormEvent) => { e.preventDefault(); save.mutate(); }}>
        {!replace && <Field label="Name"><input className={cx(inputCls, "font-mono text-code")} autoComplete="off" spellCheck={false} placeholder="DATABASE_URL" value={name} onChange={(e) => setName(e.target.value)} /></Field>}
        <Field label="Value" hint={network ? "Cot never shows it again, and sessions never see it." : "Cot never shows it again. Agents and terminals in these sessions can read it."}>
          <textarea data-autofocus={replace ? "" : undefined} className={cx(textareaCls, "min-h-20 font-mono text-code")} autoComplete="off" spellCheck={false} value={value} onChange={(e) => setValue(e.target.value)} />
        </Field>
        <fieldset className="space-y-2">
          <legend className="mb-1.5 text-label">Sessions get</legend>
          <label className="flex items-start gap-2"><input type="radio" className="mt-1" checked={!network} onChange={() => setNetwork(false)} />
            <span>The value<span className="block text-caption text-ink-soft">For anything, such as a database password.</span></span></label>
          <label className="flex items-start gap-2"><input type="radio" className="mt-1" checked={network} onChange={() => setNetwork(true)} />
            <span>A stand-in, for an API key<span className="block text-caption text-ink-soft">Cot puts the value into HTTPS requests to the hosts below, in place of the stand-in in a header or the URL. Nothing else gets it.</span></span></label>
        </fieldset>
        {network && (
          <Field label="Hosts" hint="One per line, such as api.stripe.com or *.example.com. In an environment with a network allowlist, list them there too.">
            <textarea className={cx(textareaCls, "min-h-16 font-mono text-code")} autoCapitalize="off" spellCheck={false} placeholder="api.stripe.com" value={hosts} onChange={(e) => setHosts(e.target.value)} />
          </Field>
        )}
        <p className="text-caption text-ink-soft">Running sessions get the change when their agent next starts.</p>
        <ErrorText error={save.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!name.trim() || !value || (network && hostList.length === 0)}>Save</Button>
        </div>
      </form>
    </Modal>
  );
}

function Group({ title, hint, at, secrets, editable, id, bare }: { title: string; hint?: string; at: Where; secrets: Secret[]; editable: boolean; id?: string; bare?: boolean }) {
  const qc = useQueryClient();
  const [editing, setEditing] = useState<{ replace?: Secret } | null>(null);
  const [removing, setRemoving] = useState<string | null>(null);
  const Box = bare ? "section" : Card;
  return (
    <Box className={bare ? "px-4 py-2.5" : "p-4"}>
      <div id={id} className="flex scroll-mt-4 items-center gap-2">
        {bare ? <h3 className="font-mono text-code">{title}</h3> : <h2 className="text-title">{title}</h2>}
        {editable && <Button size="sm" className="ml-auto" aria-label={`Add a secret: ${title}`} onClick={() => setEditing({})}>Add</Button>}
      </div>
      {hint && <p className="mt-1 text-ink-soft">{hint}</p>}
      {secrets.length === 0 && <p className={cx(bare ? "mt-0.5" : "mt-2", "text-caption text-ink-soft")}>None yet.</p>}
      {secrets.length > 0 && (
        <ul className="mt-3 space-y-1.5">
          {secrets.map((s) => (
            <li key={s.name} className="flex flex-wrap items-center gap-x-3">
              <span className="min-w-0 font-mono text-code [overflow-wrap:anywhere]">{s.name}</span>
              {!!s.hosts?.length && <span className="text-caption text-ink-medium">only to {s.hosts.join(", ")}</span>}
              <span className="text-caption text-ink-soft">{s.scope === "personal" ? timeAgo(s.updated_at) : `${s.updated_by} · ${timeAgo(s.updated_at)}`}</span>
              {editable && (
                <span className="ml-auto flex gap-1">
                  <Button size="sm" variant="ghost" aria-label={`Replace ${s.name}`} onClick={() => setEditing({ replace: s })}>Replace</Button>
                  <Button size="sm" variant="ghost" aria-label={`Delete ${s.name}`} onClick={() => setRemoving(s.name)}>Delete</Button>
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      {editing && <SecretModal at={at} replace={editing.replace} onClose={() => setEditing(null)} />}
      {removing && (
        <ConfirmModal title={`Delete ${removing}?`} action="Delete" onClose={() => setRemoving(null)}
          run={() => del(`/secrets?${query({ ...at, name: removing })}`).then(() => qc.invalidateQueries({ queryKey: ["secrets"] }))}>
          Sessions no longer get it when they next start. Cot cannot bring the value back.
        </ConfirmModal>
      )}
    </Box>
  );
}

export function SecretsPage() {
  const me = useMe();
  const q = useQuery({ queryKey: ["secrets"], queryFn: () => get<Secret[]>("/secrets") });
  const envs = useQuery({ queryKey: ["environments"], queryFn: () => get<Environment[]>("/environments") });
  const admin = me.data?.role === "admin";
  const maintains = (t: Environment) => admin || (!!me.data && t.maintainers.includes(me.data.id));
  // Environments → Secrets links here.
  const hash = typeof location !== "undefined" ? location.hash.slice(1) : "";
  useEffect(() => {
    if (q.data && hash) document.getElementById(hash)?.scrollIntoView();
  }, [q.data, hash]);
  const of = (scope: Secret["scope"], environment = "") => q.data!.filter((s) => s.scope === scope && (s.environment ?? "") === environment);
  return (
    <Page title="Secrets" subtitle="Environment variables for sessions, such as API keys and database passwords.">
      <div className="space-y-2.5">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error ?? envs.error} />
        {q.data && (
          <>
            <Group title="Yours" hint="Only in your sessions. They win over shared ones with the same name." at={{ scope: "personal" }} secrets={of("personal")} editable />
            {(admin || of("team").length > 0) && <Group title="Everyone" hint="In every session of every user." at={{ scope: "team" }} secrets={of("team")} editable={admin} />}
            {!!envs.data?.some((t) => maintains(t) || of("environment", t.name).length > 0) && (
              <Card>
                <div className="px-4 pt-4">
                  <h2 className="text-title">Environments</h2>
                  <p className="mt-1 text-ink-soft">In every session that starts from the environment. Its maintainers manage them.</p>
                </div>
                <div className="divide-y divide-line">
                  {envs.data.filter((t) => maintains(t) || of("environment", t.name).length > 0).map((t) => (
                    <Group key={t.id} bare id={`environment-${t.name}`} title={t.name} at={{ scope: "environment", environment: t.name }} secrets={of("environment", t.name)} editable={maintains(t)} />
                  ))}
                </div>
              </Card>
            )}
            {!admin && <p className="px-1 text-caption text-ink-soft">Admins manage the secrets for everyone, and maintainers those of their environments.</p>}
          </>
        )}
      </div>
    </Page>
  );
}
