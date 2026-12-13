import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { del, get, put, type MCPServer, type NameValue } from "../lib/api";
import { useMe } from "../lib/hooks";
import { Button, Card, ConfirmModal, cx, ErrorText, Field, inputCls, Modal, Page, Spinner, timeAgo, useToast } from "../components/ui";

type Scope = MCPServer["scope"];
type Draft = Pick<MCPServer, "type" | "command" | "args" | "env" | "url" | "headers"> & { name: string };

const query = (scope: Scope, name: string) => new URLSearchParams({ scope, name }).toString();
const validName = (n: string) => n.length <= 64 && /^[a-z0-9]+([-_][a-z0-9]+)*$/.test(n);

// A command line as words, with "…" and '…' keeping spaces; and back.
export function splitWords(line: string): string[] {
  const out: string[] = [];
  let cur = "", quote = "", has = false;
  for (const c of line) {
    if (quote) { if (c === quote) quote = ""; else cur += c; }
    else if (c === '"' || c === "'") { quote = c; has = true; }
    else if (/\s/.test(c)) { if (has || cur) out.push(cur); cur = ""; has = false; }
    else cur += c;
  }
  if (has || cur) out.push(cur);
  return out;
}
const joinWords = (w: string[]) => w.map((x) => (x === "" || /[\s"']/.test(x) ? (x.includes('"') ? `'${x}'` : `"${x}"`) : x)).join(" ");

// NAME=value lines for variables, Name: value lines for headers.
const parsePairs = (text: string, sep: string): NameValue[] =>
  text.split("\n").filter((l) => l.trim()).map((l) => {
    const i = l.indexOf(sep);
    return i < 0 ? { name: l.trim(), value: "" } : { name: l.slice(0, i).trim(), value: l.slice(i + 1).trim() };
  });
const showPairs = (kv: NameValue[] | undefined, sep: string) => (kv ?? []).map((p) => `${p.name}${sep}${sep === ":" ? " " : ""}${p.value}`).join("\n");

// The JSON that MCP servers' READMEs show: {"mcpServers": {"name": {...}}}, or
// one server's part of it.
export function fromJSON(text: string): Draft {
  let v: unknown;
  try { v = JSON.parse(text); } catch { throw new Error("That is not JSON. Paste the part of the server's README that starts with {."); }
  let name = "";
  let o = v as Record<string, unknown>;
  const wrap = (o?.mcpServers ?? o?.servers ?? o?.mcp) as Record<string, unknown> | undefined;
  if (wrap && typeof wrap === "object") o = wrap;
  if (o && typeof o === "object" && !("command" in o) && !("url" in o)) {
    const keys = Object.keys(o);
    if (keys.length !== 1) throw new Error("Paste one server at a time.");
    name = keys[0];
    o = o[name] as Record<string, unknown>;
  }
  if (!o || typeof o !== "object") throw new Error("No server found in that JSON.");
  const pairs = (m: unknown): NameValue[] => Object.entries((m ?? {}) as Record<string, unknown>).map(([k, x]) => ({ name: k, value: String(x) }));
  const n = name.toLowerCase().replace(/[^a-z0-9_-]+/g, "-").replace(/^[-_]+|[-_]+$/g, "");
  if (typeof o.url === "string") return { name: n, type: "http", url: o.url, headers: pairs(o.headers) };
  if (typeof o.command === "string" || Array.isArray(o.command)) { // OpenCode writes the command as a list
    const cmd = Array.isArray(o.command) ? (o.command as string[]) : [o.command, ...((o.args as string[]) ?? [])];
    return { name: n, type: "stdio", command: cmd[0], args: cmd.slice(1).map(String), env: pairs(o.env ?? o.environment) };
  }
  throw new Error("The server needs a command or a url.");
}

function ServerModal({ scope, server, onClose }: { scope: Scope; server?: MCPServer; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState(server?.name ?? "");
  const [type, setType] = useState<MCPServer["type"]>(server?.type ?? "stdio");
  const [cmd, setCmd] = useState(server?.command ? joinWords([server.command, ...(server.args ?? [])]) : "");
  const [url, setUrl] = useState(server?.url ?? "");
  const [env, setEnv] = useState(showPairs(server?.env, "="));
  const [headers, setHeaders] = useState(showPairs(server?.headers, ":"));
  const [json, setJson] = useState<string | null>(null);
  const [jsonError, setJsonError] = useState<unknown>(null);
  const fill = () => {
    try {
      const d = fromJSON(json ?? "");
      if (d.name && !server) setName(d.name);
      setType(d.type);
      if (d.type === "stdio") { setCmd(joinWords([d.command!, ...(d.args ?? [])])); setEnv(showPairs(d.env, "=")); }
      else { setUrl(d.url!); setHeaders(showPairs(d.headers, ":")); }
      setJson(null); setJsonError(null);
    } catch (e) { setJsonError(e); }
  };
  const words = splitWords(cmd);
  const save = useMutation({
    mutationFn: () => put("/mcp-servers", type === "stdio"
      ? { scope, name: name.trim(), type, command: words[0] ?? "", args: words.slice(1), env: parsePairs(env, "=") }
      : { scope, name: name.trim(), type, url: url.trim(), headers: parsePairs(headers, ":") }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["mcp-servers"] }); toast(`${name.trim()} saved`); onClose(); },
  });
  const badName = name.trim() !== "" && !validName(name.trim());
  const ready = validName(name.trim()) && (type === "stdio" ? words.length > 0 : url.trim() !== "");
  const secretsHint = <>Write <code className="font-mono">{"${NAME}"}</code> for one of your secrets or credentials, such as <code className="font-mono">{"${GH_TOKEN}"}</code>. Each user's own is filled in.</>;
  return (
    <Modal title={server ? `Edit ${server.name}` : scope === "global" ? "Add an MCP server for everyone" : "Add an MCP server"} onClose={onClose}>
      {json !== null ? (
        <div className="space-y-4">
          <Field label="JSON from the server's README" hint="Such as {&quot;mcpServers&quot;: {&quot;linear&quot;: {&quot;url&quot;: &quot;https://mcp.linear.app/mcp&quot;}}}. Tokens in it: save them in Settings → Secrets, then write ${NAME}.">
            <textarea data-autofocus className={cx(inputCls, "block min-h-48 font-mono text-code")} spellCheck={false} value={json} onChange={(e) => setJson(e.target.value)} />
          </Field>
          <ErrorText error={jsonError} />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={() => { setJson(null); setJsonError(null); }}>Back</Button>
            <Button variant="primary" disabled={!json.trim()} onClick={fill}>Fill in</Button>
          </div>
        </div>
      ) : (
        <form className="space-y-4" onSubmit={(e: FormEvent) => { e.preventDefault(); save.mutate(); }}>
          {!server && (
            <Field label="Name" hint={badName ? "Lowercase letters, digits and single hyphens or underscores." : "Agents show it before the server's tools."}>
              <input data-autofocus className={cx(inputCls, "font-mono text-code")} autoComplete="off" spellCheck={false} placeholder="linear"
                value={name} onChange={(e) => setName(e.target.value.toLowerCase().replace(/\s/g, "-"))} />
            </Field>
          )}
          <Field label="Connects by">
            <select aria-label="Connects by" className={inputCls} value={type} onChange={(e) => setType(e.target.value as MCPServer["type"])}>
              <option value="stdio">Running a command in the session (stdio)</option>
              <option value="http">A URL (HTTP)</option>
            </select>
          </Field>
          {type === "stdio" ? (
            <>
              <Field label="Command" hint="It runs in each session's sandbox, so what it needs must be installed in the environment.">
                <input className={cx(inputCls, "font-mono text-code")} autoComplete="off" spellCheck={false} placeholder="npx -y @modelcontextprotocol/server-memory"
                  value={cmd} onChange={(e) => setCmd(e.target.value)} />
              </Field>
              <Field label="Environment variables" hint={<>One NAME=value a line. {secretsHint}</>}>
                <textarea className={cx(inputCls, "block min-h-20 font-mono text-code")} spellCheck={false} placeholder={"GITHUB_PERSONAL_ACCESS_TOKEN=${GH_TOKEN}"}
                  value={env} onChange={(e) => setEnv(e.target.value)} />
              </Field>
            </>
          ) : (
            <>
              <Field label="URL">
                <input className={cx(inputCls, "font-mono text-code")} autoComplete="off" spellCheck={false} placeholder="https://mcp.linear.app/mcp" inputMode="url"
                  value={url} onChange={(e) => setUrl(e.target.value)} />
              </Field>
              <Field label="Headers" hint={<>One Name: value a line. {secretsHint}</>}>
                <textarea className={cx(inputCls, "block min-h-20 font-mono text-code")} spellCheck={false} placeholder={"Authorization: Bearer ${LINEAR_API_KEY}"}
                  value={headers} onChange={(e) => setHeaders(e.target.value)} />
              </Field>
            </>
          )}
          <ErrorText error={save.error} />
          <div className="flex items-center gap-2">
            <Button type="button" variant="ghost" onClick={() => setJson("")}>Paste JSON</Button>
            <span className="ml-auto" />
            <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
            <Button type="submit" variant="primary" busy={save.isPending} disabled={!ready}>Save</Button>
          </div>
        </form>
      )}
    </Modal>
  );
}

function Group({ title, hint, scope, servers, editable, replaced, empty }: {
  title: string; hint: string; scope: Scope; servers: MCPServer[]; editable: boolean; replaced?: Set<string>; empty?: string;
}) {
  const qc = useQueryClient();
  const [editing, setEditing] = useState<{ server?: MCPServer } | null>(null);
  const [removing, setRemoving] = useState<string | null>(null);
  return (
    <Card className="p-4">
      <div className="flex items-center gap-2">
        <h2 className="text-title">{title}</h2>
        {editable && <Button size="sm" className="ml-auto" aria-label={`Add an MCP server: ${title}`} onClick={() => setEditing({})}>Add</Button>}
      </div>
      <p className="mt-1 text-ink-soft">{hint}</p>
      {servers.length === 0 && empty && <p className="mt-3 text-caption text-ink-soft">{empty}</p>}
      {servers.length > 0 && (
        <ul className="mt-3 divide-y divide-line">
          {servers.map((s) => {
            const names = (s.type === "stdio" ? s.env : s.headers)?.map((p) => p.name) ?? [];
            return (
              <li key={s.name} className="flex flex-wrap items-start gap-x-3 gap-y-1 py-2 first:pt-0 last:pb-0">
                <div className="min-w-0 flex-1 basis-64">
                  <div className="flex flex-wrap items-baseline gap-x-2">
                    <span className="font-mono text-code [overflow-wrap:anywhere]">{s.name}</span>
                    {replaced?.has(s.name) && <span className="text-caption text-ink-soft">replaced by yours</span>}
                  </div>
                  <p className="font-mono text-caption text-ink-soft [overflow-wrap:anywhere]">{s.type === "stdio" ? joinWords([s.command ?? "", ...(s.args ?? [])]) : s.url}</p>
                  <p className="text-caption text-ink-soft">
                    {scope === "personal" ? `Changed ${timeAgo(s.updated_at)}` : `${s.updated_by} · ${timeAgo(s.updated_at)}`}
                    {names.length > 0 && ` · ${names.join(", ")}`}
                  </p>
                </div>
                {editable && (
                  <span className="flex gap-1">
                    <Button size="sm" variant="ghost" aria-label={`Edit ${s.name}`} onClick={() => setEditing({ server: s })}>Edit</Button>
                    <Button size="sm" variant="ghost" aria-label={`Delete ${s.name}`} onClick={() => setRemoving(s.name)}>Delete</Button>
                  </span>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {editing && <ServerModal scope={scope} server={editing.server} onClose={() => setEditing(null)} />}
      {removing && (
        <ConfirmModal title={`Delete ${removing}?`} action="Delete" onClose={() => setRemoving(null)}
          run={() => del(`/mcp-servers?${query(scope, removing)}`).then(() => qc.invalidateQueries({ queryKey: ["mcp-servers"] }))}>
          {scope === "global" ? "Nobody's sessions get it when they next start." : "Your sessions no longer get it when they next start."}
        </ConfirmModal>
      )}
    </Card>
  );
}

export function McpServersPage() {
  const me = useMe();
  const q = useQuery({ queryKey: ["mcp-servers"], queryFn: () => get<MCPServer[]>("/mcp-servers") });
  const admin = me.data?.role === "admin";
  const of = (scope: Scope) => q.data!.filter((s) => s.scope === scope);
  return (
    <Page title="MCP servers" subtitle={<>
      Tools for the agent from other services, such as your issue tracker. A session's agent connects to them when it starts:
      a command runs inside the session, a URL is reached from it. A change reaches a session when its agent next starts.
    </>}>
      <div className="space-y-2.5">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error} />
        {q.data && (
          <>
            <Group title="Yours" hint="Only in your sessions. One with the same name as a shared server replaces it." scope="personal"
              servers={of("personal")} editable empty="None yet." />
            {(admin || of("global").length > 0) && (
              <Group title="Everyone" hint="In every session of every user, with each user's own secrets." scope="global" servers={of("global")} editable={admin}
                replaced={new Set(of("personal").map((s) => s.name))} empty="None yet." />
            )}
            {!admin && <p className="px-1 text-caption text-ink-soft">Admins manage the shared servers.</p>}
          </>
        )}
      </div>
    </Page>
  );
}
