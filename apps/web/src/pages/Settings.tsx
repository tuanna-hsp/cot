import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState, type ReactNode } from "react";
import { Link, Navigate, NavLink, useParams } from "react-router";
import { notifications } from "../lib/alerts";
import { devUser, get, post } from "../lib/api";
import { useMe, useUIConfig } from "../lib/hooks";
import { setThemeChoice, themeChoice, type ThemeChoice } from "../lib/theme";
import { Button, Card, cx, ErrorText, inputCls, Kbd, Modal, Page, pillSelectCls, Spinner, useToast } from "../components/ui";
import { runCommand, shortcuts } from "../lib/keys";
import { AuditPage } from "./Audit";
import { CredentialsPage } from "./Credentials";
import { EnvironmentsPage } from "./Environments";
import { SecretsPage } from "./Secrets";
import { McpServersPage } from "./McpServers";
import { SkillsPage } from "./Skills";
import { RunnersPage } from "./Runners";
import { UsersPage } from "./Users";
import { signOut } from "./SignIn";

// Settings is a screen of its own: the sidebar lists its sections in place of
// the sessions, and Back returns to the page that was open before.
export const settingsLink = (section: string) => `/settings/${section}`;

const returnKey = "cot.settings.return";
// rememberPage keeps the last page outside Settings, for Back (also after a reload).
export function rememberPage(path: string) {
  sessionStorage.setItem(returnKey, path);
}

