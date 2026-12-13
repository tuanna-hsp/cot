import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useSearchParams } from "react-router";
import { notifications } from "../lib/alerts";
import { devUser } from "../lib/api";
import { useMe, useUIConfig } from "../lib/hooks";
import { setThemeChoice, themeChoice, type ThemeChoice } from "../lib/theme";
import { Card, CloseIcon, cx, floatCls, IconButton, inputCls, Page, PageFrame, pillSelectCls } from "../components/ui";
import { AuditPage } from "./Audit";
import { CredentialsPage } from "./Credentials";
import { EnvironmentsPage } from "./Environments";
import { SecretsPage } from "./Secrets";
import { UsersPage } from "./Users";

// Settings is a dialog over the page that was open. Its section is in the
// address (?settings=credentials), so links can open it and Back closes it.
export function useSettings() {
  const [params, setParams] = useSearchParams();
  const section = params.get("settings");
  return {
    section,
    open: (to: string = "general") => setParams((p) => { p.set("settings", to); return p; }, { replace: section !== null }),
    close: () => setParams((p) => { p.delete("settings"); p.delete("new"); return p; }, { replace: true }),
  };
}

// The address that opens a section of Settings over the current page.
export const settingsLink = (section: string) => ({ search: `?settings=${section}` });

const icon = (d: ReactNode) => (
  <svg viewBox="0 0 16 16" className="size-4 flex-none" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" aria-hidden>{d}</svg>
);
const icons: Record<string, ReactNode> = {
  general: icon(<><path d="M2.5 4.5h6M11.5 4.5h2M2.5 11.5h2M7.5 11.5h6" /><circle cx="10" cy="4.5" r="1.5" /><circle cx="6" cy="11.5" r="1.5" /></>),
  credentials: icon(<><circle cx="5.5" cy="10.5" r="3" /><path d="M7.6 8.4 13.5 2.5M11.5 4.5l1.5 1.5M10 6l1.2 1.2" /></>),
  secrets: icon(<><rect x="3" y="7" width="10" height="7" rx="1.5" /><path d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2" /></>),
  environments: icon(<><path d="M8 1.8 13.5 4.8v6.4L8 14.2 2.5 11.2V4.8z" /><path d="M2.5 4.8 8 7.8l5.5-3M8 7.8v6.4" /></>),
  users: icon(<><circle cx="6" cy="5.5" r="2.5" /><path d="M1.8 13.5a4.2 4.2 0 0 1 8.4 0M10.5 3.2a2.5 2.5 0 0 1 0 4.6M12 9.6a4.2 4.2 0 0 1 2.2 3.9" /></>),
  audit: icon(<><path d="M5.5 4h8M5.5 8h8M5.5 12h8" /><path d="M2.5 4h.01M2.5 8h.01M2.5 12h.01" strokeWidth="2" /></>),
};

type Section = { id: string; label: string; page: () => ReactNode };

function sections(admin: boolean): Section[][] {
  return [
    [
      { id: "general", label: "General", page: () => <GeneralSettings /> },
      { id: "credentials", label: "Credentials", page: () => <CredentialsPage /> },
      { id: "secrets", label: "Secrets", page: () => <SecretsPage /> },
    ],
    [{ id: "environments", label: "Environments", page: () => <EnvironmentsPage /> }],
    ...(admin ? [[
      { id: "users", label: "Users", page: () => <UsersPage /> },
      { id: "audit", label: "Audit log", page: () => <AuditPage /> },
    ]] : []),
  ];
}

export function SettingsDialog() {
  const { section, open, close } = useSettings();
  const admin = useMe().data?.role === "admin";
  const groups = sections(admin);
  const current = groups.flat().find((s) => s.id === section) ?? groups[0][0];
  const ref = useRef<HTMLDialogElement>(null);
  // Effects of children run first: a dialog that a section opens at once
  // (?new) must come after this one, or this one covers it.
  const [shown, setShown] = useState(false);
  useEffect(() => {
    const d = ref.current!;
    const before = document.activeElement as HTMLElement | null;
    d.showModal();
    setShown(true);
    return () => { d.close(); before?.focus(); };
  }, []);
  return (
    <dialog ref={ref} aria-modal="true" aria-label="Settings"
      className={cx(floatCls, "m-auto flex h-[min(52rem,calc(100%-1.5rem))] w-[calc(100%-1.5rem)] max-w-5xl flex-col overflow-hidden p-0 outline-none backdrop:bg-scrim")}
      onCancel={(e) => { e.preventDefault(); close(); }}
      onMouseDown={(e) => {
        if (e.target !== e.currentTarget) return;
        const r = e.currentTarget.getBoundingClientRect();
        if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) close();
      }}>
      <div className="flex flex-none items-center justify-between gap-3 border-b border-line py-2.5 pr-2.5 pl-5">
        <h1 className="text-title">Settings</h1>
        <IconButton label="Close settings" onClick={close}><CloseIcon /></IconButton>
      </div>
      <div className="flex min-h-0 flex-1 flex-col md:flex-row">
        <nav aria-label="Settings sections" className="flex flex-none gap-1 overflow-x-auto border-b border-line p-2 md:w-56 md:flex-col md:gap-0 md:overflow-y-auto md:border-r md:border-b-0 md:p-3">
          {groups.map((g, i) => (
            <div key={i} className={cx("flex gap-1 md:flex-col md:gap-0.5", i > 0 && "md:mt-2 md:border-t md:border-line md:pt-2")}>
              {g.map((s) => (
                <button key={s.id} type="button" aria-current={s.id === current.id ? "page" : undefined} onClick={() => open(s.id)}
                  className={cx("flex shrink-0 items-center gap-2.5 rounded-code px-2.5 py-1.5 text-left transition-colors duration-150 hover:bg-fill", s.id === current.id && "bg-fill")}>
                  {icons[s.id]}{s.label}
                </button>
              ))}
            </div>
          ))}
        </nav>
        <div className="min-h-0 min-w-0 flex-1">
          {shown && <PageFrame.Provider value="pane">{current.page()}</PageFrame.Provider>}
        </div>
      </div>
    </dialog>
  );
}

// One setting: what it is on the left, its control on the right.
function Row({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 px-4 py-3.5">
      <div className="min-w-0 flex-1 basis-60">
        <div className="text-title">{label}</div>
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

export function GeneralSettings() {
  const u = useMe().data;
  const dev = useUIConfig().data?.dev;
  return (
    <Page title="General" subtitle="How Cot looks and tells you about your sessions, in this browser.">
      <div className="space-y-6">
        <Card className="divide-y divide-line">
          <Row label="Theme" hint="System follows your computer's light or dark mode."><ThemeSelect /></Row>
          <NotifySwitch />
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
              {dev && <div className="px-4 py-3.5"><DevSwitcher /></div>}
            </Card>
          </section>
        )}
      </div>
    </Page>
  );
}
