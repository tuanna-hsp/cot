import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState, type FormEvent } from "react";
import { del, get, installable, put, type Harness, type Skill } from "../lib/api";
import { useMe } from "../lib/hooks";
import { Button, Card, ConfirmModal, cx, ErrorText, Field, inputCls, textareaCls, Modal, Page, Spinner, timeAgo, useToast } from "../components/ui";

const query = (scope: Skill["scope"], name: string) => new URLSearchParams({ scope, name }).toString();

// The skill's own name rule; the server checks it again.
const maxZip = 10 << 20; // the server's limit

const size = (n: number) => (n < 1024 ? `${n} B` : n < 1 << 20 ? `${Math.round(n / 1024)} KB` : `${(n / (1 << 20)).toFixed(1)} MB`);
const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;

function base64(f: File): Promise<string> {
  return new Promise((ok, fail) => {
    const r = new FileReader();
    r.onload = () => ok(String(r.result).split(",")[1] ?? "");
    r.onerror = () => fail(new Error(`${f.name} could not be read.`));
    r.readAsDataURL(f);
  });
}

const validName = (n: string) => n.length <= 64 && /^[a-z0-9]+(-[a-z0-9]+)*$/.test(n);

function SkillModal({ scope, skill, onClose }: { scope: Skill["scope"]; skill?: Skill; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState(skill?.name ?? "");
  const [description, setDescription] = useState(skill?.description ?? "");
  const [body, setBody] = useState(skill?.body ?? "");
  const save = useMutation({
    mutationFn: () => put("/skills", { scope, name: name.trim(), description: description.trim(), body }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["skills"] }); toast(`${name.trim()} saved`); onClose(); },
  });
  const badName = name.trim() !== "" && !validName(name.trim());
  return (
    <Modal title={skill ? `Edit ${skill.name}` : scope === "global" ? "Add a skill for everyone" : "Add a skill"} onClose={onClose}>
      <form className="space-y-4" onSubmit={(e: FormEvent) => { e.preventDefault(); save.mutate(); }}>
        {!skill && (
          <Field label="Name" hint={badName ? "Lowercase letters, digits and single hyphens." : undefined}>
            <input className={cx(inputCls, "font-mono text-code")} autoComplete="off" spellCheck={false} placeholder="release-notes"
              value={name} onChange={(e) => setName(e.target.value.toLowerCase().replace(/[\s_]/g, "-"))} />
          </Field>
        )}
        <Field label="When to use it" hint="One line. The agent reads it to decide whether a task needs this skill.">
          <input data-autofocus={skill ? "" : undefined} className={inputCls} autoComplete="off" placeholder="Write release notes from the merged pull requests"
            value={description} onChange={(e) => setDescription(e.target.value.replace(/[\r\n]/g, " "))} />
        </Field>
        <Field label="Instructions" hint="Markdown. The agent reads them only when it uses the skill, so they can be long.">
          <textarea className={cx(textareaCls, "min-h-56 font-mono text-code")} spellCheck={false}
            placeholder={"1. List the pull requests merged since the last tag.\n2. Group them by area.\n3. …"}
            value={body} onChange={(e) => setBody(e.target.value)} />
        </Field>
        {skill && skill.files.length > 0 && (
          <div>
            <p className="text-label">Files</p>
            <ul className="mt-1 max-h-40 overflow-y-auto rounded-tile bg-fill px-3 py-2 font-mono text-code">
              {skill.files.map((f) => (
                <li key={f.path} className="flex gap-3"><span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{f.path}</span><span className="text-ink-soft">{size(f.size)}</span></li>
              ))}
            </ul>
            <p className="mt-1 text-caption text-ink-soft">Saving keeps them. To change them, upload the skill again as a .zip.</p>
          </div>
        )}
        <p className="text-caption text-ink-soft">Running sessions get the change when their agent next starts.</p>
        <ErrorText error={save.error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={save.isPending} disabled={!validName(name.trim()) || !description.trim() || !body.trim()}>Save</Button>
        </div>
      </form>
    </Modal>
  );
}