const icon = (d: ReactNode) => (
  <svg viewBox="0 0 16 16" className="size-4 flex-none" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" aria-hidden>{d}</svg>
);
const icons: Record<string, ReactNode> = {
  general: icon(<><path d="M2.5 4.5h6M11.5 4.5h2M2.5 11.5h2M7.5 11.5h6" /><circle cx="10" cy="4.5" r="1.5" /><circle cx="6" cy="11.5" r="1.5" /></>),
  credentials: icon(<><circle cx="5.5" cy="10.5" r="3" /><path d="M7.6 8.4 13.5 2.5M11.5 4.5l1.5 1.5M10 6l1.2 1.2" /></>),
  secrets: icon(<><rect x="3" y="7" width="10" height="7" rx="1.5" /><path d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2" /></>),
  skills: icon(<path d="M8 4.2C6.6 3 4.6 2.6 2.5 2.8v9.5c2.1-.2 4.1.2 5.5 1.4 1.4-1.2 3.4-1.6 5.5-1.4V2.8c-2.1-.2-4.1.2-5.5 1.4zM8 4.2v9.5" />),
  mcp: icon(<><path d="M6 2.5v3M10 2.5v3M4.5 5.5h7v2.5a3.5 3.5 0 0 1-7 0z" /><path d="M8 11.5v2" /></>),
  environments: icon(<><path d="M8 1.8 13.5 4.8v6.4L8 14.2 2.5 11.2V4.8z" /><path d="M2.5 4.8 8 7.8l5.5-3M8 7.8v6.4" /></>),
  users: icon(<><circle cx="6" cy="5.5" r="2.5" /><path d="M1.8 13.5a4.2 4.2 0 0 1 8.4 0M10.5 3.2a2.5 2.5 0 0 1 0 4.6M12 9.6a4.2 4.2 0 0 1 2.2 3.9" /></>),
  runners: icon(<><rect x="2.5" y="3" width="11" height="4" rx="1" /><rect x="2.5" y="9" width="11" height="4" rx="1" /><path d="M5 5h.01M5 11h.01" strokeWidth="2" /></>),
  audit: icon(<><path d="M5.5 4h8M5.5 8h8M5.5 12h8" /><path d="M2.5 4h.01M2.5 8h.01M2.5 12h.01" strokeWidth="2" /></>),
};

type Section = { id: string; label: string; page: () => ReactNode };

function sections(admin: boolean): Section[][] {
  return [
    [
      { id: "general", label: "General", page: () => <GeneralSettings /> },
      { id: "credentials", label: "Credentials", page: () => <CredentialsPage /> },
      { id: "secrets", label: "Secrets", page: () => <SecretsPage /> },
      { id: "skills", label: "Skills", page: () => <SkillsPage /> },
      { id: "mcp", label: "MCP servers", page: () => <McpServersPage /> },
    ],
    [{ id: "environments", label: "Environments", page: () => <EnvironmentsPage /> }],
    ...(admin ? [[
      { id: "users", label: "Users", page: () => <UsersPage /> },
      { id: "runners", label: "Runners", page: () => <RunnersPage /> },
      { id: "audit", label: "Audit log", page: () => <AuditPage /> },
    ]] : []),
  ];
}

// For the command palette.
export const settingsSections = (admin: boolean) => sections(admin).flat().map(({ id, label }) => ({ id, label }));

function BackIcon() {
  return icon(<path d="M13 8H3.5M7.5 3.5 3 8l4.5 4.5" />);
}

// The sidebar while Settings is open.
export function SettingsNav() {
  const admin = useMe().data?.role === "admin";
  return (
    <div data-tauri-drag-region className="flex min-h-0 flex-1 flex-col">
      <Link to={sessionStorage.getItem(returnKey) ?? "/"}
        className="flex h-8 items-center gap-2.5 rounded-control px-2 text-ink-soft transition-colors duration-150 hover:bg-fill hover:text-ink">
        <BackIcon />Back
      </Link>
      <h1 className="mt-3 mb-1.5 px-2 text-caption font-medium text-ink-soft">Settings</h1>
      <nav aria-label="Settings sections" className="min-h-0 flex-1 overflow-y-auto">
        {sections(admin).map((g, i) => (
          <div key={i} className={cx("flex flex-col gap-0.5", i > 0 && "mt-2 border-t border-line pt-2")}>
            {g.map((s) => (
              <NavLink key={s.id} to={settingsLink(s.id)}
                className={({ isActive }) => cx("flex h-8 items-center gap-2.5 rounded-control px-2 transition-colors duration-150", isActive ? "bg-selected text-ink" : "text-ink-medium hover:bg-fill hover:text-ink")}>
                {icons[s.id]}{s.label}
              </NavLink>
            ))}
          </div>
        ))}
      </nav>
    </div>
  );
}

// The open section; a member asking for an admin one gets General.
export function SettingsPage() {
  const id = useParams().section;
  const admin = useMe().data?.role === "admin";
  const s = sections(admin).flat().find((s) => s.id === id);
  if (!s) return <Navigate to={settingsLink("general")} replace />;
  return <>{s.page()}</>;
}

// One setting: what it is on the left, its control on the right.
function Row({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 px-4 py-3.5">
      <div className="min-w-0 flex-1 basis-60">
        <div className="text-label">{label}</div>
        {hint && <p className="mt-0.5 text-caption text-ink-soft">{hint}</p>}
      </div>
      <div className="min-w-0 max-w-full break-words">{children}</div>
    </div>
  );
}

function ThemeSelect() {
  const [choice, setChoice] = useState(themeChoice);
  return (
    <select aria-label="Theme" className={pillSelectCls} value={choice}
      onChange={(e) => {
        setThemeChoice(e.target.value as ThemeChoice);
        setChoice(e.target.value as ThemeChoice);
      }}>
      <option value="system">System</option>
      <option value="light">Light</option>
      <option value="dark">Dark</option>
    </select>
  );
}

function NotifySwitch() {
  const [on, setOn] = useState(notifications.on);
  const [blocked, setBlocked] = useState(notifications.blocked);
  return (
    <Row label="Notifications" hint={blocked ? "Your browser blocks them. Allow notifications for this page in its settings." : "When a session finishes or needs your approval. This browser only."}>
      <input type="checkbox" aria-label="Notifications" checked={on} disabled={blocked}
        onChange={async (e) => { setOn(await notifications.set(e.target.checked)); setBlocked(notifications.blocked); }} />
    </Row>
  );
}

// Dev builds only: act as another user, to try multi-user flows on one account.
export function DevSwitcher() {
  const qc = useQueryClient();
  const cfg = useUIConfig();
  if (!cfg.data?.dev) return null;
  return (
    <label className="block text-caption text-ink-soft">
      Dev build: act as
      <input
        defaultValue={devUser.get()}
        placeholder="(your unix user)"
        className={cx(inputCls, "mt-1")}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            devUser.set((e.target as HTMLInputElement).value.trim());
            qc.clear();
            location.assign("/");
          }
        }}
      />
    </label>
  );
}

type UpdateStatus = {
  version: string;
  latest?: string;
  url?: string;
  available: boolean;
  can_update: boolean;
  command?: string;
  updating?: string;
  error?: string;
};