function Group({ title, hint, scope, skills, editable, replaced, empty }: {
  title: string; hint: string; scope: Skill["scope"]; skills: Skill[]; editable: boolean; replaced?: Set<string>; empty?: string;
}) {
  const qc = useQueryClient();
  const [editing, setEditing] = useState<{ skill?: Skill } | null>(null);
  const [removing, setRemoving] = useState<string | null>(null);
  const toast = useToast();
  const input = useRef<HTMLInputElement>(null);
  const upload = useMutation({
    mutationFn: async (f: File) => {
      if (f.size > maxZip) throw new Error(`${f.name} is larger than 10 MB. Leave out what the agent does not need.`);
      return put<Skill>("/skills/archive", { scope, archive: await base64(f) });
    },
    onSuccess: (s) => { qc.invalidateQueries({ queryKey: ["skills"] }); toast(`${s.name} uploaded`); },
  });
  return (
    <Card className="p-4">
      <div className="flex items-center gap-2">
        <h2 className="text-title">{title}</h2>
        {editable && (
          <span className="ml-auto flex gap-1">
            <Button size="sm" variant="ghost" busy={upload.isPending} aria-label={`Upload a skill: ${title}`} title="A .zip with SKILL.md and the files it uses"
              onClick={() => { upload.reset(); input.current?.click(); }}>Upload .zip</Button>
            <Button size="sm" aria-label={`Add a skill: ${title}`} onClick={() => setEditing({})}>New skill</Button>
            <input ref={input} type="file" hidden accept=".zip,application/zip" data-testid={`skill-zip-${scope}`}
              onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ""; if (f) upload.mutate(f); }} />
          </span>
        )}
      </div>
      <p className="mt-1 text-ink-soft">{hint}</p>
      {upload.error != null && <div className="mt-3"><ErrorText error={upload.error} /></div>}
      {skills.length === 0 && empty && <p className="mt-3 text-caption text-ink-soft">{empty}</p>}
      {skills.length > 0 && (
        <ul className="mt-3 divide-y divide-line">
          {skills.map((s) => (
            <li key={s.name} className="flex flex-wrap items-start gap-x-3 gap-y-1 py-2 first:pt-0 last:pb-0">
              <div className="min-w-0 flex-1 basis-64">
                <div className="flex flex-wrap items-baseline gap-x-2">
                  <span className="font-mono text-code [overflow-wrap:anywhere]">{s.name}</span>
                  {replaced?.has(s.name) && <span className="text-caption text-ink-soft">replaced by yours</span>}
                </div>
                <p className="text-caption text-ink-soft">{s.description}</p>
                <p className="text-caption text-ink-soft">
                  {scope === "personal" ? `Changed ${timeAgo(s.updated_at)}` : `${s.updated_by} · ${timeAgo(s.updated_at)}`}
                  {s.files.length > 0 && ` · ${plural(s.files.length, "file")}`}
                </p>
              </div>
              {editable && (
                <span className="flex gap-1">
                  <Button size="sm" variant="ghost" aria-label={`Edit ${s.name}`} onClick={() => setEditing({ skill: s })}>Edit</Button>
                  <Button size="sm" variant="ghost" aria-label={`Delete ${s.name}`} onClick={() => setRemoving(s.name)}>Delete</Button>
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      {editing && <SkillModal scope={scope} skill={editing.skill} onClose={() => setEditing(null)} />}
      {removing && (
        <ConfirmModal title={`Delete ${removing}?`} action="Delete" onClose={() => setRemoving(null)}
          run={() => del(`/skills?${query(scope, removing)}`).then(() => qc.invalidateQueries({ queryKey: ["skills"] }))}>
          {scope === "global" ? "Nobody's sessions get it when they next start." : "Your sessions no longer get it when they next start."}
        </ConfirmModal>
      )}
    </Card>
  );
}

const list = (names: string[]) => (names.length < 2 ? names.join("") : `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`);

export function SkillsPage() {
  const me = useMe();
  const q = useQuery({ queryKey: ["skills"], queryFn: () => get<Skill[]>("/skills") });
  const harnesses = useQuery({ queryKey: ["harnesses"], queryFn: () => get<Harness[]>("/harnesses") });
  const admin = me.data?.role === "admin";
  const of = (scope: Skill["scope"]) => q.data!.filter((s) => s.scope === scope);
  const agents = (harnesses.data ?? []).filter((h) => h.skills_dir && installable(h)).map((h) => h.display_name);
  return (
    <Page title="Skills" subtitle={<>
      Playbooks the agent loads when a task calls for one, such as how to write release notes.
      {agents.length > 0 && <span className="mt-1 block text-caption">Used by {list(agents)}.</span>}
    </>}>
      <div className="space-y-2.5">
        {q.isLoading && <Spinner />}
        <ErrorText error={q.error ?? harnesses.error} />
        {q.data && (
          <>
            <Group title="Yours" hint="Only in your sessions. One with the same name as a shared skill replaces it." scope="personal"
              skills={of("personal")} editable empty="None yet." />
            {(admin || of("global").length > 0) && (
              <Group title="Everyone" hint="In every session of every user." scope="global" skills={of("global")} editable={admin}
                replaced={new Set(of("personal").map((s) => s.name))} empty="None yet." />
            )}
            {!admin && <p className="px-1 text-caption text-ink-soft">Admins manage the shared skills.</p>}
          </>
        )}
      </div>
    </Page>
  );
}