// Admins: the version of Cot, and an update when a newer release is out.
function VersionRow() {
  const qc = useQueryClient();
  const toast = useToast();
  const [confirm, setConfirm] = useState(false);
  const [check, setCheck] = useState(false);
  const start = useMutation({
    mutationFn: () => post<UpdateStatus>("/system/update"),
    onSuccess: (d) => { qc.setQueryData(["update", check], d); setConfirm(false); },
  });
  const q = useQuery({
    queryKey: ["update", check],
    queryFn: () => get<UpdateStatus>(`/system/update${check ? "?check=1" : ""}`),
    // While cotd restarts into the new version, ask until it answers with it.
    refetchInterval: (q) => (q.state.data?.updating ? 3000 : false),
    retry: () => !!start.data?.updating,
  });
  const st = q.data;
  const done = !!st && !st.updating && !!start.data?.updating && st.version === start.data.updating;
  useEffect(() => {
    if (done) { toast(`Updated to ${st!.version}`); setTimeout(() => location.reload(), 800); }
  }, [done]);
  if (!st) return null;
  const source = !/^v\d+\.\d+\.\d+$/.test(st.version);
  const hint = st.updating ? `Updating to ${st.updating}. Cot restarts when it is done, in a minute or two.`
    : source ? "Built from source: update it with git."
    : st.error ? st.error
    : st.available ? <>{st.latest} is out{st.url && <>: <a className="underline" href={st.url} target="_blank" rel="noreferrer">what's new</a></>}.{!st.can_update && " On the machine that runs Cot, run:"}</>
    : "Up to date.";
  return (
    <>
      <Row label={`Version ${st.version}`} hint={hint}>
        {st.updating ? <Spinner />
          : st.available && st.can_update ? <Button size="sm" variant="primary" onClick={() => setConfirm(true)}>Update to {st.latest}</Button>
          : !source && <Button size="sm" busy={q.isFetching} onClick={() => (check ? q.refetch() : setCheck(true))}>Check again</Button>}
      </Row>
      {st.available && !st.can_update && st.command && (
        <div className="px-4 pb-3.5">
          <pre className="overflow-x-auto rounded-tile bg-machine px-3 py-2.5 text-code text-machine-ink shadow-machine">{st.command}</pre>
        </div>
      )}
      {confirm && (
        <Modal title={`Update Cot to ${st.latest}?`} onClose={() => setConfirm(false)}>
          <div className="space-y-4">
            <p>Cot restarts when the update is installed, which takes a minute or two. Sessions keep running, and this page reconnects. Runners on other machines update with the installer there.</p>
            <ErrorText error={start.error} />
            <div className="flex justify-end gap-2">
              <Button variant="ghost" data-autofocus onClick={() => setConfirm(false)}>Cancel</Button>
              <Button variant="primary" busy={start.isPending} onClick={() => start.mutate()}>Update</Button>
            </div>
          </div>
        </Modal>
      )}
    </>
  );
}

function RunningRow() {
  const q = useQuery({ queryKey: ["quota"], queryFn: () => get<{ running: number; max_running: number }>("/quota") });
  if (!q.data) return null;
  const { running, max_running: max } = q.data;
  return (
    <Row label="Running sessions" hint={max ? "When you start another, Cot pauses your longest-idle one. An admin sets the limit." : "No limit."}>
      <span className="text-ink-soft">{max ? `${running} of ${max}` : running}</span>
    </Row>
  );
}

export function GeneralSettings() {
  const u = useMe().data;
  const dev = useUIConfig().data?.dev;
  return (
    <Page title="General">
      <div className="space-y-6">
        <Card className="divide-y divide-line">
          <Row label="Theme" hint="In this browser. System follows your computer's light or dark mode."><ThemeSelect /></Row>
          <NotifySwitch />
          {u?.role === "admin" && <VersionRow />}
          <Row label="Keyboard shortcuts" hint={<>Most actions have a key; hover over a button to see it. <Kbd keys={shortcuts.palette.keys} /> finds the rest.</>}>
            <Button size="sm" onClick={() => runCommand("help")}>Show all</Button>
          </Row>
        </Card>
        {u && (
          <section>
            <h2 className="mb-2 text-title">Account</h2>
            <Card className="divide-y divide-line">
              <Row label="Signed in as" hint={u.role === "admin" ? "Admin: you manage users and see the audit log." : "Member."}>
                <span className="text-ink-soft">{u.display_name && u.display_name !== u.id ? `${u.display_name} (${u.id})` : u.id}</span>
              </Row>
              <Row label="Git identity" hint={u.git_name || u.git_email ? "Commits in your sessions use it." : "Commits in your sessions use it. Cot takes it from your GitHub account once you connect GitHub."}>
                <span className="text-ink-soft">{u.git_name || u.git_email ? `${u.git_name ?? ""} ${u.git_email ? `<${u.git_email}>` : ""}`.trim() : "Not set"}</span>
              </Row>
              <RunningRow />
              {u.signed_in && (
                <Row label="Sign out" hint="Of this browser. Your sessions keep running.">
                  <Button size="sm" onClick={() => signOut()}>Sign out</Button>
                </Row>
              )}
              {dev && <div className="px-4 py-3.5"><DevSwitcher /></div>}
            </Card>
          </section>
        )}
      </div>
    </Page>
  );
}
